package control

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yinger650/HarnessOS/internal/store"
)

type reviewUnknown struct {
	waitErr error
	exit    chan struct{}
	once    sync.Once
}

func (p *reviewUnknown) Stop(time.Duration) error { p.once.Do(func() { close(p.exit) }); return nil }
func (p *reviewUnknown) Wait() (int, error)       { <-p.exit; return -1, p.waitErr }

type reviewRuntime struct{ starts atomic.Int32 }

func (r *reviewRuntime) Start(d Spec, id, key string, commit func([]byte) error) (Process, error) {
	if err := commit([]byte("{}")); err != nil {
		return nil, err
	}
	r.starts.Add(1)
	return &reviewUnknown{exit: make(chan struct{}), waitErr: errors.New("identity unverified")}, nil
}
func (*reviewRuntime) Adopt(store.Run) (Process, error) {
	return nil, errors.New("identity unverified")
}

func TestReviewUnknownExit(t *testing.T) {
	for _, action := range []string{"stop", "restart"} {
		t.Run(action, func(t *testing.T) {
			m, _ := newTest(t)
			rt := new(reviewRuntime)
			m.runtime = rt
			if err := put(m, demo("worker"), 0); err != nil {
				t.Fatal(err)
			}
			if err := act(m, "worker", "start", ""); err != nil {
				t.Fatal(err)
			}
			wait(t, func() bool { return observed(m, "worker") == "running" })
			if err := act(m, "worker", action, ""); err != nil {
				t.Fatal(err)
			}
			wait(t, func() bool { row, err := m.DB.Get("worker"); return err == nil && StateOf(row).Pending == "" })
			if state := observed(m, "worker"); state != "unknown" || rt.starts.Load() != 1 {
				t.Errorf("unverified Wait after %s: state=%s starts=%d", action, state, rt.starts.Load())
			}
		})
	}
}

