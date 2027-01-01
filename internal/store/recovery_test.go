package store

import (
	"errors"
	"github.com/yinger650/HarnessOS/contracts"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReviewRefuseAncestorLink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	s, err := Open(filepath.Join(dir, "link", "instance"))
	if err == nil {
		s.Close()
		t.Error("ancestor link accepted")
	}
	if _, err := os.Stat(filepath.Join(real, "instance", "hos.sqlite")); !os.IsNotExist(err) {
		t.Error("database file created through alias")
	}
}

func TestReviewRefuseSnapshotWithNewerSchema(t *testing.T) {
	s := setup(t)
	if _, err := s.Do(request(), seed); err != nil {
		t.Fatal(err)
	}
	if err := s.migrate(2, "CREATE TABLE new_data(v TEXT)"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "snapshot")
	if err := s.Backup(path); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "restore")
	if err := Restore(path, dest); err == nil {
		restored, openErr := Open(dest)
		if openErr == nil {
			restored.Close()
		}
		t.Errorf("restore returned success but reopen returned %v", openErr)
	}
}

func TestReviewNoWalLoss(t *testing.T) {
	s := setup(t)
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Do(request(), seed); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "restore")
	if err := Restore(filepath.Join(s.Home, "hos.sqlite"), dest); err != nil {
		return
	}
	restored, err := Open(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if _, err := restored.Get("worker"); err != nil {
		t.Error("live source accepted and WAL commit missing", err)
	}
}

func TestReviewAtomicAbortAndReplay(t *testing.T) {
	s := setup(t)
	if _, err := s.Do(request(), seed); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	abort := errors.New("abort")
	err := s.Update(func(tx *Tx) error {
		if err := tx.Sample("worker", now, contracts.Sample{At: now.String()}); err != nil {
			return err
		}
		if err := tx.SaveOverride("worker", []byte("test")); err != nil {
			return err
		}
		if err := tx.Emit("worker", "", "override", "expired"); err != nil {
			return err
		}
		return abort
	})
	if err != abort {
		t.Fatal(err)
	}
	if rows, err := s.Samples("worker", time.Time{}); err != nil || len(rows) != 0 {
		t.Fatal("sample rollback")
	}
	if rows, _, err := s.Events(0, 99); err != nil || len(rows) != 1 {
		t.Fatal("event rollback")
	}
	if err := s.Update(func(tx *Tx) error { _, err := tx.Override("worker"); return err }); !errors.Is(err, ErrMissing) {
		t.Fatal("override rollback")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(s.Home)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.Do(request(), seed); err != nil || !got.Replay {
		t.Fatalf("replay after restart %v %v", got, err)
	}
}
