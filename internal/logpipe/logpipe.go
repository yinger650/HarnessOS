// Package logpipe keeps the service's stdout and stderr connected while hosd
// is down. A same-user reader outlives its launcher, redacts before writing,
// and exits on EOF from the last service descriptor.
package logpipe

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/yinger650/HarnessOS/internal/logs"
)

const (
	readerName = "hosd:log-sink"
	maxHeader  = 4096
)

// No CLI mode, inherited environment or raw spool. The first message is a
// NUL-terminated directory name, sent before the service receives the pipe.
func init() {
	if len(os.Args) == 1 && os.Args[0] == readerName {
		os.Exit(readLogs())
	}
}

func readLogs() int {
	for _, p := range []*os.File{os.Stdin, os.Stdout} {
		if st, err := p.Stat(); err != nil || st.Mode()&os.ModeNamedPipe == 0 {
			return 125
		}
	}
	in := bufio.NewReaderSize(os.Stdin, maxHeader)
	header, err := in.ReadSlice(0)
	if err != nil {
		return 125
	}
	w, err := logs.Open(string(header[:len(header)-1]))
	if err != nil {
		return 125
	}
	_, err = os.Stdout.Write([]byte{1})
	os.Stdout.Close()
	if err != nil {
		_ = w.Close()
		return 125
	}
	_, err = io.Copy(w, in)
	if closeErr := w.Close(); err != nil || closeErr != nil || w.Dropped() != 0 {
		return 1
	}
	return 0
}

type Sink struct {
	file    *os.File
	release sync.Once
	cmd     *exec.Cmd
	done    chan struct{}
	err     error
}

// Open waits for logs.Open to verify the private destination before allowing
// a service to start. Give File() to both streams, never a wrapper io.Writer.
func Open(dir string) (*Sink, error) {
	if !filepath.IsAbs(dir) || strings.IndexByte(dir, 0) >= 0 || len(dir) >= maxHeader {
		return nil, os.ErrInvalid
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := &exec.Cmd{
		Path: self, Args: []string{readerName}, Env: []string{}, Dir: "/",
		SysProcAttr: &syscall.SysProcAttr{Setsid: true},
	}
	return start(dir, cmd, 3*time.Second)
}

func start(dir string, cmd *exec.Cmd, timeout time.Duration) (*Sink, error) {
	in, out, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	ready, ack, err := os.Pipe()
	if err != nil {
		out.Close()
		return nil, err
	}
	defer ack.Close()
	defer ready.Close()
	cmd.Stdin, cmd.Stdout = in, ack
	if err = cmd.Start(); err != nil {
		out.Close()
		return nil, err
	}
	in.Close()
	ack.Close()
	s := &Sink{file: out, cmd: cmd, done: make(chan struct{})}
	go func() {
		s.err = s.cmd.Wait()
		close(s.done)
	}()
	if err = s.handshake(dir, ready, time.Now().Add(timeout)); err != nil {
		s.Release()
		// No service has received this descriptor yet. Only the private
		// child started above may be terminated on startup failure.
		_ = cmd.Process.Kill()
		_ = s.Wait(time.Second)
		return nil, err
	}
	return s, nil
}

func (s *Sink) handshake(dir string, ready *os.File, deadline time.Time) error {
	if err := s.file.SetWriteDeadline(deadline); err != nil {
		return err
	}
	if _, err := io.WriteString(s.file, dir+"\x00"); err != nil {
		return err
	}
	if err := s.file.SetWriteDeadline(time.Time{}); err != nil {
		return err
	}
	if err := ready.SetReadDeadline(deadline); err != nil {
		return err
	}
	var b [1]byte
	if _, err := io.ReadFull(ready, b[:]); err != nil {
		return err
	}
	if b[0] != 1 {
		return errors.New("log reader did not become ready")
	}
	return nil
}

func (s *Sink) File() *os.File { return s.file }

// Release closes hosd's copy after the launch attempt, successful or not.
func (s *Sink) Release() { s.release.Do(func() { _ = s.file.Close() }) }

// Wait reports dropped lines or sink failures. A timeout never takes away
// the reader from a surviving service. The child is always reaped on exit.
func (s *Sink) Wait(timeout time.Duration) error {
	select {
	case <-s.done:
		return s.err
	default:
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-s.done:
		return s.err
	case <-timer.C:
		return os.ErrDeadlineExceeded
	}
}
