package room

import (
	"slices"
	"sync"

	"dkst/room/internal/store"
)

// Keep only recent intervals in memory. Empty polls are just as important as
// those returning requests, and should not cause a database write each time.
type PollTracker struct {
	mu     sync.Mutex
	agents map[int]*pollCadence
}

type pollCadence struct {
	last, period int64
	gaps         []int64
}

func (p *PollTracker) Reset(uid int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.agents, uid)
}

func (p *PollTracker) Stats(uid int) (gaps int, last, period int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.agents[uid]; c != nil {
		return len(c.gaps), c.last, c.period
	}
	return 0, 0, 0
}

func (p *PollTracker) Observe(uid int, now int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.agents == nil {
		p.agents = make(map[int]*pollCadence)
	}
	c := p.agents[uid]
	if c == nil || now < c.last || (c.period > 0 && now-c.last >= 3*c.period) {
		p.agents[uid] = &pollCadence{last: now}
		return
	}
	gap := now - c.last
	c.last = now
	if gap == 0 {
		return
	}
	c.gaps = append(c.gaps, gap)
	if len(c.gaps) > 8 {
		c.gaps = c.gaps[1:]
	}
	c.period = RegularInterval(c.gaps)
}

// Require at least four intervals and tolerate occasional extra lookups or jitter.
func RegularInterval(gaps []int64) int64 {
	n := len(gaps)
	if n < 4 {
		return 0
	}
	sorted := slices.Clone(gaps)
	slices.Sort(sorted)
	median := (sorted[(n-1)/2] + sorted[n/2]) / 2
	matches := 0
	for _, gap := range sorted {
		if gap >= median-median/5 && gap <= median+median/5 {
			matches++
		}
	}
	if matches*4 < n*3 {
		return 0
	}
	return median
}

func (p *PollTracker) Predictions(t store.Tx, room int, now int64) []store.Obj {
	// A subscription for another room does not turn off polling here.
	members := t.All(`select u.id from users u join members m on m.uid=u.id
		where m.room=? and u.active and u.kind in ('rest','mcp')
		and not exists (select 1 from oauth_grants g join mcp_subs s on s.gid=g.id
			where s.event_name='agentroom.requested' and g.uid=u.id and g.until_at>unixepoch() and s.expires>unixepoch() and s.room in (0,?))`, room, room)
	out := []store.Obj{}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, member := range members {
		uid := member.Num("id")
		c := p.agents[uid]
		if c != nil && c.period > 0 && now >= c.last && now-c.last < 3*c.period {
			out = append(out, store.Obj{"uid": uid, "checked_ms": c.last, "interval_ms": c.period})
		}
	}
	return out
}
