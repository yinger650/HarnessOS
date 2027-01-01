// Package logs captures a service's stdout and stderr. One Writer owns a log
// directory. Give that same Writer to both streams so os/exec uses one pipe.
package logs

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	maxLine        = 16 << 10
	linesPerSecond = 1024
	bytesPerSecond = 1 << 20
	queueSize      = 128
)

// Replace the whole line on credential-shaped fields. A value may contain
// spaces, escaped quotes or several tokens, and stderr need not be valid JSON.
var sensitive = regexp.MustCompile(`(?i)(?:password|passwd|secret|token|api[-_]?key|authorization|cookie|credential)["']?\s*[:=]|\b(?:basic|bearer)\s+\S|://[^/\s]+:[^/\s]+@|\b(?:sk-|ghp_)[A-Za-z0-9_-]{12,}`)

func markers(secrets []string) []string {
	var out []string
	for _, secret := range secrets {
		for _, part := range strings.FieldsFunc(secret, func(r rune) bool { return r == '\n' || r == '\r' }) {
			out = append(out, part)
		}
		if secret != "" {
			encoded, _ := json.Marshal(secret)
			if escaped := string(encoded[1 : len(encoded)-1]); escaped != secret {
				out = append(out, escaped)
			}
		}
	}
	return out
}

func redact(line string, secrets []string) string {
	for _, secret := range secrets {
		if strings.Contains(line, secret) {
			return "[REDACTED]"
		}
	}
	if sensitive.MatchString(line) {
		return "[REDACTED]"
	}
	return line
}

// Writer drains accepted lines in order. Write never waits for the filesystem.
// A full queue, overlong line, rate-limit hit or failed sink increments Dropped.
type Writer struct {
	dir   string
	now   func() time.Time
	queue chan string
	done  chan struct{}

	mu                            sync.Mutex
	drained                       *sync.Cond
	submitted, completed, dropped uint64
	err                           error
	closed                        bool
	pending                       []byte
	discard                       bool
	window                        time.Time
	lines, bytes                  int
}

// Open takes literal secrets (not reference names) for values that could be
// printed without a field name. The log directory is created if missing.
func Open(dir string, secrets ...string) (*Writer, error) {
	sink, err := openSink(dir, fileLimit)
	if err != nil {
		return nil, err
	}
	return newWriter(dir, sink, time.Now, secrets), nil
}

func newWriter(dir string, sink io.WriteCloser, now func() time.Time, secrets []string) *Writer {
	w := &Writer{dir: dir, now: now, queue: make(chan string, queueSize), done: make(chan struct{})}
	w.drained = sync.NewCond(&w.mu)
	go w.consume(sink, markers(secrets))
	return w
}

func (w *Writer) consume(sink io.WriteCloser, secrets []string) {
	var failure error
	for line := range w.queue {
		if failure == nil {
			data := []byte(redact(line, secrets) + "\n")
			var written int
			written, failure = sink.Write(data)
			if failure == nil && written != len(data) {
				failure = io.ErrShortWrite
			}
		}
		w.mu.Lock()
		if failure != nil {
			w.dropped++
			w.err = failure
		}
		w.completed++
		w.drained.Broadcast()
		w.mu.Unlock()
	}
	err := sink.Close()
	w.mu.Lock()
	w.err = errors.Join(failure, err)
	close(w.done)
	w.mu.Unlock()
}

func (w *Writer) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	now := w.now()
	n := len(data)
	for len(data) > 0 {
		fragment, rest, end := bytes.Cut(data, []byte{'\n'})
		if !w.discard {
			if len(w.pending)+len(fragment) > maxLine {
				// Dropping just the prefix could expose a split credential.
				w.pending = nil
				w.discard = true
				w.dropped++
			} else {
				w.pending = append(w.pending, fragment...)
			}
		}
		if end {
			if !w.discard {
				w.enqueue(now)
			}
			w.discard = false
		}
		data = rest
	}
	return n, nil
}

func (w *Writer) enqueue(now time.Time) {
	line := bytes.TrimSuffix(w.pending, []byte{'\r'})
	w.pending = w.pending[:0]
	if now.Sub(w.window) >= time.Second || now.Before(w.window) {
		w.window, w.lines, w.bytes = now, 0, 0
	}
	if w.lines >= linesPerSecond || w.bytes+len(line) > bytesPerSecond || w.err != nil {
		w.dropped++
		return
	}
	w.lines++
	w.bytes += len(line)
	select {
	case w.queue <- string(line):
		w.submitted++
	default:
		w.dropped++
	}
}

func (w *Writer) Dropped() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dropped
}

func (w *Writer) flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for target := w.submitted; w.completed < target; {
		w.drained.Wait()
	}
	return w.err
}

// Tail waits for lines already accepted, not for future writes.
func (w *Writer) Tail(n int) ([]string, error) {
	if err := w.flush(); err != nil {
		return nil, err
	}
	return Tail(w.dir, n)
}

// Close drains accepted lines, including a final unterminated line, and reports
// any asynchronous disk error. New writes return os.ErrClosed.
func (w *Writer) Close() error {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		if len(w.pending) > 0 {
			w.enqueue(w.now())
		}
		w.pending = nil
		close(w.queue)
	}
	w.mu.Unlock()
	<-w.done
	return w.err
}
