package control

import (
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/store"
)

// ErrExitUnknown means a previously adopted process is confirmed gone, but
// the kernel cannot supply a wait status. Other Wait errors require isolation.
var ErrExitUnknown = errors.New("verified exit without wait status")

type Process interface {
	Stop(time.Duration) error
	Wait() (int, error)
}
type Runtime interface {
	Start(d Spec, run, key string, commit func([]byte) error) (Process, error)
	Adopt(store.Run) (Process, error)
}
type slot struct {
	sync.Mutex
	process   Process
	nextProbe time.Time
	watching  string
	queued    atomic.Bool
}
type Manager struct {
	DB      *store.Store
	runtime Runtime
	slots   sync.Map
	closing atomic.Bool
	tasks   sync.WaitGroup
}

func New(db *store.Store, r Runtime) *Manager { return &Manager{DB: db, runtime: r} }
func (m *Manager) slot(id string) *slot       { v, _ := m.slots.LoadOrStore(id, new(slot)); return v.(*slot) }
func (m *Manager) lock(id string) func()      { s := m.slot(id); s.Lock(); return s.Unlock }

func (m *Manager) Action(actor, key, id string, a contracts.Action, rev int64) (store.Reply, error) {
	s := m.slot(id)
	s.Lock()
	defer s.Unlock()
	if m.closing.Load() {
		return store.Reply{}, problem(503, "SHUTTING_DOWN")
	}
	r, err := m.DB.Do(command(actor, key, id, "action", rev, a), func(tx *store.Tx) (store.Reply, error) {
		row, err := tx.Get(id)
		if err != nil {
			return store.Reply{}, err
		}
		st, d := StateOf(row), SpecOf(row)
		if row.Revision != rev {
			return store.Reply{}, problem(412, "REVISION_MISMATCH")
		}
		if a.ExpectedRunId != nil && *a.ExpectedRunId != st.RunID {
			return store.Reply{}, problem(409, "RUN_CHANGED")
		}
		if d.Kind == "managed" {
			return store.Reply{}, problem(422, "READ_ONLY")
		}
		// A worker waiting on startup dependencies has no process to stop.
		// Cancel its previous operation atomically with the explicit stop.
		if d.Kind == "worker" && a.Action == "stop" && st.awaitingDependency() && st.Pending != "" {
			if err := tx.Complete(st.Pending, "", "CANCELLED"); err != nil {
				return store.Reply{}, err
			}
			if err := tx.Emit(id, "", "operation.cancelled", "MANUAL_STOP"); err != nil {
				return store.Reply{}, err
			}
			st.Action, st.Pending = "", ""
		}
		if st.busy() || st.Observed == "unknown" {
			return store.Reply{}, problem(409, "BUSY_OR_UNKNOWN")
		}
		if (a.Action == "run") != (a.LogicalKey != nil) {
			return store.Reply{}, problem(422, "LOGICAL_KEY")
		}
		if a.Action == "stop" || a.Action == "restart" {
			if err = unreferenced(tx, id, false); err != nil {
				return store.Reply{}, err
			}
		}
		if a.Action != "stop" {
			if err = ready(tx, d); err != nil {
				return store.Reply{}, err
			}
		}
		switch a.Action {
		case "start", "restart":
			if d.Kind == "job" {
				if a.Action != "start" {
					return store.Reply{}, problem(422, "UNSUPPORTED_ACTION")
				}
				if row.Desired != "enabled" {
					st.Cursor = time.Now().UTC().Truncate(time.Minute)
				}
				row.Desired = "enabled"
			} else {
				row.Desired = "running"
				st.RetryAt = time.Time{}
				st.Failures = nil
			}
		case "stop":
			row.Desired = "stopped"
			st.RetryAt = time.Time{}
			if d.Kind == "job" {
				row.Desired = "disabled"
			}
		case "run":
			if d.Kind != "job" || *a.LogicalKey == "" || len(*a.LogicalKey) > 512 {
				return store.Reply{}, problem(422, "UNSUPPORTED_ACTION")
			}
			if st.RunID != "" {
				return store.Reply{}, problem(409, "ALREADY_RUNNING")
			}
			if err = tx.Reserve(id, *a.LogicalKey, row.Digest, tx.OpID); err != nil {
				return store.Reply{}, err
			}
			st.LastRunID = ""
			st.LogicalKey = *a.LogicalKey
		default:
			return store.Reply{}, problem(422, "UNSUPPORTED_ACTION")
		}
		st.Action, st.Pending = a.Action, tx.OpID
		if err = st.Save(tx, row); err != nil {
			return store.Reply{}, err
		}
		return reply(202, contracts.Accepted{OperationID: tx.OpID})
	})
	if err == nil && !r.Replay {
		m.enqueue(s, id)
	}
	return r, err
}
func (m *Manager) enqueue(s *slot, id string) {
	if m.closing.Load() || !s.queued.CompareAndSwap(false, true) {
		return
	}
	m.tasks.Go(func() {
		s.Lock()
		defer s.Unlock()
		s.queued.Store(false)
		m.drive(s, id)
	})
}