func reserveScheduled(t *testing.T, m *Manager) Spec {
	t.Helper()
	d := demo("job")
	d.Kind = "job"
	d.DailyUTC = "01:30"
	d.Version = "1.2.3"
	if err := put(m, d, 0); err != nil {
		t.Fatal(err)
	}
	// Persist the state tick writes after Reserve and before its enqueue().
	if err := m.DB.Update(func(tx *store.Tx) error {
		row, err := tx.Get(d.ID)
		if err != nil {
			return err
		}
		row.Desired = "enabled"
		st := StateOf(row)
		st.Cursor = time.Date(2027, 1, 1, 1, 29, 0, 0, time.UTC)
		key, _ := st.Due(d, st.Cursor.Add(time.Minute))
		if err := tx.Reserve(row.ID, key, row.Digest, "scheduler"); err != nil {
			return err
		}
		st.Action = "run"
		st.LogicalKey = key
		return st.Save(tx, row)
	}); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestReviewSchedulerInterruption(t *testing.T) {
	m, f := newTest(t)
	d := reserveScheduled(t, m)
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
	row, err := m.DB.Get(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	st := StateOf(row)
	if st.Observed != "failed" || st.LastError != "RECONCILE_RECEIPT" || st.Action != "" || len(f.all()) != 0 {
		t.Fatalf("interrupted scheduled job silently parked: state=%s action=%s lastError=%s starts=%d", st.Observed, st.Action, st.LastError, len(f.all()))
	}
}

func TestReviewActiveManifest(t *testing.T) {
	m, _ := newTest(t)
	a, b, c := demo("a"), demo("b"), demo("c")
	a.HealthPort = 44101
	c.HealthPort = a.HealthPort
	b.DependsOn = []string{"a"}
	if err := put(m, a, 0); err != nil {
		t.Fatal(err)
	}
	if err := act(m, "a", "start", ""); err != nil {
		t.Fatal(err)
	}
	wait(t, func() bool { return observed(m, "a") == "running" })
	if err := put(m, b, 0); err != nil {
		t.Fatal(err)
	}
	if err := act(m, "b", "start", ""); err == nil {
		t.Fatal("unhealthy dependency fixture")
	}
	// Revision 2 only takes effect at restart, revision 1 still owns the port
	// and has not reported a successful health check.
	a.HealthPort = 0
	if err := put(m, a, 1); err != nil {
		t.Fatal(err)
	}
	if err := put(m, c, 0); err == nil {
		t.Error("accepted a port owned by the active revision")
	}
	if err := act(m, "b", "start", ""); err == nil {
		t.Error("started dependent before active revision was ready")
	}
}

func TestReviewRestartConverges(t *testing.T) {
	m, f := newTest(t)
	db, app := demo("z-db"), demo("a-app")
	app.DependsOn = []string{db.ID}
	for _, d := range []Spec{db, app} {
		if err := put(m, d, 0); err != nil {
			t.Fatal(err)
		}
		if err := m.DB.Update(func(tx *store.Tx) error {
			r, err := tx.Get(d.ID)
			if err != nil {
				return err
			}
			r.Desired = "running"
			return tx.Save(r)
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Model slow dependency startup. It is not ready when a-app is considered.
	s := m.slot(db.ID)
	s.Lock()
	if err := m.Recover(); err != nil {
		s.Unlock()
		t.Fatal(err)
	}
	func() {
		defer s.Unlock()
		wait(t, func() bool { return observed(m, app.ID) != "stopped" })
	}()
	wait(t, func() bool { return observed(m, db.ID) == "running" })
	wait(t, func() bool {
		m.Tick(time.Now().Add(time.Minute))
		return observed(m, app.ID) == "running"
	})
	if len(f.all()) != 2 {
		t.Error("expected exactly one instance per service")
	}
}

func TestReservedJobCannotBeReplaced(t *testing.T) {
	for _, action := range []string{"start", "stop", "run", "apply"} {
		t.Run(action, func(t *testing.T) {
			m, f := newTest(t)
			d := reserveScheduled(t, m)
			var err error
			switch action {
			case "apply":
				err = put(m, d, 1)
			case "run":
				err = act(m, d.ID, "run", "manual")
			default:
				err = act(m, d.ID, action, "")
			}
			var issue *Fault
			if !errors.As(err, &issue) || issue.Status != 409 {
				t.Errorf("queued scheduler run overwritten by %s", action)
				return
			}
			row, err := m.DB.Get(d.ID)
			if err != nil {
				t.Fatal(err)
			}
			st := StateOf(row)
			if st.Action != "run" || st.LogicalKey != "job/2027-01-01/1.2.3" || len(f.all()) != 0 {
				t.Fatal("reservation changed")
			}
		})
	}
}

type blockedStop struct{ release chan struct{} }

func (b *blockedStop) Start(_ Spec, _, _ string, commit func([]byte) error) (Process, error) {
	return b, commit([]byte("{}"))
}
func (*blockedStop) Adopt(store.Run) (Process, error) { return nil, errors.New("not used") }
func (*blockedStop) Stop(time.Duration) error         { return errors.New("identity unknown") }
func (b *blockedStop) Wait() (int, error)             { <-b.release; return -1, errors.New("unknown") }

func TestFailedStopDuringShutdown(t *testing.T) {
	m, _ := newTest(t)
	b := &blockedStop{release: make(chan struct{})}
	m.runtime = b
	if err := put(m, demo("worker"), 0); err != nil {
		t.Fatal(err)
	}
	if err := act(m, "worker", "start", ""); err != nil {
		t.Fatal(err)
	}
	wait(t, func() bool { return observed(m, "worker") == "running" })
	done := make(chan struct{})
	go func() { m.Shutdown(); close(done) }()
	select {
	case <-done:
		close(b.release)
	case <-time.After(time.Second):
		close(b.release)
		<-done
		t.Fatal("shutdown blocked on Wait after Stop failed")
	}
	if observed(m, "worker") != "unknown" {
		t.Error("failed stop not quarantined")
	}
	if _, err := m.DB.Current("worker"); err != nil {
		t.Error("uncertain run was discarded", err)
	}
}

func TestLastRunAfterConfirmedExit(t *testing.T) {
	for _, fail := range []bool{false, true} {
		m, f := newTest(t)
		d := demo("job")
		d.Kind = "job"
		d.DailyUTC = "01:30"
		if err := put(m, d, 0); err != nil {
			t.Fatal(err)
		}
		state := func() State {
			row, err := m.DB.Get(d.ID)
			if err != nil {
				t.Fatal(err)
			}
			return StateOf(row)
		}
		if state().LastRunID != "" {
			t.Fatal("new service inherited an old run")
		}
		if err := act(m, d.ID, "run", "first"); err != nil {
			t.Fatal(err)
		}
		wait(t, func() bool { return observed(m, d.ID) == "running" })
		first := state().RunID
		if first == "" || state().LastRunID != "" {
			t.Fatal("wrong live run")
		}
		f.all()[0].finish(0)
		wait(t, func() bool { return observed(m, d.ID) == "succeeded" })
		if got := state(); got.RunID != "" || got.LastRunID != first {
			t.Fatal("completed run not retained")
		}
		f.fail = fail
		if err := act(m, d.ID, "run", "second"); err != nil {
			t.Fatal(err)
		}
		wait(t, func() bool { return state().Pending == "" })
		got := state()
		if got.LastRunID != "" || fail != (got.Observed == "failed") {
			t.Fatal("stale run carried into next launch")
		}
	}
}

func adopted(t *testing.T, m *Manager, d Spec) *reviewUnknown {
	t.Helper()
	if err := put(m, d, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.DB.Update(func(tx *store.Tx) error {
		row, err := tx.Get(d.ID)
		if err != nil {
			return err
		}
		row.Desired = "running"
		st := State{RunID: "adopted", Observed: "running", ActiveRevision: 1, ActiveManifest: row.Manifest}
		if err := st.Save(tx, row); err != nil {
			return err
		}
		return tx.BeginRun(store.Run{ID: st.RunID, Service: d.ID, Revision: 1, Identity: []byte("{}"), Started: time.Now()})
	}); err != nil {
		t.Fatal(err)
	}
	p := &reviewUnknown{exit: make(chan struct{}), waitErr: ErrExitUnknown}
	s := m.slot(d.ID)
	s.Lock()
	s.process = p
	m.watch(s, d.ID, "adopted", p)
	s.Unlock()
	return p
}

func TestAdoptedExitWithoutStatus(t *testing.T) {
	m, f := newTest(t)
	d := demo("worker")
	adopted(t, m, d)
	if err := act(m, d.ID, "restart", ""); err != nil {
		t.Fatal(err)
	}
	wait(t, func() bool { return len(f.all()) == 1 })
	events, _, err := m.DB.Events(0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Run == "adopted" && e.Action == "run.exited" && e.Result == "EXIT_UNKNOWN" {
			return
		}
	}
	t.Fatal("missing explicit audit event for statusless exit")
}

func TestPendingStartDuringRecovery(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		m, f := newTest(t)
		db, app := demo("db"), demo("app")
		app.DependsOn = []string{db.ID}
		for _, d := range []Spec{db, app} {
			if err := put(m, d, 0); err != nil {
				t.Fatal(err)
			}
		}
		pending, err := m.DB.Do(command("actor", "resume", app.ID, "action", 1, nil), func(tx *store.Tx) (store.Reply, error) {
			row, err := tx.Get(app.ID)
			if err != nil {
				return store.Reply{}, err
			}
			row.Desired = "running"
			st := StateOf(row)
			st.Pending = tx.OpID
			st.Action = "start"
			return store.Reply{Code: 202}, st.Save(tx, row)
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Recover(); err != nil {
			t.Fatal(err)
		}
		wait(t, func() bool { return observed(m, app.ID) == "backoff" })
		op, err := m.DB.Operation("actor", pending.OpID)
		if err != nil || op.State != "pending" {
			t.Fatalf("premature completion while waiting for readiness: %s %v", op.State, err)
		}
		if cancel {
			if err := act(m, app.ID, "stop", ""); err != nil {
				t.Fatal(err)
			}
			wait(t, func() bool { return observed(m, app.ID) == "stopped" })
		}
		if err := act(m, db.ID, "start", ""); err != nil {
			t.Fatal(err)
		}
		wait(t, func() bool { return observed(m, db.ID) == "running" })
		wait(t, func() bool {
			m.Tick(time.Now().Add(time.Minute))
			op, err = m.DB.Operation("actor", pending.OpID)
			return err == nil && op.State != "pending"
		})
		if cancel {
			if op.State != "failed" || op.Error == nil || op.Error.Code != "CANCELLED" || observed(m, app.ID) != "stopped" || len(f.all()) != 1 {
				t.Fatal("manual stop did not cancel pending start")
			}
		} else if op.State != "succeeded" || op.RunID == nil || len(f.all()) != 2 {
			t.Fatal("original operation did not receive its run")
		}
	}
}

// A confirmed disappearance with no status must not lock out the next
// deliberate start. It does not prove failure for on-failure restart policy.
func TestVerifiedGoneCanStartManually(t *testing.T) {
	m, f := newTest(t)
	d := demo("worker")
	d.Restart = "on-failure"
	p := adopted(t, m, d)
	p.Stop(0)
	wait(t, func() bool { return observed(m, d.ID) != "running" })
	m.Tick(time.Now().Add(time.Minute))
	if len(f.all()) != 0 {
		t.Fatal("retried without evidence of failure")
	}
	if err := act(m, d.ID, "start", ""); err != nil {
		t.Fatalf("verified exit blocked manual start: %v", err)
	}
	wait(t, func() bool { return observed(m, d.ID) == "running" })
}
