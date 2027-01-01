package control

import (
	"encoding/json"
	"errors"
	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/store"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fake struct {
	mu   sync.Mutex
	runs []*child
	fail bool
}
type child struct {
	exit chan int
	once sync.Once
}

func (p *child) Stop(time.Duration) error { p.finish(0); return nil }
func (p *child) finish(n int)             { p.once.Do(func() { p.exit <- n }) }
func (p *child) Wait() (int, error)       { return <-p.exit, nil }
func (f *fake) Start(d Spec, run, key string, commit func([]byte) error) (Process, error) {
	if f.fail {
		return nil, errors.New("blocked")
	}
	if err := commit([]byte("{}")); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	p := &child{exit: make(chan int, 1)}
	f.runs = append(f.runs, p)
	return p, nil
}
func (f *fake) Adopt(store.Run) (Process, error) { return nil, os.ErrProcessDone }
func (f *fake) all() []*child {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*child(nil), f.runs...)
}
func newTest(t *testing.T) (*Manager, *fake) {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "hos"))
	if err != nil {
		t.Fatal(err)
	}
	f := new(fake)
	m := New(s, f)
	t.Cleanup(func() { m.Shutdown(); s.Close() })
	return m, f
}
func demo(id string) Spec {
	return Spec{ID: id, Kind: "worker", Restart: "never", StopGraceSeconds: 1, Argv: []string{"/bin/echo"}, CWD: "/"}
}
func put(m *Manager, d Spec, rev int64) error {
	raw, _ := json.Marshal(d)
	_, err := m.Apply("actor", store.ID(), d, raw, rev)
	return err
}
func act(m *Manager, id, action, key string) error {
	var logical *string
	if key != "" {
		logical = &key
	}
	_, err := m.Action("actor", store.ID(), id, contracts.Action{Action: action, LogicalKey: logical}, 1)
	return err
}
func wait(t *testing.T, fn func() bool) {
	t.Helper()
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition timeout")
}
func observed(m *Manager, id string) string { row, _ := m.DB.Get(id); return StateOf(row).Observed }
func TestDependencyProtection(t *testing.T) {
	m, _ := newTest(t)
	a, b := demo("a"), demo("b")
	b.DependsOn = []string{"a"}
	if put(m, b, 0) == nil || put(m, a, 0) != nil || put(m, b, 0) != nil {
		t.Fatal("missing dependency")
	}
	a.DependsOn = []string{"b"}
	if put(m, a, 1) == nil || act(m, "b", "start", "") == nil {
		t.Fatal("accepted cycle or missing readiness")
	}
	if err := act(m, "a", "start", ""); err != nil {
		t.Fatal(err)
	}
	wait(t, func() bool { return observed(m, "a") == "running" })
	if err := act(m, "b", "start", ""); err != nil {
		t.Fatal(err)
	}
	wait(t, func() bool { return observed(m, "b") == "running" })
	var issue *Fault
	if !errors.As(act(m, "a", "stop", ""), &issue) || issue.Code != "DEPENDENTS_ACTIVE" || issue.IDs[0] != "b" {
		t.Fatal(issue)
	}
}
func TestRestartBudgetSurvivesRecovery(t *testing.T) {
	now := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	state := State{}
	for i := 0; i < 5; i++ {
		state.Failed(now)
		if state.Observed != "backoff" || state.RetryAt.Sub(now) < time.Second<<i || state.RetryAt.Sub(now) > time.Second<<i+time.Second {
			t.Fatalf("%+v", state)
		}
		b, _ := json.Marshal(state)
		state = StateOf(store.Service{State: b})
		now = state.RetryAt
	}
	state.Failed(now)
	if state.Observed != "failed" || !state.RetryAt.IsZero() {
		t.Fatalf("%+v", state)
	}
	state.Failed(now.Add(11 * time.Minute))
	if state.Observed != "backoff" {
		t.Fatal("budget never expires")
	}
}
func TestStopDoesNotResurrect(t *testing.T) {
	m, f := newTest(t)
	d := demo("a")
	d.Restart = "always"
	if put(m, d, 0) != nil || act(m, "a", "start", "") != nil {
		t.Fatal("start")
	}
	wait(t, func() bool { return observed(m, "a") == "running" })
	if err := act(m, "a", "stop", ""); err != nil {
		t.Fatal(err)
	}
	f.all()[0].finish(1)
	wait(t, func() bool { return observed(m, "a") == "stopped" })
	m.Tick(time.Now().Add(time.Hour))
	row, _ := m.DB.Get("a")
	if row.Desired != "stopped" || len(f.all()) != 1 {
		t.Fatal("resurrected")
	}
}
func TestJobDedupAndMissedTime(t *testing.T) {
	m, f := newTest(t)
	d := demo("digest")
	d.Kind = "job"
	d.DailyUTC = "01:30"
	if put(m, d, 0) != nil || act(m, d.ID, "run", "day-1") != nil {
		t.Fatal("run")
	}
	wait(t, func() bool { return len(f.all()) == 1 })
	if act(m, d.ID, "run", "day-2") == nil {
		t.Fatal("overlap")
	}
	f.all()[0].finish(0)
	wait(t, func() bool { return observed(m, d.ID) == "succeeded" })
	if act(m, d.ID, "run", "day-1") == nil {
		t.Fatal("duplicate")
	}
	s := State{Cursor: time.Date(2027, 1, 1, 1, 29, 0, 0, time.UTC)}
	if k, miss := s.Due(d, time.Date(2027, 1, 1, 1, 31, 0, 0, time.UTC)); k != "" || !miss {
		t.Fatal("unexpected catch-up")
	}
	next := time.Date(2027, 1, 2, 1, 30, 0, 0, time.UTC)
	if k, miss := s.Due(d, next); k == "" || miss {
		t.Fatal("next day")
	}
	if k, _ := s.Due(d, next.Add(-24*time.Hour)); k != "" {
		t.Fatal("clock rollback")
	}
}
func TestHealthChangesWithoutRestart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"status":"ok"}`)) }))
	defer srv.Close()
	if !readHealth(srv.URL) {
		t.Fatal("healthy")
	}
	s := State{Observed: "running", Health: "healthy"}
	s.HealthResult(false)
	s.HealthResult(false)
	if s.Health != "healthy" {
		t.Fatal("too soon")
	}
	s.HealthResult(false)
	if s.Health != "degraded" {
		t.Fatal(s.Health)
	}
	s.HealthResult(true)
	if s.Observed != "running" || s.Health != "healthy" || len(s.Failures) != 0 {
		t.Fatal("unexpected restart")
	}
}

func TestCrashRecoveryAndInterruptedJob(t *testing.T) {
	m, f := newTest(t)
	d := demo("worker")
	j := demo("job")
	j.Kind = "job"
	j.DailyUTC = "00:30"
	if put(m, d, 0) != nil || put(m, j, 0) != nil {
		t.Fatal("apply")
	}
	err := m.DB.Update(func(tx *store.Tx) error {
		row, err := tx.Get(d.ID)
		if err != nil {
			return err
		}
		row.Desired = "running"
		st := State{RunID: "old", Observed: "running", ActiveRevision: 1, ActiveManifest: row.Manifest}
		if err = st.Save(tx, row); err != nil {
			return err
		}
		return tx.BeginRun(store.Run{ID: "old", Service: d.ID, Revision: 1, Identity: []byte("{}"), Started: time.Now()})
	})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := m.DB.Do(command("actor", "key", "job", "run", 1, nil), func(tx *store.Tx) (store.Reply, error) {
		row, err := tx.Get("job")
		if err != nil {
			return store.Reply{}, err
		}
		if err = tx.Reserve("job", "once", row.Digest, tx.OpID); err != nil {
			return store.Reply{}, err
		}
		st := State{Pending: tx.OpID, Action: "run", LogicalKey: "once"}
		return store.Reply{Code: 202}, st.Save(tx, row)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
	wait(t, func() bool { return observed(m, d.ID) == "running" })
	op, err := m.DB.Operation("actor", reply.OpID)
	if err != nil || op.State != "failed" || len(f.all()) != 1 || observed(m, j.ID) != "failed" {
		t.Fatal("unsafe replay", op, err)
	}
}
