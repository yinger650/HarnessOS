package onepage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
)

var start = time.Date(2027, 1, 1, 12, 0, 0, 0, time.FixedZone("test", 8*3600))

func newPage(t *testing.T) (string, *Reader) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "page.json")
	return path, New("digest-shadow", "r-7", path, 80)
}

func frame(sequence int, state string) string {
	return fmt.Sprintf(`{"version":"hos.page/v1","serviceId":"digest-shadow","runId":"r-7","sequence":%d,"state":"%s","title":"简报","summary":"fixture"}`, sequence, state)
}

func publish(t *testing.T, path, data string) {
	t.Helper()
	tmp := path + ".next"
	if err := os.WriteFile(tmp, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func check(t *testing.T, r *Reader, seconds int, freshness string, revision int64, changed bool) contracts.Page {
	t.Helper()
	page, updated := r.Refresh(start.Add(time.Duration(seconds)*time.Second), false, false)
	if page.Source != "native" || page.Freshness != freshness || page.Revision != revision || updated != changed {
		t.Fatalf("t+%ds: %s revision %d changed=%v, want %s revision %d changed=%v", seconds, page.Freshness, page.Revision, updated, freshness, revision, changed)
	}
	return page
}

func TestFileBoundary(t *testing.T) {
	valid := frame(1, "working")
	exact := valid + strings.Repeat(" ", (64<<10)-len(valid))
	path, r := newPage(t)
	publish(t, path, exact)
	check(t, r, 0, "fresh", 81, true)
	publish(t, path, exact+" ")
	if p := check(t, r, 2, "error", 82, true); p.Snapshot == nil || p.Snapshot.Sequence != 1 {
		t.Fatal("oversize erased snapshot")
	}

	for _, kind := range []string{"symlink", "hardlink", "directory", "fifo"} {
		t.Run(kind, func(t *testing.T) {
			path, r := newPage(t)
			src := filepath.Join(t.TempDir(), "other")
			publish(t, src, valid)
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(src, path)
			case "hardlink":
				err = os.Link(src, path)
			case "directory":
				err = os.Mkdir(path, 0700)
			case "fifo":
				err = syscall.Mkfifo(path, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if check(t, r, 0, "error", 81, true).Snapshot != nil {
				t.Fatal("published a non-private file")
			}
		})
	}
}

func TestDirectoryBinding(t *testing.T) {
	path, r := newPage(t)
	dir := filepath.Dir(path)
	check(t, r, 0, "waiting", 81, true)
	moved := dir + "-original"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	publish(t, path, frame(1, "working"))
	if check(t, r, 2, "error", 82, true).Snapshot != nil {
		t.Fatal("accepted replaced run directory")
	}
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	viaLink := New("digest-shadow", "r-7", filepath.Join(link, "page.json"), 0)
	check(t, viaLink, 0, "error", 1, true)
}

func TestOwner(t *testing.T) {
	// Test the credential policy independently of privileges. Never chown a
	// real file or rely on a particular runner UID.
	if !owned(&syscall.Stat_t{Uid: uint32(os.Geteuid())}) ||
		owned(&syscall.Stat_t{Uid: uint32(os.Geteuid() + 1)}) {
		t.Fatal("owner mismatch was accepted")
	}
}

func TestRejectInvalidFrames(t *testing.T) {
	valid := frame(1, "working")
	extra := func(fields string) string { return valid[:len(valid)-1] + "," + fields + "}" }
	for name, value := range map[string]string{
		"wrong-service":    strings.Replace(valid, "digest-shadow", "other", 1),
		"wrong-run":        strings.Replace(valid, "r-7", "r-8", 1),
		"unknown-version":  strings.Replace(valid, "hos.page/v1", "hos.page/v2", 1),
		"unknown-field":    extra(`"click":"exec"`),
		"nested-field":     extra(`"report":{"id":"a","label":"b","text":"c","url":"x"}`),
		"duplicate":        extra(`"run\u0049d":"r-7"`),
		"nested-duplicate": extra(`"metrics":[{"label":"x","value":"1","value":"2"}]`),
		"trailing":         valid + " {}",
		"invalid-utf8":     strings.Replace(valid, "fixture", "\xff", 1),
		"missing":          `{"serviceId":"digest-shadow","runId":"r-7","sequence":1}`,
		"invalid-state":    frame(1, "unknown"),
		"huge-sequence":    frame(9007199254740992, "working"),
		"zero-sequence":    frame(0, "working"),
		"title-limit":      strings.Replace(valid, "简报", strings.Repeat("字", 61), 1),
		"report-limit":     extra(`"report":{"id":"a","label":"b","text":"` + strings.Repeat("a", 12001) + `"}`),
	} {
		t.Run(name, func(t *testing.T) {
			path, r := newPage(t)
			publish(t, path, value)
			p := check(t, r, 0, "error", 81, true)
			if p.Snapshot != nil || p.Title != nil || p.ReceivedAt != nil || p.State != nil {
				t.Fatal("bad data reached public view")
			}
		})
	}
}

func TestSequenceAndIdentity(t *testing.T) {
	path, r := newPage(t)
	publish(t, path, frame(4, "working"))
	initial := check(t, r, 0, "fresh", 81, true)
	for i, bad := range []string{
		frame(3, "failed"), frame(4, "succeeded"),
		strings.Replace(frame(100, "working"), "r-7", "another", 1),
		strings.Replace(frame(101, "working"), "digest-shadow", "other", 1),
	} {
		publish(t, path, bad)
		p := check(t, r, 2+2*i, "error", 82, i == 0)
		if !reflect.DeepEqual(p.Snapshot, initial.Snapshot) || *initial.ReceivedAt != *p.ReceivedAt {
			t.Fatal("bad frame overwrote last good frame")
		}
	}
	publish(t, path, frame(5, "working"))
	p := check(t, r, 10, "fresh", 83, true)
	if p.Snapshot.Sequence != 5 || *p.ReceivedAt == *initial.ReceivedAt {
		t.Fatal("invalid input advanced sequence counter")
	}
}

func TestHostClock(t *testing.T) {
	path, r := newPage(t)
	p := check(t, r, 0, "waiting", 81, true)
	if p.Snapshot != nil || p.ReceivedAt != nil {
		t.Fatal("waiting view has a snapshot")
	}
	check(t, r, 9, "waiting", 81, false)
	check(t, r, 10, "error", 82, true)
	publish(t, path, frame(1, "working"))
	p = check(t, r, 11, "fresh", 83, true)
	if *p.ReceivedAt != "2027-01-01T04:00:11Z" {
		t.Fatalf("wrong host time: %s", *p.ReceivedAt)
	}
	publish(t, path, frame(2, "working"))
	check(t, r, 12, "fresh", 83, false)
	good := check(t, r, 13, "fresh", 84, true)
	check(t, r, 102, "fresh", 84, false)
	stale := check(t, r, 103, "stale", 85, true)
	if *good.ReceivedAt != *stale.ReceivedAt || stale.Snapshot.Sequence != 2 {
		t.Fatal("re-read extended freshness")
	}
	publish(t, path, frame(3, "working"))
	check(t, r, 104, "fresh", 86, true)
}

func TestFinalRead(t *testing.T) {
	for state, success := range map[string]bool{"succeeded": true, "needs_review": true, "failed": false, "blocked": false} {
		t.Run(state, func(t *testing.T) {
			path, r := newPage(t)
			publish(t, path, frame(1, "working"))
			check(t, r, 0, "fresh", 81, true)
			publish(t, path, frame(2, state))
			p, changed := r.Refresh(start.Add(time.Millisecond), true, success)
			if !changed || p.Revision != 82 || p.Freshness != "history" || p.Snapshot.Sequence != 2 || *p.State != state {
				t.Fatal("missed terminal frame")
			}
			publish(t, path, frame(3, "working"))
			later := check(t, r, 3600, "history", 82, false)
			if !reflect.DeepEqual(p, later) {
				t.Fatal("finished job was changed")
			}
		})
	}
	path, r := newPage(t)
	publish(t, path, frame(1, "succeeded"))
	p := check(t, r, 0, "fresh", 81, true)
	q, changed := r.Refresh(start.Add(time.Second), true, true)
	if !changed || q.Freshness != "history" || *q.ReceivedAt != *p.ReceivedAt {
		t.Fatal("did not recognize prior terminal frame")
	}
}

func TestBadFinalFrame(t *testing.T) {
	for _, tc := range []struct {
		state   string
		success bool
	}{{"succeeded", false}, {"failed", true}, {"working", false}, {"idle", true}} {
		path, r := newPage(t)
		publish(t, path, frame(1, "working"))
		check(t, r, 0, "fresh", 81, true)
		publish(t, path, frame(2, tc.state))
		p, changed := r.Refresh(start.Add(time.Second), true, tc.success)
		if !changed || p.Freshness != "error" || p.Snapshot.Sequence != 1 {
			t.Fatalf("accepted conflicting result %s", tc.state)
		}
	}
	_, r := newPage(t)
	p, changed := r.Refresh(start, true, true)
	if !changed || p.Freshness != "error" || p.Snapshot != nil {
		t.Fatal("missing terminal frame was accepted")
	}
}

func TestProjection(t *testing.T) {
	raw, err := os.ReadFile("../../examples/onepage.json")
	if err != nil {
		t.Fatal(err)
	}
	path, r := newPage(t)
	publish(t, path, string(raw))
	page := check(t, r, 0, "fresh", 81, true)
	s := Summary(page)
	if s.Source != "native" || s.Revision != page.Revision || s.Freshness != page.Freshness ||
		*s.Title != page.Snapshot.Title || *s.State != page.Snapshot.State || *s.ReceivedAt != *page.ReceivedAt {
		t.Fatal("card does not project the same revision")
	}
	event, err := json.Marshal(Event("digest-shadow", page.Revision))
	if err != nil || string(event) != `{"serviceId":"digest-shadow","revision":81}` {
		t.Fatal("unexpected event data")
	}
	body, _ := json.Marshal(s)
	if strings.Contains(string(body), "report") || strings.Contains(string(body), "summary") {
		t.Fatal("card includes report data")
	}
	page.Snapshot.Report.Text = "changed"
	(*page.Snapshot.Metrics)[0].Value = "changed"
	(*page.Snapshot.Stages)[0].Label = "changed"
	*page.Title = "changed"
	*page.ReceivedAt = "changed"
	again := check(t, r, 0, "fresh", 81, false)
	var want contracts.Snapshot
	if json.Unmarshal(raw, &want) != nil || !reflect.DeepEqual(again.Snapshot, &want) || *again.Title != want.Title || *again.ReceivedAt == "changed" {
		t.Fatal("shared mutable page")
	}
}

func TestConcurrentRefresh(t *testing.T) {
	path, r := newPage(t)
	publish(t, path, frame(1, "working"))
	var wg sync.WaitGroup
	updates := make(chan bool, 32)
	for range 32 {
		wg.Go(func() {
			p, changed := r.Refresh(start, false, false)
			if p.Revision != 81 || p.Freshness != "fresh" || p.Snapshot.Title != "简报" {
				t.Error("inconsistent snapshot")
			}
			p.Snapshot.Title = "local"
			updates <- changed
		})
	}
	wg.Wait()
	close(updates)
	count := 0
	for changed := range updates {
		if changed {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one event, got %d", count)
	}
}

func TestPrivateDirectory(t *testing.T) {
	path, r := newPage(t)
	publish(t, path, frame(1, "working"))
	if err := os.Chmod(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	p := check(t, r, 0, "error", 81, true)
	if p.Snapshot != nil {
		t.Fatal("published from shared directory")
	}
	if err := os.Chmod(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	check(t, r, 2, "fresh", 82, true)
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	check(t, r, 4, "error", 83, true)
}

func TestLateRefresh(t *testing.T) {
	path, r := newPage(t)
	publish(t, path, frame(1, "working"))
	check(t, r, 0, "fresh", 81, true)
	check(t, r, 90, "stale", 82, true)
	// An earlier request delayed before acquiring the reader lock cannot
	// make an expired frame fresh or produce a new page.changed event.
	check(t, r, 89, "stale", 82, false)
	publish(t, path, frame(2, "working"))
	check(t, r, 92, "fresh", 83, true)
}
