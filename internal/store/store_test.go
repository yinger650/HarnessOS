package store

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setup(t *testing.T) *Store {
	t.Helper()
	root := filepath.Join(t.TempDir(), "私有 工作区")
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func request() Command {
	return Command{Actor: "local", Key: "same", Service: "worker", Action: "apply", Payload: []byte("body")}
}
func seed(tx *Tx) (Reply, error) {
	if err := tx.Save(Service{ID: "worker", Manifest: []byte("{}"), Digest: "hash", Revision: 1, Desired: "stopped"}); err != nil {
		return Reply{}, err
	}
	return Reply{Code: 201, Body: []byte(`{"created":true}`)}, nil
}
func TestAtomicReplay(t *testing.T) {
	s := setup(t)
	var count atomic.Int32
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := s.Do(request(), func(tx *Tx) (Reply, error) { count.Add(1); return seed(tx) })
			if err != nil || result.Code != 201 || string(result.Body) != `{"created":true}` {
				t.Errorf("reply: %v %v", result, err)
			}
		}()
	}
	wg.Wait()
	cmd := request()
	cmd.Payload = []byte("new")
	if _, err := s.Do(cmd, seed); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict: %v", err)
	}
	cmd = request()
	cmd.Action = "stop"
	if _, err := s.Do(cmd, seed); !errors.Is(err, ErrConflict) {
		t.Fatal("action reuse")
	}
	rows, _, err := s.Events(0, 20)
	if err != nil || len(rows) != 1 || count.Load() != 1 {
		t.Fatal(rows, count.Load(), err)
	}
	if _, err := Open(s.Home); !errors.Is(err, ErrBusy) {
		t.Fatalf("second writer: %v", err)
	}
}
func TestCommitFailureNoSideEffect(t *testing.T) {
	s := setup(t)
	s.beforeCommit = func() error { return errors.New("simulated disk failure") }
	launched := false
	if _, err := s.Do(request(), seed); err == nil {
		launched = true
	}
	if launched {
		t.Fatal("side effect before commit")
	}
	if _, err := s.Get("worker"); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	events, _, _ := s.Events(0, 8)
	if len(events) != 0 {
		t.Fatal("event escaped rollback")
	}
	s.beforeCommit = nil
	if res, err := s.Do(request(), seed); err != nil || res.Replay {
		t.Fatal("retry not fresh")
	}
}
func TestInterruptedMigrationAndRecovery(t *testing.T) {
	s := setup(t)
	_, err := s.Do(request(), seed)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Update(func(tx *Tx) error { return tx.Reserve("worker", "2027-01-01", "digest", "run-1") }); err != nil {
		t.Fatal(err)
	}
	if err = s.migrate(2, "DELETE FROM services; BAD SQL"); err == nil {
		t.Fatal("interrupted migration accepted")
	}
	row, err := s.Get("worker")
	if err != nil || row.Revision != 1 {
		t.Fatal("migration did not roll back")
	}
	snaps, _ := filepath.Glob(filepath.Join(s.Home, "backup-*"))
	if len(snaps) != 1 {
		t.Fatal(snaps)
	}
	dest := filepath.Join(t.TempDir(), "isolated")
	if err = Restore(snaps[0], dest); err != nil {
		t.Fatal(err)
	}
	copy, err := Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	records, _, err := copy.Events(0, 10)
	if err != nil || len(records) != 1 || records[0].Seq != 1 {
		t.Fatal(records, err)
	}
	if err = copy.Update(func(tx *Tx) error { return tx.Reserve("worker", "2027-01-01", "digest", "run-2") }); !errors.Is(err, ErrDuplicate) {
		t.Fatal("business key not restored", err)
	}
	if err = Restore(snaps[0], dest); err == nil {
		t.Fatal("must not overwrite live database")
	}
	if err = os.WriteFile(snaps[0], []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = Restore(snaps[0], filepath.Join(t.TempDir(), "bad")); err == nil {
		t.Fatal("accepted corruption")
	}
}
func TestActiveRunAndRetention(t *testing.T) {
	s := setup(t)
	if _, err := s.Do(request(), seed); err != nil {
		t.Fatal(err)
	}
	launch := func(id string) error {
		return s.Update(func(tx *Tx) error {
			return tx.BeginRun(Run{ID: id, Service: "worker", Revision: 1, Identity: []byte("{}"), Started: time.Now().UTC()})
		})
	}
	if launch("first") != nil || launch("double") == nil {
		t.Fatal("run constraint")
	}
	if err := s.Update(func(tx *Tx) error { return tx.EndRun("first", "stopped", 0) }); err != nil {
		t.Fatal(err)
	}
	if err := launch("next"); err != nil {
		t.Fatal(err)
	}
	if x, err := s.Current("worker"); err != nil || x.ID != "next" {
		t.Fatal(x, err)
	}
	if err := s.Update(func(tx *Tx) error { return tx.Emit("worker", "next", "service.started", "ok") }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DELETE FROM events WHERE seq=1"); err != nil {
		t.Fatal(err)
	}
	if ev, reset, err := s.Events(0, 5); err != nil || len(ev) != 1 || ev[0].Seq != 2 || !reset {
		t.Fatal("cursor", ev, reset, err)
	}
}
func TestRejectLinkedDatabase(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "unrelated")
	if err := os.WriteFile(target, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(home, "hos.sqlite")); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(home); err == nil {
		t.Fatal("linked database")
	}
	if buf, _ := os.ReadFile(target); string(buf) != "unchanged" {
		t.Fatal("overwrote target")
	}
}

func TestPendingOperationIsolation(t *testing.T) {
	s := setup(t)
	if _, err := s.Do(request(), seed); err != nil {
		t.Fatal(err)
	}
	c := request()
	c.Key = "next"
	c.Action = "start"
	r, err := s.Do(c, func(tx *Tx) (Reply, error) {
		v, err := tx.Get(c.Service)
		if err != nil {
			return Reply{}, err
		}
		v.Desired = "running"
		return Reply{Code: 202, Body: []byte(tx.OpID)}, tx.Save(v)
	})
	if err != nil || r.OpID != string(r.Body) {
		t.Fatal("pending operation", err)
	}
	if _, err := s.Operation("other", r.OpID); !errors.Is(err, ErrMissing) {
		t.Fatal("cross-actor read")
	}
	if op, err := s.Operation(c.Actor, r.OpID); err != nil || op.State != "pending" {
		t.Fatal(op, err)
	}
	if err = s.Update(func(tx *Tx) error { return tx.Complete(r.OpID, "r1", "") }); err != nil {
		t.Fatal(err)
	}
	if op, err := s.Operation(c.Actor, r.OpID); err != nil || op.State != "succeeded" || op.RunID == nil || *op.RunID != "r1" {
		t.Fatal(op, err)
	}
	replay, err := s.Do(c, seed)
	if err != nil || !replay.Replay || replay.OpID != r.OpID {
		t.Fatal(err)
	}
}
