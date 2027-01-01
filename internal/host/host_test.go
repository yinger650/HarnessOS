package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/control"
	"github.com/yinger650/HarnessOS/internal/onepage"
	"github.com/yinger650/HarnessOS/internal/store"
)

func fixture(t *testing.T) (*Host, string, store.Service) {
	t.Helper()
	base, _ := filepath.EvalSymlinks(t.TempDir())
	dir := filepath.Join(base, "private")
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	h, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Manager.Shutdown)
	raw := []byte(`{"id":"worker","kind":"worker","profile":"ai","alerts":{"rssMiB":120}}`)
	d := control.SpecOf(store.Service{Manifest: raw})
	if _, err = h.Manager.Apply("tester", "a", d, raw, 0); err != nil {
		t.Fatal(err)
	}
	row, err := db.Get(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return h, dir, row
}
func TestRetryProjectionAfterRollback(t *testing.T) {
	h, dir, row := fixture(t)
	now := time.Now()
	p := &process{h: h, service: row.ID, run: "test-run", reader: onepage.New(row.ID, "test-run", filepath.Join(dir, "frame.json"), 0)}
	if err := h.DB.Update(func(tx *store.Tx) error {
		if err := tx.BeginRun(store.Run{ID: p.run, Service: row.ID, Started: now, Revision: 1, Identity: []byte("{}")}); err != nil {
			return err
		}
		_, err := tx.Exec("CREATE TRIGGER reject_page BEFORE INSERT ON pages BEGIN SELECT RAISE(ABORT, 'blocked'); END")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p.refresh(now, false, false)
	if _, run := h.page(row.ID); run != "" {
		t.Fatal("failed projection committed")
	}
	if err := h.DB.Update(func(tx *store.Tx) error { _, err := tx.Exec("DROP TRIGGER reject_page"); return err }); err != nil {
		t.Fatal(err)
	}
	p.refresh(now.Add(time.Second), false, false)
	page, run := h.page(row.ID)
	if run != p.run || page.Revision != 1 || page.Freshness != "waiting" {
		t.Fatal("unchanged projection lost after rollback", page)
	}
	p.refresh(now.Add(2*time.Second), false, false)
	events, _, _ := h.DB.Events(0, 100)
	if len(events) != 2 || events[1].Action != "page.changed" {
		t.Fatal("duplicate page event", events)
	}
}
func TestOverrideOnceAfterReopen(t *testing.T) {
	h, dir, row := fixture(t)
	result, err := h.Boost("user", "boost", row.ID, row.Revision, contracts.Override{RssMiB: 456, TtlSeconds: 60})
	if err != nil || result.Code != 200 {
		t.Fatal(result, err)
	}
	var expires contracts.Expiry
	if json.Unmarshal(result.Body, &expires) != nil || expires.Mode != "alert" {
		t.Fatal("mode")
	}
	at, _ := time.Parse(time.RFC3339Nano, expires.ExpiresAt)
	h.Manager.Shutdown()
	if err = h.DB.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, step := range []struct {
		delta  time.Duration
		expect int64
	}{{-1, 456}, {0, 120}, {time.Hour, 120}} {
		if err = db.Update(func(tx *store.Tx) error {
			limits, err := effective(tx, row, at.Add(step.delta))
			if limits.RssMiB != step.expect {
				t.Error(limits)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	records, _, err := db.Events(0, 99)
	if err != nil || len(records) != 3 || records[2].Action != "override.expired" {
		t.Fatal("expiry not exactly once", err, records)
	}
}
func TestPreflightRejectsLinks(t *testing.T) {
	home := t.TempDir()
	exe := filepath.Join(home, "program")
	if os.WriteFile(exe, []byte("test"), 0700) != nil {
		t.Fatal("fixture")
	}
	alias := filepath.Join(home, "alias")
	if os.Symlink(exe, alias) != nil {
		t.Fatal("fixture")
	}
	d := control.Spec{Kind: "worker", Argv: []string{exe}, CWD: home}
	if code := Validate(d); code != "" {
		t.Fatal(code)
	}
	d.Argv[0] = alias
	if Validate(d) == "" {
		t.Fatal("executable link")
	}
	shell := filepath.Join(home, "bash")
	if err := os.WriteFile(shell, []byte("test"), 0700); err != nil {
		t.Fatal(err)
	}
	d.Argv = []string{shell, "-lc", "echo example"}
	if Validate(d) == "" {
		t.Fatal("inline shell")
	}
	d.Argv = []string{exe, "--api-key", "do-not-print"}
	if Validate(d) == "" {
		t.Fatal("secret")
	}
}

func TestUnverifiedRunCannotStayFresh(t *testing.T) {
	h, _, row := fixture(t)
	for _, tc := range []struct{ kind, observed, run, last, reason, freshness string }{
		{"worker", "unknown", "r1", "", "IDENTITY_UNKNOWN", "fresh"},
		{"job", "failed", "", "r1", "RECONCILE_RECEIPT", "history"},
	} {
		raw, _ := json.Marshal(map[string]string{"kind": tc.kind, "profile": "ai", "id": row.ID})
		row.Manifest = raw
		row.State, _ = json.Marshal(control.State{Observed: tc.observed, RunID: tc.run, LastRunID: tc.last, LastError: tc.reason})
		v := contracts.Page{Source: "native", Freshness: tc.freshness, Revision: 1, Snapshot: &contracts.Snapshot{RunID: "r1", ServiceID: row.ID}}
		body, _ := json.Marshal(v)
		if err := h.DB.Update(func(tx *store.Tx) error {
			_, err := tx.Exec("INSERT OR REPLACE INTO pages VALUES(?,?,?,?)", row.ID, "r1", 1, body)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if p := h.Page(row); p.Freshness != "error" || p.Snapshot == nil {
			t.Errorf("misleading %s state: %s", tc.kind, p.Freshness)
		}
	}
}
