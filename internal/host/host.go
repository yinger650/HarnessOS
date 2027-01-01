// Package host binds the durable controller to the current user's processes.
// Registered services are trusted local programs, not a security sandbox.
package host

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/control"
	"github.com/yinger650/HarnessOS/internal/logpipe"
	"github.com/yinger650/HarnessOS/internal/logs"
	"github.com/yinger650/HarnessOS/internal/manageddir"
	"github.com/yinger650/HarnessOS/internal/metrics"
	"github.com/yinger650/HarnessOS/internal/onepage"
	"github.com/yinger650/HarnessOS/internal/runtime"
	"github.com/yinger650/HarnessOS/internal/store"
)

type Host struct {
	DB        *store.Store
	Manager   *control.Manager
	processes sync.Map // run id -> *process. Only removed by that run's Wait.
	lastPrune time.Time
}

func New(db *store.Store) (*Host, error) {
	h := &Host{DB: db}
	h.Manager = control.New(db, h)
	err := db.Update(func(tx *store.Tx) error {
		_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS pages(service_id TEXT PRIMARY KEY REFERENCES services(id) ON DELETE CASCADE, run_id TEXT NOT NULL, revision INTEGER NOT NULL, projection BLOB NOT NULL)`)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err = h.Manager.Recover(); err != nil {
		return nil, err
	}
	return h, nil
}

var sensitive = regexp.MustCompile(`(?i)(^|[-_ ])(password|passwd|api[-_]?key|secret|token|authorization|access[-_]?key)([=: ]|$)|://[^/ ]+:[^/ ]+@`)

func Validate(d control.Spec) string {
	if d.Kind == "managed" {
		switch d.AdapterRef {
		case "redis-readonly", "docker-readonly":
			return ""
		}
		return "UNKNOWN_ADAPTER"
	}
	if len(d.SecretRefs) > 0 {
		return "SECRET_PROVIDER_UNAVAILABLE"
	}
	if len(d.Argv) == 0 || len(d.Argv) > 64 {
		return "INVALID_EXECUTABLE"
	}
	for i, path := range []string{d.Argv[0], d.CWD} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return "INVALID_PATH"
		}
		f, err := os.Lstat(path)
		if err != nil || f.Mode()&os.ModeSymlink != 0 {
			return "PATH_UNAVAILABLE"
		}
		if i == 0 && (!f.Mode().IsRegular() || f.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 || f.Mode().Perm()&0111 == 0) {
			return "INVALID_EXECUTABLE"
		}
		if i == 1 && !f.IsDir() {
			return "INVALID_CWD"
		}
	}
	switch filepath.Base(d.Argv[0]) {
	case "sh", "bash", "zsh", "dash", "ksh", "fish", "csh", "tcsh":
		for _, option := range d.Argv[1:] {
			if !strings.HasPrefix(option, "-") || option == "--" {
				break
			}
			if option == "--command" || (!strings.HasPrefix(option, "--") && strings.Contains(option, "c")) {
				return "INLINE_SHELL"
			}
		}
	}
	for _, arg := range d.Argv[1:] {
		if sensitive.MatchString(arg) {
			return "SECRET_IN_ARGUMENT"
		}
		if strings.IndexByte(arg, 0) >= 0 || arg == "" {
			return "INVALID_ARGUMENT"
		}
	}
	return ""
}

type process struct {
	*runtime.Process
	h            *Host
	service, run string
	job          bool
	output       *logpipe.Sink
	sampler      *metrics.Sampler
	reader       *onepage.Reader
	mu           sync.Mutex
	closed       bool
	dirtyPage    bool
	latest       *contracts.Sample
	data         *int64
	dataPartial  bool
	nextScan     time.Time
	exceeded     string
}

func (h *Host) root(id string) string { return filepath.Join(h.DB.Home, "services", id) }
func (h *Host) pageFile(id, run string) string {
	return filepath.Join(h.root(id), "runs", run, "onepage.json")
}
func (h *Host) Start(d control.Spec, run, key string, commit func([]byte) error) (control.Process, error) {
	if code := Validate(d); code != "" || d.Kind == "managed" {
		return nil, errors.New("preflight rejected")
	}
	base := h.root(d.ID)
	path := h.pageFile(d.ID, run)
	for _, dir := range []string{base, filepath.Join(base, "data"), filepath.Join(base, "cache"), filepath.Join(base, "tmp"), filepath.Join(base, "logs"), filepath.Dir(path)} {
		root, err := manageddir.Open(dir, true)
		if err != nil {
			return nil, err
		}
		root.Close()
	}
	w, err := logpipe.Open(filepath.Join(base, "logs"))
	if err != nil {
		return nil, err
	}
	env := []string{"HOS_SERVICE_ID=" + d.ID, "HOS_RUN_ID=" + run, "HOS_LOGICAL_KEY=" + key, "HOS_DATA_DIR=" + filepath.Join(base, "data"), "HOS_CACHE_DIR=" + filepath.Join(base, "cache"), "HOS_TEMP_DIR=" + filepath.Join(base, "tmp"), "HOS_LOG_DIR=" + filepath.Join(base, "logs")}
	if d.Profile == "ai" {
		env = append(env, "HOS_ONEPAGE_FILE="+path)
	}
	proc, err := runtime.Start(runtime.Spec{Argv: d.Argv, Dir: d.CWD, Env: env, Stdout: w.File(), Stderr: w.File()}, func(identity runtime.Identity) error {
		raw, err := json.Marshal(identity)
		if err != nil {
			return err
		}
		return commit(raw)
	})
	w.Release()
	if err != nil {
		_ = w.Wait(3 * time.Second)
		return nil, err
	}
	return h.attach(proc, d, run, w), nil
}
func (h *Host) Adopt(r store.Run) (control.Process, error) {
	var id runtime.Identity
	if json.Unmarshal(r.Identity, &id) != nil {
		return nil, runtime.ErrIdentity
	}
	row, err := h.DB.Get(r.Service)
	if err != nil {
		return nil, err
	}
	state := control.StateOf(row)
	d := activeSpec(row)
	if len(state.ActiveManifest) == 0 || d.ID != r.Service || state.RunID != r.ID || state.ActiveRevision != r.Revision {
		return nil, runtime.ErrIdentity
	}
	p, err := runtime.Adopt(id)
	if err != nil {
		return nil, err
	}
	return h.attach(p, d, r.ID, nil), nil
}
func (h *Host) attach(proc *runtime.Process, d control.Spec, run string, w *logpipe.Sink) *process {
	p := &process{Process: proc, h: h, service: d.ID, job: d.Kind == "job", run: run, output: w, sampler: metrics.NewSampler()}
	if d.Profile == "ai" {
		page, previous := h.page(d.ID)
		if previous == run {
			p.reader = onepage.Resume(d.ID, run, h.pageFile(d.ID, run), page)
		} else {
			p.reader = onepage.New(d.ID, run, h.pageFile(d.ID, run), page.Revision)
		}
		p.refresh(time.Now(), false, false)
	}
	h.processes.Store(run, p)
	return p
}
func (p *process) Wait() (int, error) {
	err := p.Process.Wait()
	if errors.Is(err, runtime.ErrExitUnknown) {
		err = control.ErrExitUnknown
	}
	var exit *exec.ExitError
	code := 0
	if errors.As(err, &exit) {
		code = exit.ExitCode()
		err = nil
	} else if err != nil {
		code = -1
	}
	p.mu.Lock()
	p.closed = true
	if p.job {
		p.refresh(time.Now(), true, code == 0)
		// There will be no next sampling tick for a completed job.
		for i := 0; p.dirtyPage && i < 2; i++ {
			p.refresh(time.Now(), true, code == 0)
		}
	}
	p.mu.Unlock()
	p.h.processes.Delete(p.run)
	if p.output != nil {
		if p.output.Wait(3*time.Second) != nil {
			p.h.DB.Update(func(tx *store.Tx) error { return tx.Emit(p.service, p.run, "logs.dropped", "partial") })
		}
	}
	return code, err
}

func (h *Host) Logs(row store.Service, n int) ([]string, error) {
	lines, err := logs.Tail(filepath.Join(h.root(row.ID), "logs"), n)
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	return lines, err
}
