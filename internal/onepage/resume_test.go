package onepage

import (
	"os"
	"testing"
)

func TestResumeKeepsDeadline(t *testing.T) {
	path, r := newPage(t)
	publish(t, path, frame(9, "working"))
	prior := check(t, r, 0, "fresh", 81, true)
	resumed := Resume("digest-shadow", "r-7", path, prior)
	*prior.ReceivedAt = "changed"
	prior.Snapshot.Title = "changed"
	same := check(t, resumed, 40, "fresh", 81, false)
	if same.Snapshot.Title != "简报" || *same.ReceivedAt != "2027-01-01T04:00:00Z" {
		t.Fatal("receipt or body changed after adoption")
	}
	stale := check(t, resumed, 90, "stale", 82, true)
	again := Resume("digest-shadow", "r-7", path, stale)
	check(t, again, 89, "stale", 82, false)
	check(t, again, 100, "stale", 82, false)
	publish(t, path, frame(10, "working"))
	fresh := check(t, again, 102, "fresh", 83, true)
	if fresh.Snapshot.Sequence != 10 || *fresh.ReceivedAt != "2027-01-01T04:01:42Z" {
		t.Fatal("new sequence did not recover")
	}
}

func TestResumeRejectsReplay(t *testing.T) {
	path, r := newPage(t)
	publish(t, path, frame(9, "working"))
	prior := check(t, r, 0, "fresh", 81, true)
	for _, replay := range []string{frame(1, "working"), frame(9, "succeeded")} {
		publish(t, path, replay)
		resumed := Resume("digest-shadow", "r-7", path, prior)
		got := check(t, resumed, 2, "error", 82, true)
		if got.Snapshot.Sequence != 9 || got.Snapshot.State != "working" || *got.ReceivedAt != *prior.ReceivedAt {
			t.Fatal("rollback replaced saved frame")
		}
	}
	publish(t, path, frame(9, "working"))
	resumed := Resume("digest-shadow", "r-7", path, prior)
	got := check(t, resumed, 300, "stale", 82, true)
	if *got.ReceivedAt != *prior.ReceivedAt {
		t.Fatal("old file counted as a heartbeat")
	}
}

func TestResumeMatchesBothIDs(t *testing.T) {
	path, r := newPage(t)
	publish(t, path, frame(9, "working"))
	prior := check(t, r, 0, "fresh", 81, true)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][2]string{{"other", "r-7"}, {"digest-shadow", "r-8"}} {
		resumed := Resume(ids[0], ids[1], path, prior)
		p := check(t, resumed, 2, "waiting", 82, true)
		if p.Snapshot != nil || p.ReceivedAt != nil || p.Title != nil {
			t.Fatal("prior body escaped service/run scope")
		}
	}
}

func TestResumeCorruptReceipt(t *testing.T) {
	path, r := newPage(t)
	publish(t, path, frame(9, "working"))
	prior := check(t, r, 0, "fresh", 81, true)
	*prior.ReceivedAt = "malformed"
	resumed := Resume("digest-shadow", "r-7", path, prior)
	bad := check(t, resumed, 10, "error", 82, true)
	if bad.Snapshot != nil || bad.ReceivedAt != nil {
		t.Fatal("invalid receipt restored")
	}
	publish(t, path, frame(10, "working"))
	check(t, resumed, 12, "fresh", 83, true)
}

func TestResumeHistory(t *testing.T) {
	path, r := newPage(t)
	publish(t, path, frame(9, "succeeded"))
	prior, _ := r.Refresh(start, true, true)
	publish(t, path, frame(10, "working"))
	resumed := Resume("digest-shadow", "r-7", path, prior)
	got := check(t, resumed, 180, "history", 81, false)
	if got.Snapshot.Sequence != 9 || got.Snapshot.State != "succeeded" {
		t.Fatal("history replaced")
	}
}
