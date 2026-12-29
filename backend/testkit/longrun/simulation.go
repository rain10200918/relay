package main

import (
	"cmp"
	"slices"

	"relay/internal/domain/scheduling"
)

const (
	legacy   = "legacy_1s_5s"
	fixed    = "dynamic_fixed_12s"
	adaptive = "dynamic_forecast"
)

type station struct {
	scope, now    int
	mode          string
	requests      []request
	jobs          []*job
	seen          map[[2]int]*job
	queue, active []*job
	next          [tenants]int
	b             budget
	h             [2]history
	book          *books
	stats         *result
}

func (s *station) admit(i int) {
	if i >= len(s.requests) {
		return
	}
	r := s.requests[i]
	id := [2]int{r.Tenant, r.Sequence}
	for range 2 { // identical client retries, scoped by tenant and station
		if _, ok := s.seen[id]; ok {
			s.stats.DuplicateCreates++
			continue
		}
		j := &job{request: r, id: i, created: s.now, key: -1}
		s.book.wallets[r.Tenant].apply(500*r.Length, true, false)
		s.seen[id] = j
		s.jobs[i] = j
		s.queue = append(s.queue, j)
	}
}

func (s *station) delay(model, elapsed int) int {
	switch s.mode {
	case legacy:
		if elapsed == 0 {
			return 1
		}
		return 5
	case fixed:
		return 12
	default:
		return int(s.h[model].get(s.now).Next(int64(elapsed)))
	}
}

func (s *station) finish(j *job) {
	if j.terminal {
		s.stats.DuplicateReceipts++
		return
	}
	j.terminal = true
	success := !j.Failed
	amount, perSecond := price(s.scope, j.Length)
	s.book.wallets[j.Tenant].apply(j.Length*500, false, success)
	s.book.wallets[s.book.pools[s.scope][j.key]].apply(amount, false, success)
	if success {
		s.stats.Success++
		if perSecond {
			s.stats.PerSecond++
		} else {
			s.stats.Flat++
		}
		s.h[j.Model].add(s.now, s.now-j.sent)
		s.stats.queue = append(s.stats.queue, j.sent-j.created)
		s.stats.detection = append(s.stats.detection, s.now-j.sent-j.Runtime)
		s.stats.total = append(s.stats.total, s.now-j.created)
	} else {
		s.stats.Failed++
	}
	s.admit(s.next[j.Tenant])
	s.next[j.Tenant] += tenants
}

func (s *station) poll(down bool) {
	if len(s.active) == 0 || s.active[0].next > s.now {
		return
	}
	var blocked [2]bool
	for _, j := range s.active {
		if j.next > s.now {
			break
		}
		if blocked[j.key] {
			continue
		}
		if !s.b.take(s.now, j.key, j) {
			blocked[j.key] = true
			continue
		}
		s.stats.Polls++
		switch {
		case j.Throttle && j.polls == 1:
			s.stats.Throttled++
			s.b.cooldown = s.now + 15
			j.next = s.b.cooldown
		case down:
			s.stats.OutagePolls++
			j.next = s.now + 10
		case s.now-j.sent < j.Runtime:
			j.next = s.now + s.delay(j.Model, s.now-j.sent)
		default:
			s.finish(j)
			s.finish(j) // replay receipt to test the simulation's terminal fence
		}
	}
	s.active = slices.DeleteFunc(s.active, func(j *job) bool { return j.terminal })
}

func (s *station) dispatch() {
	if s.now < s.b.cooldown {
		return // an explicit provider 429 overrides ordinary poll-window pressure
	}
	var used, due [2]int
	for _, j := range s.active {
		used[j.key]++
		if j.next <= s.now {
			due[j.key]++
		}
	}
	for len(s.queue) > 0 && len(s.active) < 96 {
		j := s.queue[0]
		chosen := -1
		for key := range 2 {
			w := s.b.snapshot(s.now, key)
			if s.mode == legacy {
				if len(s.active) >= 8 || w.WaitMS > 0 {
					continue
				}
			} else {
				limit, _ := scheduling.Inflight(96, used[key], due[key], 2, s.h[j.Model].get(s.now), w)
				if used[key] >= limit {
					continue
				}
			}
			if chosen < 0 || used[key] < used[chosen] {
				chosen = key
			}
		}
		if chosen < 0 {
			break
		}
		if s.b.snapshot(s.now, chosen).WaitMS > 0 {
			s.stats.SubmitWhilePollBlocked++
		}
		must(j.key == -1, "duplicate upstream submit")
		j.sent, j.key = s.now, chosen
		s.stats.QueueMax = max(s.stats.QueueMax, j.sent-j.created)
		if j.sent-j.created >= 900 {
			s.stats.QueueDeadline++
		}
		j.next = s.now + s.delay(j.Model, 0)
		amount, _ := price(s.scope, j.Length)
		s.book.wallets[s.book.pools[s.scope][chosen]].apply(amount, true, false)
		used[chosen]++
		s.stats.Submits++
		s.queue = s.queue[1:]
		s.active = append(s.active, j)
		s.stats.PeakActive = max(s.stats.PeakActive, len(s.active))
		s.stats.PeakKeyActive = max(s.stats.PeakKeyActive, used[chosen])
		cap := 96
		if s.mode == legacy {
			cap = 8
		}
		must(len(s.active) <= cap && used[chosen] <= 96, "active ceiling")
	}
}

func (s *station) start(depth int) {
	s.jobs = make([]*job, len(s.requests))
	s.seen = make(map[[2]int]*job)
	for i := range tenants {
		s.next[i] = depth*tenants + i
	}
	for i := range depth * tenants {
		s.admit(i)
	}
}

func (s *station) tick(now int) {
	s.now = now
	start := 900 + s.scope*60
	down := now >= start && now < start+30
	s.poll(down)
	if !down {
		s.dispatch()
	}
	slices.SortFunc(s.active, func(a, b *job) int { return cmp.Or(cmp.Compare(a.next, b.next), cmp.Compare(a.id, b.id)) })
}

func (s *station) audit() {
	s.stats.VirtualSeconds = max(s.stats.VirtualSeconds, s.now)
	s.stats.PeakAccountMinute = max(s.stats.PeakAccountMinute, s.b.account.peak)
	for key := range 2 {
		s.stats.PeakKeyMinute = max(s.stats.PeakKeyMinute, s.b.minute[key].peak)
		s.stats.PeakKeySecond = max(s.stats.PeakKeySecond, s.b.second[key].peak)
	}
	s.book.audit(s.scope, s.jobs)
}
