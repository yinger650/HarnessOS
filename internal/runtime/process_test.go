//go:build linux || darwin

package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Only this test executable supports these finite, offline fixture modes.
func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == "--fixture" {
		os.Exit(fixture(os.Args[2]))
	}
	os.Exit(m.Run())
}

func fixture(mode string) int {
	switch mode {
	case "inspect":
		wd, _ := os.Getwd()
		fmt.Fprint(os.Stderr, "fixture stderr")
		if err := json.NewEncoder(os.Stdout).Encode([][]string{os.Args, os.Environ(), {wd}}); err != nil {
			return 1
		}
		return 23
	case "commit":
		if err := os.WriteFile("executed", []byte("yes"), 0600); err != nil {
			return 2
		}
		return 0
	case "release":
		wd, _ := os.Getwd()
		p, err := Start(Spec{Argv: []string{os.Args[0], "--fixture", "peer"}, Dir: wd}, func(Identity) error { return nil })
		if err != nil || json.NewEncoder(os.Stdout).Encode(p.Identity()) != nil {
			return 9
		}
		return 0
	case "interrupt":
		wd, _ := os.Getwd()
		_, _ = Start(Spec{Argv: []string{os.Args[0], "--fixture", "commit"}, Dir: wd}, func(id Identity) error {
			// Exit with the gate open but before the commit acknowledges.
			if err := json.NewEncoder(os.Stdout).Encode(id); err == nil {
				os.Exit(26)
			}
			return errors.New("cannot save test observation")
		})
		return 3
	case "root", "middle", "stubborn", "peer":
		term := make(chan os.Signal, 1)
		signal.Notify(term, unix.SIGTERM)
		if next := map[string]string{"root": "middle", "middle": "stubborn"}[mode]; next != "" {
			cmd := exec.Command(os.Args[0], "--fixture", next)
			if err := cmd.Start(); err != nil {
				return 4
			}
		}
		if err := os.WriteFile(mode, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			return 5
		}
		deadline := time.After(12 * time.Second)
		for {
			select {
			case <-term:
				if err := os.WriteFile(mode+".term", []byte("seen"), 0600); err != nil {
					return 6
				}
				if mode != "stubborn" {
					return 0
				}
			case <-deadline:
				return 7
			}
		}
	default:
		return 8
	}
}

func fixtureSpec(t *testing.T, mode string) Spec {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Spec{Argv: []string{path, "--fixture", mode}, Dir: t.TempDir()}
}

func started(t *testing.T, s Spec) *Process {
	t.Helper()
	var saved Identity
	p, err := Start(s, func(id Identity) error {
		saved = id
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop(0) })
	if p.Identity() != saved || saved.PID <= 1 || saved.PGID != saved.PID || saved.UID != os.Geteuid() || saved.StartTime <= 0 || saved.BootID == "" {
		t.Fatalf("invalid handoff: %+v", saved)
	}
	return p
}

func eventually(t *testing.T, event string, check func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !check() {
		select {
		case <-deadline:
			t.Fatalf("timed out waiting for %s", event)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func ready(t *testing.T, dir, name string) int {
	t.Helper()
	var pid int
	eventually(t, name, func() bool {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(string(data))
		return err == nil && pid > 1
	})
	return pid
}

func absent(t *testing.T, dir, name string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s unexpected file or stat failure: %v", name, err)
	}
}

func exited(t *testing.T, pid int) {
	t.Helper()
	eventually(t, fmt.Sprintf("exit of %d", pid), func() bool {
		// Reap orphaned test descendants on Linux containers without init.
		_, _ = unix.Wait4(pid, nil, unix.WNOHANG, nil)
		return errors.Is(unix.Kill(pid, 0), unix.ESRCH)
	})
}

func TestStopThreeGenerations(t *testing.T) {
	peerSpec := fixtureSpec(t, "peer")
	peer := started(t, peerSpec)
	ready(t, peerSpec.Dir, "peer")
	s := fixtureSpec(t, "root")
	p := started(t, s)
	var tree []int
	for _, name := range []string{"root", "middle", "stubborn"} {
		pid := ready(t, s.Dir, name)
		pgid, err := unix.Getpgid(pid)
		if err != nil || pgid != p.Identity().PGID || pgid == peer.Identity().PGID {
			t.Fatalf("%s in wrong group: %d %v", name, pgid, err)
		}
		tree = append(tree, pid)
	}
	t.Logf("before: target tree %v, peer %d", tree, peer.Identity().PID)
	wrong := p.Identity()
	wrong.PID, wrong.PGID = tree[1], tree[1]
	if err := (&Process{id: wrong}).Stop(0); !errors.Is(err, ErrIdentity) {
		t.Errorf("non-leader PID reported as safely stopped: %v", err)
	}
	const grace = 250 * time.Millisecond
	begin := time.Now()
	if err := p.Stop(grace); err != nil {
		t.Fatal(err)
	}
	if time.Since(begin) < grace {
		t.Fatal("killed before grace elapsed")
	}
	_ = p.Wait()
	for _, pid := range tree {
		exited(t, pid)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "stubborn.term")); err != nil {
		t.Fatal("TERM was not observed")
	}
	if err := unix.Kill(peer.Identity().PID, 0); err != nil {
		t.Fatal(err)
	}
	absent(t, peerSpec.Dir, "peer.term")
	t.Logf("after: all target PIDs exited, peer %d unaffected", peer.Identity().PID)
}

func TestStopGracefulAndConcurrent(t *testing.T) {
	s := fixtureSpec(t, "peer")
	p := started(t, s)
	ready(t, s.Dir, "peer")
	results := make(chan error, 6)
	for range 3 {
		go func() { results <- p.Wait() }()
		go func() { results <- p.Stop(3 * time.Second) }()
	}
	for range 6 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(s.Dir, "peer.term")); err != nil || string(data) != "seen" {
		t.Fatal("missing TERM acknowledgement")
	}
	exited(t, p.Identity().PID)
}

