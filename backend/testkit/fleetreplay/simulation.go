package main

import (
	"cmp"
	"slices"
)

type fleet struct {
	experiment
	quality             [2][3]reliability
	refusals            [3][]*entry
	now                 int
	old                 bool
	policy              string
	customers           [tenants]wallet
	suppliers           [2]wallet
	jobs                []entry
	queue, active       []*entry
	history             [2][3]history
	budget              quota
	activeKey, due      [3]int
	oldestDue           [3]int
	activeScope         [2]int
	cursor              [2]int
	priorityRun, sendAt int
	stats               result
}

func (f *fleet) admit(o order) {
	j := &f.jobs[o.Index]
	if j.Duration > 0 {
		must(j.order == o, "conflicting replay")
		f.stats.DuplicatePosts++
		return
	}
	j.order = o
	j.nextDispatch = f.now
	f.customers[o.customer()].freeze(o.price())
	f.queue = append(f.queue, j)
}

func (f *fleet) finish(j *entry, ok bool) {
	if j.terminal {
		must(j.success == ok, "conflicting receipt")
		f.stats.DuplicateReceipts++
		return
	}
	j.terminal, j.success = true, ok
	if f.frozen || f.current {
		f.logRow(j)
	}
	f.customers[j.customer()].post(j.price(), ok)
	if ok {
		f.stats.Delivered++
		f.stats.BySite[site(j.key)]++
		if j.attempts == 2 {
			f.stats.Switches[j.originalSite]++
			f.stats.switched[j.Index] = j.sent - j.rejectedAt
		}
		f.stats.delivery = append(f.stats.delivery, f.now-j.CreatedMS)
	}
	if j.expired {
		f.stats.Expired++
	}
	f.stats.Elapsed = max(f.stats.Elapsed, f.now)
}

func (f *fleet) release(j *entry, paid bool) {
	s := site(j.key)
	f.activeKey[j.key]--
	f.activeScope[s]--
	must(f.activeKey[j.key] >= 0 && f.activeScope[s] >= 0, "duplicate release")
	j.bills = append(j.bills, bill{j.contract.code, s, paid})
	f.suppliers[s].post(j.contract.quote(j.Duration), paid)
}

func (f *fleet) send(j *entry, d decision) {
	s := site(d.key)
	must(!j.accepted && j.attempts < 2 && (j.attempts == 0 || s != j.originalSite), "unsafe resubmit")
	f.suppliers[s].freeze(d.contract.quote(j.Duration))
	f.activeKey[d.key]++
	f.activeScope[s]++
	must(f.activeKey[d.key] <= capacity && f.activeScope[s] <= capacity, "hard ceiling")
	f.stats.PeakActive[s] = max(f.stats.PeakActive[s], f.activeScope[s])
	j.attempts++
	j.key, j.contract, j.sent = d.key, d.contract, f.now
	if f.outage(s, "reject") > 0 {
		j.Refuse[s] = true
	}
	if j.Refuse[s] {
		// An explicit no-ID response and zero invoice, never a timeout.
		f.release(j, false)
		f.stats.Rejected++
		if j.attempts == 2 {
			f.finish(j, false)
			f.finish(j, false)
			return
		}
		j.originalSite, j.rejectedAt = s, f.now
		if f.current {
			recent := append(f.refusals[j.Model], j)
			f.refusals[j.Model] = recent[max(0, len(recent)-32):]
		}
		j.nextDispatch = f.now + 50 // minimum synthetic worker wake latency
		f.queue = append(f.queue, j)
		return
	}
	j.accepted = true
	j.nextPoll = f.now + f.nextPoll(j)
	pos, _ := slices.BinarySearchFunc(f.active, j, earlier)
	f.active = slices.Insert(f.active, pos, j)
	f.stats.Accepted++
	f.stats.wait = append(f.stats.wait, f.now-j.CreatedMS)
}

// Rotate separately across tenants on each lane. No more than two retries
// precede an eligible regular job. One unit of work per request.
func (f *fleet) pick() int {
	best := [2]int{-1, -1}
	distance := [2]int{tenants, tenants}
	for i, j := range f.queue {
		if j.nextDispatch > f.now {
			continue
		}
		lane := j.attempts
		dist := (j.customer() + tenants - f.cursor[lane]) % tenants
		if dist < distance[lane] || (dist == distance[lane] && j.Index < f.queue[best[lane]].Index) {
			best[lane], distance[lane] = i, dist
		}
	}
	lane := 0
	if best[1] >= 0 && (f.priorityRun < 2 || best[0] < 0) {
		lane = 1
		f.priorityRun++
	} else if best[0] >= 0 {
		f.priorityRun = 0
	}
	if best[lane] >= 0 {
		f.cursor[lane] = (f.queue[best[lane]].customer() + 1) % tenants
	}
	return best[lane]
}

