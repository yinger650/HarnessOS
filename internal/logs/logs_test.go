package logs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func write(t *testing.T, w io.Writer, text string) {
	t.Helper()
	if n, err := io.WriteString(w, text); err != nil || n != len(text) {
		t.Fatalf("wrote %d/%d: %v", n, len(text), err)
	}
}

func TestSplitSecrets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	const sentinel = "demo-marker-937"
	w, err := Open(dir, sentinel)
	if err != nil {
		t.Fatal(err)
	}
	write(t, w, "hello\r\npartial demo-")
	write(t, w, "marker-937\n")
	write(t, w, "{\"api_key\": \"hidden one\"}\nAuthorization: Bearer hidden-two\n")
	write(t, w, "https://service.invalid/?token=hidden-three\nPASSword = hidden-four\n")
	write(t, w, "Bearer hidden-five\nCookie: hidden-six\n")
	write(t, w, strings.Repeat("x", 16*1024-5)+"demo-")
	write(t, w, "marker-937\n")
	write(t, w, strings.Repeat("y", 16*1024)+"\n")
	write(t, w, "<script>literal</script>\ntrailing "+sentinel)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if n, err := w.Write([]byte("late")); n != 0 || !errors.Is(err, os.ErrClosed) {
		t.Fatal(n, err)
	}
	if n := w.Dropped(); n != 1 {
		t.Fatalf("oversized drops %d", n)
	}
	rows, err := Tail(dir, 500)
	if err != nil || len(rows) != 11 || rows[0] != "hello" || len(rows[8]) != 16*1024 || rows[9] != "<script>literal</script>" {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
	data := strings.Join(rows, "\n")
	if strings.Contains(data, "demo-") || strings.Contains(data, "hidden") || strings.Contains(data, "marker-937") || !strings.Contains(data, "[REDACTED]") {
		t.Error("unsafe tail")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatal("missing logs", err)
	}
	for _, file := range entries {
		info, err := file.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			t.Fatal("unsafe file permissions", err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil || bytes.Contains(raw, []byte("demo-")) || bytes.Contains(raw, []byte("marker-937")) || bytes.Contains(raw, []byte("hidden")) {
			t.Fatal("secret reached disk", err)
		}
	}
}

func TestRotationAndTail(t *testing.T) {
	if fileLimit != 10<<20 || fileCount != 5 {
		t.Fatal("production retention changed")
	}
	dir := filepath.Join(t.TempDir(), "logs")
	sink, err := openSink(dir, 8)
	if err != nil {
		t.Fatal(err)
	}
	w := newWriter(dir, sink, time.Now, nil)
	for i := 0; i < 15; i++ {
		write(t, w, fmt.Sprintf("%03d\n", i))
	}
	rows, err := w.Tail(3)
	if err != nil || !slices.Equal(rows, []string{"012", "013", "014"}) {
		t.Fatal(rows, err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 5 {
		t.Fatal("retention", len(entries), err)
	}
	for _, file := range entries {
		info, err := file.Info()
		if err != nil || info.Size() > 8 {
			t.Fatalf("rotation size %v %v", info, err)
		}
	}
	rows, err = Tail(dir, 500)
	if err != nil || !slices.Equal(rows, []string{"006", "007", "008", "009", "010", "011", "012", "013", "014"}) {
		t.Fatal(rows, err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	write(t, reopened, "015\n")
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	if rows, err := Tail(dir, 2); err != nil || !slices.Equal(rows, []string{"014", "015"}) {
		t.Fatal(rows, err)
	}
	for _, n := range []int{0, 501, -1} {
		if _, err := Tail(dir, n); err == nil {
			t.Error("invalid tail accepted", n)
		}
	}
}

func TestRejectUnsafeLog(t *testing.T) {
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		home := t.TempDir()
		dir := filepath.Join(home, "logs")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		other := filepath.Join(home, "outside")
		if err := os.WriteFile(other, []byte("private\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := link(other, filepath.Join(dir, fileName(0))); err != nil {
			t.Fatal(err)
		}
		if w, err := Open(dir); err == nil {
			w.Close()
			t.Error("unsafe sink accepted")
		}
		if rows, err := Tail(dir, 5); err == nil || len(rows) > 0 {
			t.Error("unsafe source accepted")
		}
		if got, err := os.ReadFile(other); err != nil || string(got) != "private\n" {
			t.Fatal("changed external data")
		}
	}
}

func TestConcurrentTail(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 20 {
				if _, err := io.WriteString(w, "one\n"); err != nil {
					t.Error(err)
					return
				}
				if rows, err := w.Tail(5); err != nil || len(rows) == 0 || len(rows) > 5 {
					t.Error(rows, err)
					return
				}
			}
		})
	}
	wg.Wait()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if rows, err := Tail(dir, 100); err != nil || len(rows) != 80 {
		t.Fatalf("rows=%d err=%v", len(rows), err)
	}
}

func TestFloodFixture(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "logs")
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fixture, err := filepath.Abs("../../tests/fixtures/process.py")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "python3", fixture, "flood")
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "HOS_HOME=" + home, "HOS_RUN_ID=" + filepath.Base(filepath.Dir(home)), "PATH=" + os.Getenv("PATH")}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	rows, err := Tail(dir, 500)
	if err != nil || len(rows) == 0 || uint64(len(rows))+w.Dropped() != 64 || !strings.Contains(rows[0], "burst") {
		t.Fatal(len(rows), w.Dropped(), err)
	}
}