func TestRefuseStaleIdentity(t *testing.T) {
	s := fixtureSpec(t, "peer")
	p := started(t, s)
	ready(t, s.Dir, "peer")
	for field, mutate := range map[string]func(*Identity){
		"PID":   func(i *Identity) { i.PID = 0 },
		"PGID":  func(i *Identity) { i.PGID = 1 },
		"UID":   func(i *Identity) { i.UID++ },
		"start": func(i *Identity) { i.StartTime++ },
		"boot":  func(i *Identity) { i.BootID = "old-boot" },
	} {
		bad := p.Identity()
		mutate(&bad)
		if _, err := Adopt(bad); !errors.Is(err, ErrIdentity) {
			t.Fatalf("%s: adopted stale record: %v", field, err)
		}
		stale := &Process{id: bad}
		if err := stale.Stop(0); !errors.Is(err, ErrIdentity) {
			t.Fatalf("%s: unsafe stop: %v", field, err)
		}
		t.Logf("%s mismatch refused", field)
	}
	if err := unix.Kill(p.Identity().PID, 0); err != nil {
		t.Fatal(err)
	}
	absent(t, s.Dir, "peer.term")
}

func TestRecheckBeforeKill(t *testing.T) {
	s := fixtureSpec(t, "peer")
	p := started(t, s)
	ready(t, s.Dir, "peer")
	id := p.Identity()
	stale := id
	stale.StartTime++
	before := members{id.PID: stale}
	live := members{id.PID: id}
	if err := signalGroup(id, before, live, unix.SIGKILL); !errors.Is(err, ErrIdentity) {
		t.Fatalf("stale pre-TERM identity authorized KILL: %v", err)
	}
	if err := unix.Kill(id.PID, 0); err != nil {
		t.Fatal(err)
	}
}

func TestAdoptAndObserveExit(t *testing.T) {
	s := fixtureSpec(t, "release")
	cmd := exec.Command(s.Argv[0], s.Argv[1:]...)
	cmd.Dir, cmd.Env = s.Dir, []string{}
	data, err := cmd.Output()
	var id Identity
	if err != nil || json.Unmarshal(data, &id) != nil || id.PID <= 1 {
		t.Fatalf("release: %v", err)
	}
	if ready(t, s.Dir, "peer") != id.PID {
		t.Fatal("unexpected PID after parent exit")
	}
	recovered, err := Adopt(id)
	if err != nil {
		t.Fatal(err)
	}
	if err = recovered.Stop(3 * time.Second); err != nil {
		t.Fatal(err)
	}
	if err = recovered.Wait(); !errors.Is(err, ErrExitUnknown) {
		t.Fatalf("inferred non-child exit: %v", err)
	}
	exited(t, id.PID)
	if _, err := Adopt(id); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("re-adopted dead child: %v", err)
	}
}

func TestAbortBeforeExec(t *testing.T) {
	s := fixtureSpec(t, "commit")
	denied := errors.New("simulated commit failure")
	var gate int
	p, err := Start(s, func(id Identity) error {
		gate = id.PID
		absent(t, s.Dir, "executed")
		return denied
	})
	if !errors.Is(err, denied) || p != nil || gate <= 1 {
		t.Fatalf("missing abort: %v", err)
	}
	exited(t, gate)
	absent(t, s.Dir, "executed")
}