func finish(tx *store.Tx, row store.Service, st State, code string) error {
	if st.Pending != "" {
		if err := tx.Complete(st.Pending, st.RunID, code); err != nil {
			return err
		}
	}
	st.LastError = code
	st.Pending = ""
	st.Action = ""
	st.LogicalKey = ""
	if err := st.Save(tx, row); err != nil {
		return err
	}
	return tx.Emit(row.ID, st.RunID, "service."+st.Observed, code)
}
func (m *Manager) endAction(row store.Service, st State, code string) error {
	return m.DB.Update(func(tx *store.Tx) error { return finish(tx, row, st, code) })
}

// Called while holding only this service's slot. No transaction spans a process call.
func (m *Manager) drive(s *slot, id string) {
	if m.closing.Load() {
		return
	}
	row, err := m.DB.Get(id)
	if err != nil {
		return
	}
	st, d := StateOf(row), SpecOf(row)
	if st.Observed == "unknown" || d.Kind == "managed" {
		return
	}
	if d.Kind == "job" && st.Action != "run" {
		if st.Pending != "" {
			m.endAction(row, st, "")
		}
		return
	}
	if s.process != nil {
		if st.Action != "stop" && st.Action != "restart" {
			if st.Pending != "" {
				m.endAction(row, st, "")
			}
			return
		}
		st.Observed = "stopping"
		if err = m.DB.Update(func(tx *store.Tx) error { return st.Save(tx, row) }); err != nil {
			return
		}
		grace := SpecOf(store.Service{Manifest: st.ActiveManifest}).StopGraceSeconds
		if err = s.process.Stop(time.Duration(grace) * time.Second); err != nil && !errors.Is(err, os.ErrProcessDone) {
			m.abandon(s, id)
		}
		return // wait() records the exit before restarting or completing a stop
	}
	if st.RunID != "" {
		return
	}
	if row.Desired == "stopped" {
		st.Observed = "stopped"
		m.endAction(row, st, "")
		return
	}
	if d.Kind == "worker" && row.Desired != "running" {
		return
	}
	if err = m.DB.Update(func(tx *store.Tx) error { return ready(tx, d) }); err != nil {
		var issue *Fault
		if d.Kind == "worker" && errors.As(err, &issue) && issue.Code == "DEPENDENCY_NOT_READY" {
			// An upstream may still be recovering. Wait for readiness without
			// charging a crash retry or resubmitting jobs.
			st.Observed = "backoff"
			st.RetryAt = time.Time{}
			st.LastError = "DEPENDENCY_NOT_READY"
			m.DB.Update(func(tx *store.Tx) error {
				if err := st.Save(tx, row); err != nil {
					return err
				}
				return tx.Emit(id, "", "service.backoff", st.LastError)
			})
			return
		}
		st.Observed = "failed"
		m.endAction(row, st, "DEPENDENCY_NOT_READY")
		return
	}
	// Never show a previous run's page as belonging to the next launch.
	st.LastRunID = ""
	run := store.ID()
	var committed bool
	p, err := m.runtime.Start(d, run, st.LogicalKey, func(identity []byte) error {
		st.RunID = run
		st.Observed = "starting"
		st.Health = "unknown"
		st.Misses = 0
		st.ActiveRevision = row.Revision
		st.ActiveManifest = row.Manifest
		err := m.DB.Update(func(tx *store.Tx) error {
			if err := tx.BeginRun(store.Run{ID: run, Service: id, Identity: identity, Revision: row.Revision, Started: time.Now(), LogicalKey: st.LogicalKey}); err != nil {
				return err
			}
			if err := st.Save(tx, row); err != nil {
				return err
			}
			return tx.Emit(id, run, "run.prepared", "ok")
		})
		committed = err == nil
		return err
	})
	if err != nil {
		st.Observed = "failed"
		st.RunID = ""
		st.ActiveRevision = 0
		st.ActiveManifest = nil
		m.DB.Update(func(tx *store.Tx) error {
			if committed {
				if err := tx.EndRun(run, "failed", -1); err != nil {
					return err
				}
			}
			return finish(tx, row, st, "LAUNCH_FAILED")
		})
		return
	}
	s.process = p
	s.nextProbe = time.Time{}
	st.Observed = "running"
	st.RetryAt = time.Time{}
	m.watch(s, id, run, p)
	if err = m.endAction(row, st, ""); err != nil {
		if err := p.Stop(time.Second); err != nil && !errors.Is(err, os.ErrProcessDone) {
			m.abandon(s, id)
		}
	}
}