type testSink struct{ write func([]byte) (int, error) }

func (s testSink) Write(p []byte) (int, error) { return s.write(p) }
func (testSink) Close() error                  { return nil }

func TestBlockedSink(t *testing.T) {
	blocked, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	sink := testSink{func(p []byte) (int, error) {
		once.Do(func() { close(blocked); <-release })
		return len(p), nil
	}}
	w := newWriter("", sink, time.Now, nil)
	go func() {
		defer close(done)
		_, _ = io.WriteString(w, "begin\n")
		<-blocked
		_, _ = io.WriteString(w, strings.Repeat("line\n", 100_000))
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("Write blocked on disk")
	}
	close(release)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got := w.Dropped(); got == 0 || got >= 100001 {
		t.Fatal("expected bounded queue overflow", got)
	}
}

func TestRateAndWriteFailure(t *testing.T) {
	now := time.Now()
	sink := testSink{func(p []byte) (int, error) { return len(p), nil }}
	w := newWriter("", sink, func() time.Time { return now }, nil)
	for range linesPerSecond + 2 {
		write(t, w, "a\n")
		w.flush()
	}
	if got := w.Dropped(); got != 2 {
		t.Fatalf("line rate limit, got %d drops", got)
	}
	now = now.Add(time.Second)
	write(t, w, "ok\n")
	if err := w.Close(); err != nil || w.Dropped() != 2 {
		t.Fatal(w.Dropped(), err)
	}

	failure := errors.New("simulated full disk")
	w = newWriter("", testSink{func([]byte) (int, error) { return 0, failure }}, time.Now, nil)
	write(t, w, "first\nsecond\n")
	if err := w.Close(); !errors.Is(err, failure) || w.Dropped() != 2 {
		t.Fatal(w.Dropped(), err)
	}
}

func FuzzLineFragments(f *testing.F) {
	f.Add([]byte("message"), uint16(3))
	f.Add(bytes.Repeat([]byte("z"), 16385), uint16(8192))
	f.Fuzz(func(t *testing.T, prefix []byte, split uint16) {
		if len(prefix) > 1<<16 {
			return
		}
		const marker = "sentinel-423-test"
		var disk bytes.Buffer
		w := newWriter("", testSink{disk.Write}, time.Now, []string{marker})
		line := string(prefix) + marker + "\n"
		cut := int(split) % (len(line) + 1)
		write(t, w, line[:cut])
		write(t, w, line[cut:])
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(disk.Bytes(), []byte(marker)) {
			t.Fatal("unscrubbed marker")
		}
	})
}

func TestTailBoundary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("f", 16<<10)
	write(t, w, "earlier\n"+line+"\n")
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	rows, err := Tail(dir, 1)
	if err != nil || len(rows) != 1 || rows[0] != line {
		t.Fatalf("maximum line lost, rows=%d err=%v", len(rows), err)
	}
}
