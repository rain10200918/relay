package ratelimit

import (
	"context"
	"errors"
	"log"
	"net"
	"time"

	"github.com/redis/go-redis/v9"

	"relay/internal/domain/scheduling"
)

// KEYS: shared minute, shared cooldown, then (minute, second) per credential.
// Observe one account at a single Redis timestamp. Like db/poll_budget.lua,
// live entries exclude the lower bound. These reads never consume a permit
// or prune a set. Negative ranks skip expired members without a scan.
var snapshotScript = redis.NewScript(`
local cool=redis.call('PTTL',KEYS[2])
if cool==-1 then return redis.error_reply('unbounded cooldown') end
cool=cool>=0 and math.max(1,cool) or 0
local t=redis.call('TIME')
local now=tonumber(t[1])*1000000+tonumber(t[2])
local function window(k,span,limit,refill)
  local cutoff=now-span
  local n=redis.call('ZCOUNT',k,'('..string.format('%.0f',cutoff),'+inf')
  if n==0 then return limit,0,0 end
  local hi=redis.call('ZRANGE',k,-1,-1,'WITHSCORES')
  if tonumber(hi[2])>now then error('clock regressed') end
  local function expiry(rank)
    local row=redis.call('ZRANGE',k,rank,rank,'WITHSCORES')
    return math.ceil((tonumber(row[2])-cutoff)/1000)
  end
  return limit-n,n>=limit and expiry(-limit) or 0,refill and expiry(-n) or 0
end
local account,wait=window(KEYS[1],60000000,120,false)
local function credential(i)
  local remaining,minute,refill=window(KEYS[i],60000000,60,true)
  local _,second=window(KEYS[i+1],1000000,10,false)
  return {math.max(0,math.min(account,remaining)),math.max(cool,wait,minute,second),refill,cool}
end
local result={}
for i=3,#KEYS,2 do
  local ok,row=pcall(credential,i)
  result[#result+1]=ok and row or redis.error_reply('invalid credential window')
end
return result
`)

// Per-task spacing is still enforced by Take at poll time.
func (b *Budget) Snapshot(ctx context.Context, scope, credential string) (scheduling.Window, error) {
	src := scheduling.Source{Scope: scope, Credential: credential}
	rows, err := b.Snapshots(ctx, []scheduling.Source{src})
	return rows[src], err
}

func parseWindow(row any) (scheduling.Window, error) {
	if err, ok := row.(redis.Error); ok {
		return scheduling.Window{}, err
	}
	raw, ok := row.([]any)
	if !ok || len(raw) != 4 {
		return scheduling.Window{}, errResponse
	}
	var fields [4]int64
	for i, v := range raw {
		if fields[i], ok = v.(int64); !ok || fields[i] < 0 {
			return scheduling.Window{}, errResponse
		}
	}
	if fields[3] > fields[1] || fields[0] > 60 || fields[2] > 60000 {
		return scheduling.Window{}, errResponse
	}
	return scheduling.Window{CooldownMS: fields[3], Remaining: int(fields[0]), WaitMS: fields[1], RefillMS: fields[2]}, nil
}

func (b *Budget) Warm(ctx context.Context) error {
	if err := snapshotScript.Load(ctx, b.client).Err(); err != nil {
		return err
	}
	return b.script.Load(ctx, b.client).Err()
}

type accountRead struct {
	keys    []string
	sources []scheduling.Source
	cmd     *redis.Cmd
}

func groupByAccount(sources []scheduling.Source) []accountRead {
	index := make(map[string]int)
	var groups []accountRead
	for _, src := range sources {
		k := keys(scheduling.Poll{Scope: src.Scope, Credential: src.Credential})
		i, ok := index[src.Scope]
		if !ok {
			i = len(groups)
			index[src.Scope] = i
			groups = append(groups, accountRead{keys: []string{k[0], k[4]}})
		}
		g := &groups[i]
		g.keys = append(g.keys, k[1], k[2])
		g.sources = append(g.sources, src)
	}
	return groups
}

// The pipeline contains only read-only Lua. A timed-out batch is discarded
// in full before one fresh observation, shared by the windowBatch waiters.
// Never use this retry path for Peek (which prunes), Take or Block.
func (b *Budget) Snapshots(ctx context.Context, sources []scheduling.Source) (map[scheduling.Source]scheduling.Window, error) {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	for attempt := 1; ; attempt++ {
		rows, err := b.readSnapshots(ctx, sources)
		if cause := ctx.Err(); cause != nil {
			if errors.Is(cause, context.DeadlineExceeded) {
				log.Printf("redis snapshot timeout attempt=%d", attempt)
			}
			return nil, errors.Join(cause, err)
		}
		var timeout net.Error
		if !errors.As(err, &timeout) || !timeout.Timeout() {
			if attempt > 1 && err == nil {
				log.Print("redis snapshot recovered")
			}
			return rows, err
		}
		log.Printf("redis snapshot timeout attempt=%d", attempt)
		if attempt == 2 {
			return nil, err
		}
	}
}

// A server-side error excludes the affected account or credential only.
// A transport error invalidates all windows, including earlier chunks.
func (b *Budget) readSnapshots(ctx context.Context, sources []scheduling.Source) (map[scheduling.Source]scheduling.Window, error) {
	result := make(map[scheduling.Source]scheduling.Window, len(sources))
	var problems error
	for len(sources) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := min(64, len(sources))
		groups := groupByAccount(sources[:n])
		sources = sources[n:]
		p := b.client.Pipeline()
		for i := range groups {
			groups[i].cmd = snapshotScript.EvalSha(ctx, p, groups[i].keys)
		}
		_, err := p.Exec(ctx)
		if redis.HasErrorPrefix(err, "NOSCRIPT") {
			for i := range groups {
				groups[i].cmd = snapshotScript.Eval(ctx, p, groups[i].keys)
			}
			_, err = p.Exec(ctx)
		}
		var scriptErr redis.Error
		if err != nil && !errors.As(err, &scriptErr) {
			return nil, err
		}
		for _, g := range groups {
			rows, e := g.cmd.Slice()
			if e != nil {
				if !errors.As(e, &scriptErr) {
					return nil, e
				}
				problems = errors.Join(problems, e)
				continue
			}
			if len(rows) != len(g.sources) {
				return nil, errResponse
			}
			for i, row := range rows {
				w, e := parseWindow(row)
				if e != nil {
					problems = errors.Join(problems, e)
					continue
				}
				result[g.sources[i]] = w
			}
		}
	}
	return result, problems
}