// abandon runs under the service lock after Stop refused to confirm ownership.
// Keep the run open for a future identity check. An uncancellable Wait may
// return much later, even after the DB has closed, and must not touch it.
func (m *Manager) abandon(s *slot, id string) {
	s.process = nil
	if s.watching != "" {
		s.watching = ""
		m.tasks.Done()
	}
	m.DB.Update(func(tx *store.Tx) error {
		row, err := tx.Get(id)
		if err != nil {
			return err
		}
		return quarantine(tx, row, StateOf(row))
	})
}

func quarantine(tx *store.Tx, row store.Service, st State) error {
	st.Observed, st.Health = "unknown", "unknown"
	st.LastRunID = ""
	return finish(tx, row, st, "IDENTITY_UNKNOWN")
}

func (m *Manager) watch(s *slot, id, run string, p Process) {
	// Only one side (abandon or this callback) releases the wait-group
	// reference. Both test and clear watching while owning the service lock.
	s.watching = run
	m.tasks.Add(1)
	go func() {
		code, waitErr := p.Wait()
		s.Lock()
		defer s.Unlock()
		if s.watching != run {
			return
		}
		s.watching = ""
		defer m.tasks.Done()
		s.process = nil
		restart := false
		err := m.DB.Update(func(tx *store.Tx) error {
			row, err := tx.Get(id)
			if err != nil {
				return err
			}
			st := StateOf(row)
			if st.RunID != run {
				return errors.New("run changed")
			}
			if waitErr != nil && !errors.Is(waitErr, ErrExitUnknown) {
				return quarantine(tx, row, st)
			}
			d := st.activeSpec(row)
			st.LastRunID = run
			st.RunID = ""
			st.ActiveRevision = 0
			st.Health = "unknown"
			st.ActiveManifest = nil
			outcome := ""
			st.Observed = "stopped"
			switch {
			case d.Kind == "job":
				st.Observed = "succeeded"
				if waitErr != nil {
					st.Observed = "failed"
					outcome = "RECONCILE_RECEIPT"
				} else if code != 0 {
					st.Observed = "failed"
					outcome = "JOB_FAILED"
				}
			case row.Desired == "stopped" || m.closing.Load():
			case st.Action == "restart":
				restart = true
			case waitErr != nil:
				// Ownership was verified and the process is gone. Its exit
				// status cannot justify an automatic on-failure restart.
				outcome = "EXIT_UNKNOWN"
				if d.Restart == "always" {
					st.Failed(time.Now())
				} else {
					st.Observed = "failed"
				}
			case d.Restart == "always" || code != 0 && d.Restart == "on-failure":
				st.Failed(time.Now())
			case code != 0:
				st.Observed = "failed"
				outcome = "EXIT_NONZERO"
			}
			if err := tx.EndRun(run, st.Observed, code); err != nil {
				return err
			}
			result := st.Observed
			if waitErr != nil {
				result = "EXIT_UNKNOWN"
			}
			if err := tx.Emit(id, run, "run.exited", result); err != nil {
				return err
			}
			if restart {
				return st.Save(tx, row)
			}
			return finish(tx, row, st, outcome)
		})
		if err == nil && restart {
			m.drive(s, id)
		}
	}()
}

