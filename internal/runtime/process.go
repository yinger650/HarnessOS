//go:build linux || darwin

package runtime

import (
	"errors"
	"math"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

var (
	// ErrIdentity means the run must be quarantined. Do not retry by PID.
	ErrIdentity = errors.New("process group ownership unknown")
	// ErrExitUnknown is the only exit result available after adoption.
	ErrExitUnknown = errors.New("adopted process exited without wait status")
)

// Identity must be persisted as a whole. StartTime is an opaque kernel stamp
// (Linux ticks since boot, Darwin microseconds since the Unix epoch).
type Identity struct {
	PID       int
	PGID      int
	UID       int
	BootID    string
	StartTime int64
}

var bootID = sync.OnceValues(systemBootID)

func (id Identity) valid() bool {
	boot, err := bootID()
	return err == nil && boot != "" && id.BootID == boot &&
		id.PID > 1 && id.PID <= math.MaxInt32 && id.PID != os.Getpid() && id.PID == id.PGID &&
		id.UID == os.Geteuid() && id.StartTime > 0
}

func (id Identity) verify() error {
	if !id.valid() {
		return ErrIdentity
	}
	live, err := inspect(id.PID)
	if errors.Is(err, os.ErrProcessDone) {
		return os.ErrProcessDone
	}
	if err != nil || live != id {
		return ErrIdentity
	}
	sid, err := unix.Getsid(id.PID)
	if errors.Is(err, unix.ESRCH) {
		return os.ErrProcessDone
	}
	if err != nil || sid != id.PID {
		return ErrIdentity
	}
	return nil
}

type Process struct {
	id     Identity
	mu     sync.Mutex
	done   chan struct{}
	result error
}

func (p *Process) Identity() Identity { return p.id }

// Wait is safe for multiple callers. A child exit retains its exec.ExitError.
func (p *Process) Wait() error {
	<-p.done
	return p.result
}

func watch(id Identity, wait func() error) *Process {
	p := &Process{id: id, done: make(chan struct{})}
	go func() {
		err := wait()
		// Stop may still be draining descendants after the leader exits.
		p.mu.Lock()
		defer p.mu.Unlock()
		if members, e := group(id.PGID); e != nil || len(members) > 0 {
			err = ErrIdentity
		}
		p.result = err
		close(p.done)
	}()
	return p
}

// Adopt rechecks a persisted run. An absent leader with a surviving group is
// ambiguous. A non-child is observed by identity only, never by waitpid.
func Adopt(id Identity) (*Process, error) {
	if err := id.verify(); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			if members, e := group(id.PGID); e != nil || len(members) > 0 {
				return nil, ErrIdentity
			}
		}
		return nil, err
	}
	return watch(id, func() error {
		for {
			time.Sleep(100 * time.Millisecond)
			err := id.verify()
			if errors.Is(err, os.ErrProcessDone) {
				return ErrExitUnknown
			}
			if err != nil {
				return err
			}
		}
	}), nil
}

type members map[int]Identity

// drain ignores zombies, which cannot execute or receive another signal.
func drain(pgid int, limit time.Duration) (members, error) {
	deadline := time.Now().Add(limit)
	for {
		live, err := group(pgid)
		if err != nil {
			return nil, ErrIdentity
		}
		remaining := time.Until(deadline)
		if len(live) == 0 || remaining <= 0 {
			return live, nil
		}
		time.Sleep(min(20*time.Millisecond, remaining))
	}
}

// signalGroup requires a live witness from the snapshot taken before TERM.
// The leader may have exited while a stubborn grandchild remains.
func signalGroup(id Identity, before, live members, sig unix.Signal) error {
	for pid, member := range live {
		if member.UID != id.UID || member.PGID != id.PGID || member.BootID != id.BootID ||
			(pid == id.PID && member != id) {
			return ErrIdentity
		}
	}
	for pid, member := range live {
		if before[pid] != member || (sig == unix.SIGTERM && member != id) {
			continue
		}
		sid, err := unix.Getsid(pid)
		if err != nil || sid != id.PID {
			continue
		}
		current, err := inspect(pid)
		if err != nil || current != member {
			continue
		}
		err = unix.Kill(-id.PGID, sig)
		if errors.Is(err, unix.ESRCH) {
			return nil
		}
		return err
	}
	return ErrIdentity
}

// Stop sends TERM to this run's private group, then rechecks ownership before
// escalating. Unknown ownership is an error, never permission to signal.
func (p *Process) Stop(grace time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.done:
		if errors.Is(p.result, ErrIdentity) {
			return ErrIdentity
		}
		return nil
	default:
	}
	id := p.id
	if !id.valid() {
		return ErrIdentity
	}
	before, err := group(id.PGID)
	if err != nil {
		return ErrIdentity
	}
	if len(before) == 0 {
		// An empty PGID alone does not prove the PID is gone. It could
		// have been reused by a non-leader in another group.
		if errors.Is(id.verify(), os.ErrProcessDone) {
			return nil
		}
		return ErrIdentity
	}
	if err = signalGroup(id, before, before, unix.SIGTERM); err != nil {
		return err
	}
	live, err := drain(id.PGID, grace)
	if err != nil || len(live) == 0 {
		return err
	}
	if err = signalGroup(id, before, live, unix.SIGKILL); err != nil {
		return err
	}
	live, err = drain(id.PGID, 2*time.Second)
	if err != nil {
		return err
	}
	if len(live) != 0 {
		return errors.New("process group still active after KILL")
	}
	return nil
}
