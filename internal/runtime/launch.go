//go:build linux || darwin

// Package runtime supervises trusted foreground services. The control layer
// authorizes the executable and associates the identity with the current run.
// This package is not a sandbox for code running under the same user account.
package runtime

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// Spec contains host-approved input only. Env is the complete environment,
// never an overlay on hosd's environment.
type Spec struct {
	Argv           []string
	Dir            string
	Env            []string
	Stdout, Stderr io.Writer
}

var errSpec = errors.New("invalid service launch specification")

func checkPath(path string, directory bool) error {
	if !filepath.IsAbs(path) || strings.Contains(path+"/", "/../") {
		return errSpec
	}
	info, err := os.Lstat(filepath.Clean(path))
	if err != nil {
		return err
	}
	if directory {
		if !info.IsDir() {
			return errSpec
		}
	} else if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
		return errSpec
	}
	return nil
}

func (s Spec) validate() error {
	if len(s.Argv) == 0 || len(s.Argv) > 64 {
		return errSpec
	}
	for _, arg := range s.Argv {
		if arg == "" || strings.IndexByte(arg, 0) >= 0 || !utf8.ValidString(arg) {
			return errSpec
		}
	}
	seen := map[string]bool{}
	for _, entry := range s.Env {
		name, _, ok := strings.Cut(entry, "=")
		if !ok || seen[name] || strings.IndexByte(entry, 0) >= 0 || !utf8.ValidString(entry) {
			return errSpec
		}
		switch name {
		case "HOS_RUN_ID", "HOS_SERVICE_ID", "HOS_LOGICAL_KEY", "HOS_ONEPAGE_FILE",
			"HOS_DATA_DIR", "HOS_CACHE_DIR", "HOS_TEMP_DIR", "HOS_LOG_DIR":
			seen[name] = true
		default:
			return errSpec
		}
	}
	if err := checkPath(s.Dir, true); err != nil {
		return err
	}
	return checkPath(s.Argv[0], false)
}

// The re-exec has no CLI flags or inherited service arguments. Only two
// private descriptors carry a launch request and a close-on-exec reply.
const launcherName = "hosd:exec-gate"

type launchRequest struct {
	Argv, Env []string
}

func init() {
	if len(os.Args) != 1 || os.Args[0] != launcherName {
		return
	}
	grant := os.NewFile(3, "grant")
	ack := os.NewFile(4, "ack")
	for _, pipe := range []*os.File{grant, ack} {
		info, err := pipe.Stat()
		if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
			os.Exit(125)
		}
		unix.CloseOnExec(int(pipe.Fd()))
	}
	if _, err := ack.Write([]byte{1}); err != nil {
		os.Exit(125)
	}
	var r launchRequest
	if err := json.NewDecoder(grant).Decode(&r); err == nil {
		// Recheck the executable after the commit. Handles may have
		// changed during persistence or the parent may have vanished.
		dir, err := os.Getwd()
		if err == nil && (Spec{Argv: r.Argv, Env: r.Env, Dir: dir}).validate() == nil {
			_ = syscall.Exec(r.Argv[0], r.Argv, r.Env)
		}
	}
	_, _ = ack.Write([]byte{0})
	os.Exit(125)
}

// Start creates a fresh session and process group. persist must durably
// associate the supplied identity with the run before returning nil. The
// launcher keeps the same PID, start time and group across exec.
func Start(s Spec, persist func(Identity) error) (*Process, error) {
	if persist == nil {
		return nil, errSpec
	}
	if err := s.validate(); err != nil {
		return nil, err
	}
	// Freeze the validated slices before invoking any caller code.
	payload, err := json.Marshal(launchRequest{s.Argv, s.Env})
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	grantR, grantW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer grantR.Close()
	defer grantW.Close()
	ackR, ackW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer ackR.Close()
	defer ackW.Close()
	cmd := &exec.Cmd{
		Path: self, Args: []string{launcherName}, Env: []string{}, Dir: s.Dir,
		Stdout: s.Stdout, Stderr: s.Stderr, ExtraFiles: []*os.File{grantR, ackW},
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
		WaitDelay:   time.Second, // a descendant must not hold Wait open forever
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	grantR.Close()
	ackW.Close()
	released := false
	defer func() {
		if !released {
			grantW.Close()
			_ = cmd.Wait()
		}
	}()
	var b [1]byte
	if _, err = io.ReadFull(ackR, b[:]); err != nil || b[0] != 1 {
		return nil, errors.New("launcher did not become ready")
	}
	id, err := inspect(cmd.Process.Pid)
	if err != nil {
		return nil, err
	}
	if !id.valid() {
		return nil, ErrIdentity
	}
	if err = persist(id); err != nil {
		return nil, err
	}
	if _, err = grantW.Write(payload); err != nil {
		return nil, err
	}
	grantW.Close()
	if _, err = io.ReadFull(ackR, b[:]); !errors.Is(err, io.EOF) {
		return nil, errors.New("service exec failed")
	}
	released = true
	return watch(id, cmd.Wait), nil
}
