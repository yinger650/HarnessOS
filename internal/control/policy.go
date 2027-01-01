// Package control records desired state before any process side effect.
package control

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/store"
)

// Spec projects the fields consumed by the control loop from a validated manifest.
type Spec struct {
	ID, Kind, Restart, CWD, DailyUTC, Profile, AdapterRef, Version string
	Argv, DependsOn, SecretRefs                                    []string
	HealthPort, StopGraceSeconds                                   int
	Alerts                                                         struct{ RssMiB, CpuPct, DataMiB int64 }
}

func SpecOf(r store.Service) Spec { var d Spec; _ = json.Unmarshal(r.Manifest, &d); return d }

type State struct {
	Observed, Health, LastError, RunID string
	LastRunID                          string
	Pending, Action, LogicalKey        string
	RetryAt, Cursor                    time.Time
	Failures                           []time.Time
	Misses                             int
	ActiveRevision                     int64
	ActiveManifest                     []byte
}

// A reserved scheduler launch has no HTTP operation ID. Until the launcher
// commits or recovery marks it for reconciliation, it still owns the service.
func (s State) busy() bool { return s.Pending != "" || s.Action == "run" }

func (s State) awaitingDependency() bool {
	return s.Observed == "backoff" && s.LastError == "DEPENDENCY_NOT_READY" && s.RunID == ""
}

func (s State) activeSpec(row store.Service) Spec {
	if len(s.ActiveManifest) > 0 {
		return SpecOf(store.Service{Manifest: s.ActiveManifest})
	}
	return SpecOf(row)
}

func StateOf(row store.Service) State {
	var s State
	if json.Unmarshal(row.State, &s) != nil {
		return State{Observed: "unknown", Health: "unknown", LastError: "INVALID_STATE"}
	}
	return s
}
func (s State) Save(tx *store.Tx, row store.Service) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	row.State = raw
	return tx.Save(row)
}
func (s *State) Failed(now time.Time) {
	kept := s.Failures[:0]
	for _, at := range s.Failures {
		if now.Sub(at) < 10*time.Minute {
			kept = append(kept, at)
		}
	}
	s.Failures = kept
	if len(kept) >= 5 {
		s.RetryAt = time.Time{}
		s.Observed = "failed"
		return
	}
	s.Observed = "backoff"
	s.RetryAt = now.Add(time.Second<<len(kept) + time.Duration(rand.IntN(250))*time.Millisecond)
	s.Failures = append(s.Failures, now)
}
func (s *State) HealthResult(ok bool) {
	if ok {
		s.Misses = 0
		s.Health = "healthy"
		return
	}
	s.Misses++
	if s.Misses >= 3 {
		s.Health = "degraded"
	}
}
func (s *State) Due(d Spec, now time.Time) (string, bool) {
	now = now.UTC().Truncate(time.Minute)
	if !now.After(s.Cursor) {
		return "", false
	}
	prev := s.Cursor.UTC()
	s.Cursor = now
	if prev.IsZero() {
		return "", false
	}
	tod, err := time.Parse("15:04", d.DailyUTC)
	if err != nil {
		return "", false
	}
	due := time.Date(now.Year(), now.Month(), now.Day(), tod.Hour(), tod.Minute(), 0, 0, time.UTC)
	if due.After(now) {
		due = due.Add(-24 * time.Hour)
	}
	if !due.After(prev) {
		return "", false
	}
	if !now.Equal(due) {
		return "", true
	}
	return d.ID + "/" + due.Format("2006-01-02") + "/" + d.Version, due.Sub(prev) > 24*time.Hour
}