// Recover never resubmits an interrupted job. An ambiguous identity requires manual inspection.
func (m *Manager) Recover() error {
	rows, err := m.DB.List()
	if err != nil {
		return err
	}
	var resume []string
	for _, row := range rows {
		st := StateOf(row)
		d := SpecOf(row)
		s := m.slot(row.ID)
		if st.RunID != "" {
			run, err := m.DB.Current(row.ID)
			if err != nil {
				return err
			}
			if run.ID != st.RunID {
				if err := m.DB.Update(func(tx *store.Tx) error { return quarantine(tx, row, st) }); err != nil {
					return err
				}
				continue
			}
			p, err := m.runtime.Adopt(run)
			if err != nil {
				if !errors.Is(err, os.ErrProcessDone) {
					if err = m.DB.Update(func(tx *store.Tx) error { return quarantine(tx, row, st) }); err != nil {
						return err
					}
					continue
				}
				if err = m.DB.Update(func(tx *store.Tx) error {
					if err := tx.EndRun(run.ID, "unknown", -1); err != nil {
						return err
					}
					if err := tx.Emit(row.ID, run.ID, "run.exited", "EXIT_UNKNOWN"); err != nil {
						return err
					}
					if st.Observed == "running" || st.Observed == "stopping" {
						st.LastRunID = run.ID
					}
					st.RunID = ""
					st.Health = "unknown"
					st.ActiveRevision = 0
					st.ActiveManifest = nil
					st.Observed = "stopped"
					if d.Kind == "job" {
						st.Observed = "failed"
						return finish(tx, row, st, "RECONCILE_RECEIPT")
					}
					if st.Action == "stop" {
						return finish(tx, row, st, "")
					}
					return st.Save(tx, row)
				}); err != nil {
					return err
				}
			} else {
				s.Lock()
				s.process = p
				st.LastRunID = ""
				st.Observed = "running"
				st.Health = "unknown"
				st.Misses = 0
				if st.Action != "stop" && st.Action != "restart" {
					err = m.endAction(row, st, "")
				}
				m.watch(s, row.ID, run.ID, p)
				s.Unlock()
				if err != nil {
					return err
				}
			}
		} else if st.Action == "run" {
			st.Observed = "failed"
			st.LastRunID = ""
			if err = m.endAction(row, st, "RECONCILE_RECEIPT"); err != nil {
				return err
			}
			continue
		}
		if st.Pending != "" || d.Kind == "worker" && row.Desired == "running" && st.Observed == "stopped" {
			resume = append(resume, row.ID)
		}
	}
	// Check every existing identity before allowing even the first dependent
	// to start. The readiness check and Tick converge each dependency level.
	for _, id := range resume {
		m.enqueue(m.slot(id), id)
	}
	return nil
}

func (m *Manager) Tick(now time.Time) {
	if m.closing.Load() {
		return
	}
	rows, err := m.DB.List()
	if err != nil {
		return
	}
	for _, r := range rows {
		s := m.slot(r.ID)
		if !s.TryLock() {
			continue
		}
		row, err := m.DB.Get(r.ID)
		if err == nil {
			m.tick(s, row, now)
		}
		s.Unlock()
	}
}
func (m *Manager) tick(s *slot, row store.Service, now time.Time) {
	st, d := StateOf(row), SpecOf(row)
	if m.closing.Load() || st.Observed == "unknown" || (st.busy() && !st.awaitingDependency()) {
		return
	}
	if s.process != nil {
		active := SpecOf(store.Service{Manifest: st.ActiveManifest})
		if active.HealthPort > 0 && !now.Before(s.nextProbe) {
			s.nextProbe = now.Add(5 * time.Second)
			run := st.RunID
			m.tasks.Go(func() {
				ok := readHealth(healthURL(active.HealthPort))
				s.Lock()
				defer s.Unlock()
				m.DB.Update(func(tx *store.Tx) error {
					r, err := tx.Get(row.ID)
					if err != nil {
						return err
					}
					v := StateOf(r)
					if v.RunID != run || v.Observed != "running" {
						return nil
					}
					old := v.Health
					v.HealthResult(ok)
					if err = v.Save(tx, r); err != nil {
						return err
					}
					if old != v.Health {
						return tx.Emit(r.ID, run, "health", v.Health)
					}
					return nil
				})
			})
		}
	}
	if d.Kind == "worker" && row.Desired == "running" && st.Observed == "backoff" && !st.RetryAt.After(now) {
		if st.awaitingDependency() && m.DB.Update(func(tx *store.Tx) error { return ready(tx, d) }) != nil {
			return
		}
		m.enqueue(s, row.ID)
	}
	if d.Kind != "job" || row.Desired != "enabled" || !now.UTC().Truncate(time.Minute).After(st.Cursor) {
		return
	}
	key, miss := st.Due(d, now)
	launch := false
	err := m.DB.Update(func(tx *store.Tx) error {
		if miss {
			if err := tx.Emit(row.ID, "", "job.skipped", "missed"); err != nil {
				return err
			}
		}
		if key != "" {
			if s.process != nil || ready(tx, d) != nil {
				if err := tx.Emit(row.ID, st.RunID, "job.skipped", "busy_or_not_ready"); err != nil {
					return err
				}
			} else if err := tx.Reserve(row.ID, key, row.Digest, "scheduler"); err == nil {
				st.Action = "run"
				st.LastRunID = ""
				st.LogicalKey = key
				launch = true
			} else if !errors.Is(err, store.ErrDuplicate) {
				return err
			}
		}
		return st.Save(tx, row)
	})
	if err == nil && launch {
		m.enqueue(s, row.ID)
	}
}

func (m *Manager) Shutdown() {
	m.closing.Store(true)
	m.slots.Range(func(key, value any) bool {
		s := value.(*slot)
		s.Lock()
		defer s.Unlock()
		if s.process != nil {
			if err := s.process.Stop(2 * time.Second); err != nil && !errors.Is(err, os.ErrProcessDone) {
				m.abandon(s, key.(string))
			}
		}
		return true
	})
	m.tasks.Wait()
}
