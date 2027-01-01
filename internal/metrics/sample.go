// Package metrics measures one managed process group per run. Group RSS is the
// sum of resident sizes, so pages shared by distinct PIDs can count twice.
package metrics

import (
	"math"
	"sync"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
)

const interval = 2 * time.Second

// Stale also checks the wall clock because some monotonic clocks stop in sleep.
func Stale(at, now time.Time) bool {
	wall := now.UTC().Sub(at.UTC())
	elapsed := now.Sub(at)
	return at.IsZero() || elapsed < 0 || wall < 0 || elapsed > 3*interval || wall > 3*interval
}

type process struct {
	pid, ppid, pgid int
	start           string
	cpu             time.Duration
	rss             int64
	unavailable     bool
}

// sharedSnapshot lets the scheduler share one immutable process table between
// groups on the same tick. Re-reading a group always takes a fresh snapshot.
type sharedSnapshot struct {
	mu           sync.Mutex
	load         func() ([]process, error)
	tick, loaded time.Time
	seen         map[int]bool
	rows         []process
}

func (c *sharedSnapshot) read(pgid int, now time.Time) ([]process, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tick != now || c.seen[pgid] || time.Since(c.loaded) > interval {
		rows, err := c.load()
		if err != nil {
			return nil, err
		}
		c.rows, c.tick, c.loaded = rows, now, time.Now()
		c.seen = make(map[int]bool)
	}
	c.seen[pgid] = true
	return c.rows, nil
}

var system = sharedSnapshot{load: readProcesses}

// Sampler retains the CPU baseline of a single run. Pass the same tick time
// to all samplers in a scheduling pass. The control plane verifies group ownership.
type Sampler struct {
	mu       sync.Mutex
	pgid     int
	at       time.Time
	previous map[int]process
}

func NewSampler() *Sampler { return &Sampler{} }

func (s *Sampler) Sample(pgid int, now time.Time) contracts.Sample {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pgid <= 0 {
		return s.observe(pgid, now, nil, nil)
	}
	rows, err := system.read(pgid, now)
	return s.observe(pgid, now, rows, err)
}

func group(rows []process, pgid int) (members map[int]process, partial bool) {
	members = make(map[int]process)
	for _, p := range rows {
		if p.pgid != pgid {
			continue
		}
		if p.unavailable {
			partial = true
			continue
		}
		if prior, ok := members[p.pid]; ok && p.start != prior.start {
			partial = true
			continue
		}
		members[p.pid] = p
	}
	if _, ok := members[pgid]; !ok {
		partial = true
	}
	// A child that created its own group is visible but cannot be safely
	// attributed. Avoid counting a child both by ancestry and group membership.
	for _, p := range rows {
		if _, ok := members[p.ppid]; ok && p.pgid != pgid {
			partial = true
		}
	}
	return members, partial
}

func (s *Sampler) observe(pgid int, now time.Time, rows []process, err error) contracts.Sample {
	sample := contracts.Sample{At: now.UTC().Format(time.RFC3339Nano), Scope: "group"}
	current, partial := group(rows, pgid)
	if err != nil || pgid <= 0 || len(current) == 0 {
		s.previous = nil
		reason := "process_unavailable"
		sample.Scope, sample.Stale, sample.Reason = "partial", true, &reason
		return sample
	}

	elapsed := now.Sub(s.at)
	baseline := s.previous != nil && pgid == s.pgid && elapsed > 0 && !Stale(s.at, now)
	if baseline && len(s.previous) != len(current) {
		partial = true
	}
	var rss int64
	var cpu time.Duration
	var haveDelta bool
	for pid, p := range current {
		if p.rss > math.MaxInt64-rss {
			partial = true
			continue
		}
		rss += p.rss
		if !baseline {
			continue
		}
		prev, ok := s.previous[pid]
		if !ok || p.start != prev.start || p.cpu < prev.cpu {
			partial = true
			continue
		}
		cpu += p.cpu - prev.cpu
		haveDelta = true
	}
	s.previous, s.at, s.pgid = current, now, pgid
	sample.RssBytes = &rss
	if haveDelta {
		pct := 100 * float64(cpu) / float64(elapsed)
		sample.CpuPct = &pct
	} else {
		reason := "cpu_baseline"
		sample.Reason = &reason
	}
	if partial {
		reason := "partial"
		sample.Scope, sample.Reason = "partial", &reason
	}
	return sample
}