var probe = &http.Client{
	Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func readHealth(url string) bool {
	response, err := probe.Get(url)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	var v struct{ Status string }
	b, err := io.ReadAll(io.LimitReader(response.Body, 4097))
	return response.StatusCode == 200 && err == nil && len(b) <= 4096 && json.Unmarshal(b, &v) == nil && v.Status == "ok"
}

type Fault struct {
	Status int
	Code   string
	IDs    []string
}

func (f *Fault) Error() string                             { return f.Code }
func problem(status int, code string, ids ...string) error { return &Fault{status, code, ids} }
func reply(status int, data any) (store.Reply, error) {
	b, err := json.Marshal(data)
	return store.Reply{Code: status, Body: b}, err
}
func command(actor, key, id, action string, rev int64, data any) store.Command {
	b, _ := json.Marshal([]any{rev, data})
	return store.Command{Actor: actor, Key: key, Service: id, Action: action, Payload: b}
}
func dependencies(rows []store.Service, proposed Spec) error {
	all := map[string]Spec{}
	for _, row := range rows {
		if row.ID == proposed.ID {
			continue
		}
		d := SpecOf(row)
		all[row.ID] = d
		// A staged revision must not free the active listener.
		if proposed.HealthPort != 0 && (d.HealthPort == proposed.HealthPort ||
			StateOf(row).activeSpec(row).HealthPort == proposed.HealthPort) {
			return problem(409, "PORT_CONFLICT", d.ID)
		}
	}
	all[proposed.ID] = proposed
	visited := map[string]int{}
	var visit func(string) error
	visit = func(id string) error {
		if visited[id] == 1 {
			return problem(422, "DEPENDENCY_CYCLE", id)
		}
		if visited[id] == 2 {
			return nil
		}
		d, ok := all[id]
		if !ok {
			return problem(422, "DEPENDENCY_MISSING", id)
		}
		visited[id] = 1
		for _, child := range d.DependsOn {
			if err := visit(child); err != nil {
				return err
			}
		}
		visited[id] = 2
		return nil
	}
	return visit(proposed.ID)
}
func ready(tx *store.Tx, d Spec) error {
	for _, id := range d.DependsOn {
		r, err := tx.Get(id)
		if err != nil {
			return err
		}
		s := StateOf(r)
		if (s.Observed != "running" && s.Observed != "available") ||
			r.Desired == "stopped" || s.Action == "stop" || s.Action == "restart" ||
			s.Health == "degraded" || (s.activeSpec(r).HealthPort != 0 && s.Health != "healthy") {
			return problem(409, "DEPENDENCY_NOT_READY", id)
		}
	}
	return nil
}
func unreferenced(tx *store.Tx, id string, remove bool) error {
	rows, err := tx.List()
	if err != nil {
		return err
	}
	var blocked []string
	for _, r := range rows {
		st := StateOf(r)
		if !remove && r.Desired != "running" && r.Desired != "enabled" && st.RunID == "" && !st.busy() {
			continue
		}
		deps := SpecOf(r).DependsOn
		if len(st.ActiveManifest) > 0 {
			deps = append(deps, SpecOf(store.Service{Manifest: st.ActiveManifest}).DependsOn...)
		}
		for _, dep := range deps {
			if dep == id {
				blocked = append(blocked, r.ID)
				break
			}
		}
	}
	if len(blocked) > 0 {
		return problem(409, "DEPENDENTS_ACTIVE", blocked...)
	}
	return nil
}

// Apply only stores prevalidated data. An active run retains its original revision.
func (m *Manager) Apply(actor, key string, d Spec, raw []byte, rev int64) (store.Reply, error) {
	unlock := m.lock(d.ID)
	defer unlock()
	return m.DB.Do(command(actor, key, d.ID, "apply", rev, raw), func(tx *store.Tx) (store.Reply, error) {
		row, err := tx.Get(d.ID)
		status := 200
		var st State
		if errors.Is(err, store.ErrMissing) {
			if rev != 0 {
				return store.Reply{}, problem(412, "REVISION_MISMATCH")
			}
			status = 201
			row.ID = d.ID
			st.Health = "unknown"
			switch d.Kind {
			case "worker":
				row.Desired = "stopped"
				st.Observed = "stopped"
			case "job":
				row.Desired = "disabled"
				st.Observed = "idle"
			case "managed":
				row.Desired = "observed"
				st.Observed = "unknown"
			default:
				return store.Reply{}, problem(422, "UNSUPPORTED_KIND")
			}
		} else if err != nil {
			return store.Reply{}, err
		} else {
			if row.Revision != rev {
				return store.Reply{}, problem(412, "REVISION_MISMATCH")
			}
			st = StateOf(row)
			if SpecOf(row).Kind != d.Kind || st.busy() {
				return store.Reply{}, problem(409, "INCOMPATIBLE_UPDATE")
			}
		}
		rows, err := tx.List()
		if err != nil {
			return store.Reply{}, err
		}
		if err = dependencies(rows, d); err != nil {
			return store.Reply{}, err
		}
		row.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
		row.Revision++
		row.Manifest = raw
		if err = st.Save(tx, row); err != nil {
			return store.Reply{}, err
		}
		return reply(status, contracts.Applied{ID: row.ID, Revision: row.Revision, Digest: row.Digest})
	})
}
func (m *Manager) Remove(actor, key, id string, rev int64) (store.Reply, error) {
	unlock := m.lock(id)
	defer unlock()
	return m.DB.Do(command(actor, key, id, "remove", rev, nil), func(tx *store.Tx) (store.Reply, error) {
		row, err := tx.Get(id)
		if err != nil {
			return store.Reply{}, err
		}
		if row.Revision != rev {
			return store.Reply{}, problem(412, "REVISION_MISMATCH")
		}
		st := StateOf(row)
		if st.busy() || st.RunID != "" || row.Desired == "running" || row.Desired == "enabled" {
			return store.Reply{}, problem(409, "ACTIVE")
		}
		if err = unreferenced(tx, id, true); err != nil {
			return store.Reply{}, err
		}
		return store.Reply{Code: 204}, tx.Remove(id)
	})
}

func healthURL(port int) string { return "http://127.0.0.1:" + strconv.Itoa(port) + "/healthz" }
