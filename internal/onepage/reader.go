// Package onepage reads the private, host-selected snapshot of one native run.
// Authorization, active-run selection and cross-run revision storage belong
// to the control plane. Frame contents are never emitted as events or logs.
package onepage

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
)

type Reader struct {
	mu                                  sync.Mutex
	service, run, path                  string
	parent                              os.FileInfo
	revision, sequence                  int64
	started, polled, received, observed time.Time
	snapshot                            *contracts.Snapshot
	freshness                           string
	invalid, final                      bool
}

// New starts after the last published service revision. Call Refresh at run
// start to establish the first-frame deadline, even before a page exists.
func New(serviceID, runID, path string, revision int64) *Reader {
	return &Reader{service: serviceID, run: runID, path: path, revision: revision}
}

// Resume continues an adopted native run. A revision may span runs, but
// only a matching service and run may supply a body or sequence baseline.
// An unusable receipt cannot turn an already observed file into a heartbeat.
func Resume(serviceID, runID, path string, prior contracts.Page) *Reader {
	r := New(serviceID, runID, path, prior.Revision)
	frame := prior.Snapshot
	if prior.Source != "native" || frame == nil || frame.ServiceID != serviceID || frame.RunID != runID {
		return r
	}
	r.sequence = frame.Sequence
	r.invalid = true
	if prior.ReceivedAt == nil {
		return r
	}
	at, err := time.Parse(time.RFC3339Nano, *prior.ReceivedAt)
	if err != nil {
		return r
	}
	// Validate the persisted body under the current schema and detach the
	// reader from any pointers shared with the caller's cache.
	data, err := json.Marshal(frame)
	if err != nil {
		return r
	}
	saved, err := decode(data)
	if err != nil {
		return r
	}
	r.snapshot = saved
	r.received, r.observed = at, at
	r.freshness = prior.Freshness
	r.invalid = prior.Freshness == "error"
	r.final = prior.Freshness == "history"
	return r
}

func terminal(state string, success bool) bool {
	if success {
		return state == "succeeded" || state == "needs_review"
	}
	return state == "failed" || state == "blocked"
}

// poll returns true only for a newly accepted sequence. Observing the same
// unchanged file again must not extend its freshness.
func (r *Reader) poll(now time.Time, final, success bool) bool {
	r.polled = now
	next, err := r.read()
	if err != nil {
		if final || r.snapshot != nil || !errors.Is(err, os.ErrNotExist) {
			r.invalid = true
		}
		return false
	}
	if next.ServiceID != r.service || next.RunID != r.run || (final && !terminal(next.State, success)) {
		r.invalid = true
		return false
	}
	if next.Sequence <= r.sequence {
		if !reflect.DeepEqual(r.snapshot, next) {
			r.invalid = true
		}
		return false
	}
	r.invalid = false
	r.snapshot = next
	r.sequence = next.Sequence
	r.received = now
	return true
}

func (r *Reader) status(now time.Time, updated bool) string {
	switch {
	case r.final && !r.invalid:
		return "history"
	case !r.final && !updated && r.snapshot != nil && (r.freshness == "stale" || now.Sub(r.received) >= 90*time.Second):
		return "stale"
	case r.invalid:
		return "error"
	case r.snapshot != nil:
		return "fresh"
	case now.Sub(r.started) >= 10*time.Second:
		return "error"
	default:
		return "waiting"
	}
}

// Refresh is serialized per run. final forces the job's exit read, bypasses
// the two-second I/O limit and freezes the result. The bool reports a new
// projection, including freshness changes with no new service frame.
func (r *Reader) Refresh(now time.Time, final bool, success bool) (contracts.Page, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.final {
		return r.view(), false
	}
	first := r.freshness == ""
	if first {
		r.started = now
	} else if now.Before(r.observed) {
		// A caller may have sampled its clock before a slower request
		// acquired this lock. Never reverse a first-frame or stale deadline.
		now = r.observed
	}
	r.observed = now
	updated := false
	if first || final || now.Sub(r.polled) >= 2*time.Second {
		updated = r.poll(now, final, success)
	}
	r.final = final
	state := r.status(now, updated)
	changed := updated || state != r.freshness
	if changed {
		r.revision++
		r.freshness = state
	}
	return r.view(), changed
}

// A returned view must not expose pointers into the reader's cached frame.
func (r *Reader) view() contracts.Page {
	p := contracts.Page{Source: "native", Revision: r.revision, Freshness: r.freshness}
	if r.snapshot == nil {
		return p
	}
	frame := *r.snapshot
	if frame.Metrics != nil {
		metrics := slices.Clone(*frame.Metrics)
		frame.Metrics = &metrics
	}
	if frame.Stages != nil {
		stages := slices.Clone(*frame.Stages)
		frame.Stages = &stages
	}
	if frame.Report != nil {
		report := *frame.Report
		frame.Report = &report
	}
	at := r.received.UTC().Format(time.RFC3339Nano)
	p.Snapshot = &frame
	p.Title, p.State, p.ReceivedAt = &frame.Title, &frame.State, &at
	return p
}

func Summary(page contracts.Page) contracts.PageSummary {
	return contracts.PageSummary{Source: page.Source, Revision: page.Revision, Freshness: page.Freshness,
		ReceivedAt: page.ReceivedAt, State: page.State, Title: page.Title}
}

// ChangedEvent is the complete payload for page.changed.
type ChangedEvent struct {
	ServiceID string `json:"serviceId"`
	Revision  int64  `json:"revision"`
}

func Event(serviceID string, revision int64) ChangedEvent {
	return ChangedEvent{ServiceID: serviceID, Revision: revision}
}