func TestInterruptedParent(t *testing.T) {
	s := fixtureSpec(t, "interrupt")
	cmd := exec.Command(s.Argv[0], s.Argv[1:]...)
	cmd.Dir, cmd.Env = s.Dir, []string{}
	data, err := cmd.Output()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 26 {
		t.Fatalf("parent: %v", err)
	}
	var id Identity
	if err = json.Unmarshal(data, &id); err != nil || id.PID <= 1 {
		t.Fatalf("gate identity: %v", err)
	}
	exited(t, id.PID)
	absent(t, s.Dir, "executed")
	t.Log("parent interrupted before commit, launcher exited, no service marker")
}

func TestLiteralArgvAndEnvironment(t *testing.T) {
	t.Setenv("HOS_CONTROL_SECRET", "fake-control")
	t.Setenv("PATH", "/missing")
	s := fixtureSpec(t, "inspect")
	data, err := os.ReadFile(s.Argv[0])
	if err != nil {
		t.Fatal(err)
	}
	s.Dir = filepath.Join(s.Dir, "工作 目录")
	if err = os.Mkdir(s.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	s.Argv[0] = filepath.Join(s.Dir, "夹具 测试")
	if err = os.WriteFile(s.Argv[0], data, 0700); err != nil {
		t.Fatal(err)
	}
	s.Argv = append(s.Argv, "$(touch executed); * ../literal", "带 空格")
	s.Env = []string{"HOS_RUN_ID=run-1", "HOS_ONEPAGE_FILE=" + filepath.Join(s.Dir, "page.json")}
	var out, stderr bytes.Buffer
	s.Stdout, s.Stderr = &out, &stderr
	p := started(t, s)
	var exit *exec.ExitError
	if err = p.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("exit: %v", err)
	}
	var seen [][]string
	dir, err := filepath.EvalSymlinks(s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.Bytes(), &seen); err != nil || len(seen) != 3 ||
		!slices.Equal(seen[0], s.Argv) || !slices.Equal(seen[1], s.Env) || !slices.Equal(seen[2], []string{dir}) ||
		stderr.String() != "fixture stderr" {
		t.Fatalf("literal exec, environment or streams changed: %v %q %q", err, seen, stderr.String())
	}
	absent(t, s.Dir, "executed")
}

func TestInvalidSpec(t *testing.T) {
	s := fixtureSpec(t, "commit")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(s.Dir, link); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Spec{
		{Dir: s.Dir}, {Argv: []string{"relative"}, Dir: s.Dir},
		{Argv: s.Argv, Dir: "."}, {Argv: s.Argv, Dir: s.Dir + "/.."},
		{Argv: s.Argv, Dir: link + "/."},
		{Argv: s.Argv, Dir: s.Dir, Env: []string{"PATH=/bin"}},
		{Argv: s.Argv, Dir: s.Dir, Env: []string{"HOS_CONTROL_SECRET=dummy"}},
		{Argv: s.Argv, Dir: s.Dir, Env: []string{"HOS_RUN_ID=1", "HOS_RUN_ID=2"}},
		{Argv: append(s.Argv, "bad\x00arg"), Dir: s.Dir},
	} {
		called := false
		if p, err := Start(bad, func(Identity) error { called = true; return nil }); err == nil || p != nil || called {
			t.Fatal("invalid input reached launcher")
		}
	}
	if p, err := Start(s, nil); err == nil || p != nil {
		t.Fatal("missing commit callback accepted")
	}
	absent(t, s.Dir, "executed")
}

func TestExecFailure(t *testing.T) {
	s := fixtureSpec(t, "commit")
	s.Argv[0] = filepath.Join(s.Dir, "bad-format")
	if err := os.WriteFile(s.Argv[0], []byte("no executable format"), 0700); err != nil {
		t.Fatal(err)
	}
	var gate int
	if p, err := Start(s, func(id Identity) error { gate = id.PID; return nil }); err == nil || p != nil || gate <= 1 {
		t.Fatalf("exec error not acknowledged: %v", err)
	}
	exited(t, gate)
}

func TestFreezeValidatedInput(t *testing.T) {
	s := fixtureSpec(t, "inspect")
	s.Env = []string{"HOS_RUN_ID=original"}
	var out bytes.Buffer
	s.Stdout = &out
	p, err := Start(s, func(Identity) error {
		// A callback retaining the caller's slices must not be able to
		// replace the approved request during the commit.
		s.Argv[2] = "commit"
		s.Env[0] = "HOS_CONTROL_SECRET=dummy"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err = p.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("mutated argv reached exec: %v", err)
	}
	if !bytes.Contains(out.Bytes(), []byte("HOS_RUN_ID=original")) || bytes.Contains(out.Bytes(), []byte("HOS_CONTROL_SECRET")) {
		t.Fatal("mutated environment reached exec")
	}
	absent(t, s.Dir, "executed")
}