func (f *fleet) dispatch() {
	if f.sendAt > f.now {
		return
	}
	i := f.pick()
	if i < 0 {
		return
	}
	j := f.queue[i]
	f.queue = slices.Delete(f.queue, i, i+1)
	f.sendAt = f.now + 10 // one logical ticket, fixed 10ms across both versions
	d, ok := f.choose(j)
	if ok {
		f.send(j, d)
		return
	}
	j.nextDispatch = f.now + 350
	if j.attempts == 1 {
		j.nextDispatch = f.now + 120
	}
	if !f.old {
		age := f.now - j.CreatedMS
		switch {
		case j.attempts == 1:
			j.nextDispatch = f.now + 80
			if f.now-j.rejectedAt < 500 {
				j.nextDispatch = f.now + 20
			}
		case age >= 60000:
			j.nextDispatch = f.now + 120
		case age >= 30000:
			j.nextDispatch = f.now + 240
		case age < 10000:
			j.nextDispatch = f.now + 700
		}
	}
	f.queue = append(f.queue, j)
}

func earlier(a, b *entry) int {
	return cmp.Or(cmp.Compare(a.nextPoll, b.nextPoll), cmp.Compare(a.Index, b.Index))
}

func (f *fleet) poll() int {
	next := int(1 << 50)
	f.due = [3]int{}
	if len(f.active) > 0 && f.active[0].nextPoll <= f.now {
		keep := f.active[:0]
		for _, j := range f.active {
			if j.nextPoll <= f.now {
				if delay := f.budget.take(f.now, j); delay > 0 {
					next = min(next, f.now+delay)
					if f.due[j.key] == 0 {
						f.oldestDue[j.key] = j.nextPoll
					}
					f.due[j.key]++
				} else {
					f.stats.Polls++
					switch {
					case f.outage(site(j.key), "429") > 0:
						f.stats.Limited++
						resume := f.now + f.outage(site(j.key), "429")
						f.budget.blockedUntil[site(j.key)] = resume
						j.nextPoll = resume
					case j.Limited && j.polls == 1:
						f.stats.Limited++
						f.budget.blockedUntil[site(j.key)] = f.now + 15*second
						j.nextPoll = f.now + 15*second
					case f.now-j.sent >= j.RuntimeS*second:
						f.release(j, !j.Failed)
						if f.current {
							f.quality[site(j.key)][j.Model].observe(f.now, j.sent, j.Failed)
						}
						if !j.Failed {
							f.history[site(j.key)][j.Model].observe(f.now, j.sent)
						}
						f.finish(j, !j.Failed)
						f.finish(j, !j.Failed)
						continue
					default:
						j.nextPoll = f.now + f.nextPoll(j)
					}
				}
			}
			keep = append(keep, j)
		}
		f.active = keep
		slices.SortFunc(f.active, earlier)
	}
	for _, j := range f.active {
		if j.nextPoll > f.now {
			next = min(next, j.nextPoll)
			break
		}
	}
	return next
}

func simulate(in []order, policy string, old bool) result {
	return execute(in, policy, old, experiment{})
}

func execute(in []order, policy string, old bool, scenario experiment) result {
	f := fleet{experiment: scenario, old: old, policy: policy, jobs: make([]entry, len(in))}
	f.stats.switched = map[int]int{}
	for front := 0; front < len(in) || len(f.active) > 0 || len(f.queue) > 0; {
		for front < len(in) && in[front].CreatedMS == f.now {
			f.admit(in[front])
			f.admit(in[front])
			front++
		}
		next := f.poll()
		if front < len(in) {
			next = min(next, in[front].CreatedMS)
		}
		f.queue = slices.DeleteFunc(f.queue, func(j *entry) bool {
			if f.now-j.CreatedMS < queueDeadline {
				return false
			}
			j.expired = true
			f.finish(j, false)
			f.finish(j, false)
			return true
		})
		f.dispatch()
		for _, j := range f.queue {
			next = min(next, j.CreatedMS+queueDeadline, max(f.sendAt, j.nextDispatch))
		}
		// A newly accepted job may be due before the previous poll horizon.
		if len(f.active) > 0 {
			for _, j := range f.active {
				if j.nextPoll > f.now {
					next = min(next, j.nextPoll)
				}
			}
			if next == f.now {
				panic("event loop stalled")
			}
		}
		must(next > f.now, "nonmonotonic event")
		f.now = next
	}
	f.audit()
	return f.stats
}
