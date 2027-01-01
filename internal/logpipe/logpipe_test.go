package logpipe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yinger650/HarnessOS/internal/logs"
)

const fixture = "-test.run=^TestSupervisorExit$"

// The outer test sends the go-ahead only after cmd.Wait has observed the
// supervisor's abrupt exit. The writer is a real process in its own session.
func TestSupervisorExit(t *testing.T) {
	switch os.Getenv("HOS_LOGPIPE_FIXTURE") {
	case "service":
		var token [1]byte
		if _, err := io.ReadFull(os.Stdin, token[:]); err != nil || token[0] != 1 {
			os.Exit(11)
		}
		if _, err := fmt.Fprintln(os.Stdout, "after supervisor exit"); err != nil {
			os.Exit(12)
		}
		if _, err := fmt.Fprint(os.Stderr, "token=isolated-test-value"); err != nil {
			os.Exit(13)
		}
		os.Exit(0)
	case "supervisor":
		sink, err := Open(os.Getenv("HOS_HOME"))
		if err != nil {
			os.Exit(21)
		}
		service := exec.Command(os.Args[0], fixture)
		service.Env = []string{"HOS_LOGPIPE_FIXTURE=service"}
		service.Stdin = os.Stdin
		service.Stdout, service.Stderr = sink.File(), sink.File()
		service.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		err = service.Start()
		sink.Release()
		if err != nil {
			os.Exit(22)
		}
		fmt.Println(service.Process.Pid, sink.cmd.Process.Pid)
		os.Exit(23)
	}
	dir := filepath.Join(t.TempDir(), "logs")
	input, control, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	defer control.Close()
	timeout, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	supervisor := exec.CommandContext(timeout, os.Args[0], fixture)
	supervisor.Env = []string{"HOS_LOGPIPE_FIXTURE=supervisor", "HOS_HOME=" + dir}
	supervisor.Stdin = input
	out, err := supervisor.Output()
	input.Close()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("supervisor exit: %v", err)
	}
	var worker, logger int
	if _, err = fmt.Fscan(bytes.NewReader(out), &worker, &logger); err != nil {
		t.Fatal(err)
	}
	if _, err = control.Write([]byte{1}); err != nil {
		t.Error(err)
	}
	control.Close()
	if runtime.GOOS == "linux" {
		// Only the two known children reparented to the test process.
		for _, pid := range []int{worker, logger} {
			p, err := os.FindProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
			state, err := p.Wait()
			if err != nil || !state.Success() {
				t.Errorf("fixture exit: %v, %v", state, err)
			}
		}
	}
	awaitTail(t, dir, "after supervisor exit", "[REDACTED]")
}

func awaitTail(t *testing.T, dir string, want ...string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		tail, err := logs.Tail(dir, len(want))
		if err != nil {
			t.Fatal(err)
		}
		if slices.Equal(tail, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("tail length %d, want %d matching lines", len(tail), len(want))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newSink(t *testing.T) (*Sink, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "logs")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Release(); _ = s.Wait(5 * time.Second) })
	return s, dir
}

func TestLiveAndFinalTail(t *testing.T) {
	s, dir := newSink(t)
	if _, err := io.WriteString(s.File(), "live\npass"); err != nil {
		t.Fatal(err)
	}
	awaitTail(t, dir, "live")
	if _, err := io.WriteString(s.File(), "word=temporary\nfinal"); err != nil {
		t.Fatal(err)
	}
	s.Release()
	s.Release()
	if err := s.Wait(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(0); err != nil {
		t.Fatal(err)
	}
	awaitTail(t, dir, "live", "[REDACTED]", "final")
}

func TestWaitDoesNotBreakWriters(t *testing.T) {
	s, dir := newSink(t)
	if err := s.Wait(10 * time.Millisecond); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("wait: %v", err)
	}
	if _, err := io.WriteString(s.File(), "still writable\n"); err != nil {
		t.Fatal(err)
	}
	s.Release()
	if err := s.Wait(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	awaitTail(t, dir, "still writable")
}

func TestDroppedIsReported(t *testing.T) {
	s, dir := newSink(t)
	if _, err := io.WriteString(s.File(), strings.Repeat("x", 16385)+"\nkept\n"); err != nil {
		t.Fatal(err)
	}
	s.Release()
	var exit *exec.ExitError
	if err := s.Wait(5 * time.Second); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("want drop error, got %v", err)
	}
	awaitTail(t, dir, "kept")
}

func TestInvalidDestination(t *testing.T) {
	parent := t.TempDir()
	real, link := filepath.Join(parent, "real"), filepath.Join(parent, "link")
	if err := os.Mkdir(real, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"relative", real + "\x00extra", link, filepath.Join(link, "inner")} {
		if s, err := Open(path); err == nil {
			s.Release()
			_ = s.Wait(5 * time.Second)
			t.Fatal("unsafe log destination accepted")
		}
	}
	if entries, err := os.ReadDir(real); err != nil || len(entries) != 0 {
		t.Fatal("touched symlink target")
	}
}

func TestHandshakeTimeout(t *testing.T) {
	if len(os.Args) > 2 && os.Args[2] == "test-no-ack" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(2)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHandshakeTimeout$", "test-no-ack")
	s, err := start(filepath.Join(t.TempDir(), "logs"), cmd, 100*time.Millisecond)
	if !errors.Is(err, os.ErrDeadlineExceeded) || s != nil {
		t.Fatalf("timeout: %v", err)
	}
	if cmd.ProcessState == nil {
		t.Fatal("unreleased logger not reaped")
	}
}

func TestPrivateEntrypoint(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Args = []string{"hosd:log-sink"}
	cmd.Env = []string{}
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 125 {
		t.Fatalf("missing private pipes: %v", err)
	}
}

func TestFailedLaunchReleasesPipe(t *testing.T) {
	s, dir := newSink(t)
	cmd := exec.Command(filepath.Join(t.TempDir(), "absent-fixture"))
	cmd.Stdout, cmd.Stderr = s.File(), s.File()
	err := cmd.Start()
	s.Release()
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixture start: %v", err)
	}
	if err = s.Wait(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if lines, err := logs.Tail(dir, 1); err != nil || len(lines) != 0 {
		t.Fatal("unstarted service wrote a line")
	}
}

func TestMaximumLine(t *testing.T) {
	s, dir := newSink(t)
	last := strings.Repeat("x", 16<<10)
	if _, err := io.WriteString(s.File(), "first\n"+last+"\n"); err != nil {
		t.Fatal(err)
	}
	awaitTail(t, dir, last)
	s.Release()
	if err := s.Wait(5 * time.Second); err != nil {
		t.Fatal(err)
	}
}
