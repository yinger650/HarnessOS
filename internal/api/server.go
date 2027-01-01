// Package api exposes a common authenticated API to local CLI and browser sessions.
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/control"
	"github.com/yinger650/HarnessOS/internal/host"
	"github.com/yinger650/HarnessOS/internal/metrics"
	"github.com/yinger650/HarnessOS/internal/session"
	"github.com/yinger650/HarnessOS/internal/store"
)

type server struct{ *host.Host }

func Handler(h *host.Host) http.Handler {
	s := server{h}
	m := http.NewServeMux()
	m.HandleFunc("GET /api/v1/system", s.system)
	m.HandleFunc("GET /api/v1/events", s.events)
	m.HandleFunc("GET /api/v1/services", s.list)
	m.HandleFunc("GET /api/v1/operations/{op}", s.operation)
	for _, suffix := range []string{"", "/logs", "/one-page", "/metrics"} {
		m.HandleFunc("GET /api/v1/services/{id}"+suffix, s.read)
	}
	m.HandleFunc("POST /api/v1/validate", s.validate)
	for _, route := range []string{"PUT /api/v1/services/{id}", "DELETE /api/v1/services/{id}", "POST /api/v1/services/{id}/actions", "PUT /api/v1/services/{id}/override"} {
		m.HandleFunc(route, s.write)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if session.Actor(r) == "" {
			reject(w, 401, "SESSION_REQUIRED")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		m.ServeHTTP(w, r)
	})
}
func send(w http.ResponseWriter, status int, value any) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
func reject(w http.ResponseWriter, status int, code string, ids ...string) {
	p := contracts.Problem{Code: code, Message: code, Retryable: status >= 500, RequestID: store.ID()}
	if len(ids) > 0 {
		details := map[string]any{"ids": ids}
		p.Details = &details
	}
	send(w, status, contracts.Failure{Error: p})
}
func failure(w http.ResponseWriter, err error) {
	var fault *control.Fault
	switch {
	case errors.As(err, &fault):
		reject(w, fault.Status, fault.Code, fault.IDs...)
	case errors.Is(err, store.ErrMissing):
		reject(w, 404, "NOT_FOUND")
	case errors.Is(err, store.ErrConflict):
		reject(w, 409, "IDEMPOTENCY_CONFLICT")
	case errors.Is(err, store.ErrDuplicate):
		reject(w, 409, "LOGICAL_KEY_RESERVED")
	default:
		reject(w, 500, "HOST_ERROR")
	}
}
func (s server) system(w http.ResponseWriter, r *http.Request) {
	send(w, 200, contracts.System{Version: "0.1.0-dev", Clock: time.Now().UTC().Format(time.RFC3339Nano),
		Capabilities: []string{"local", "worker", "job", "one-page", "alerts", "sse"},
		Host:         map[string]any{"os": runtime.GOOS, "arch": runtime.GOARCH, "logicalCPUs": runtime.NumCPU(), "uid": os.Getuid()},
		Storage:      map[string]any{"engine": "sqlite", "sampleHours": 24}, RecentErrors: []contracts.Problem{}})
}
func (s server) operation(w http.ResponseWriter, r *http.Request) {
	op, err := s.DB.Operation(session.Actor(r), r.PathValue("op"))
	if err != nil {
		failure(w, err)
		return
	}
	send(w, 200, op)
}

var serviceID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

func (s server) list(w http.ResponseWriter, r *http.Request) {
	cursor := r.URL.Query().Get("cursor")
	if cursor != "" && !serviceID.MatchString(cursor) {
		reject(w, 400, "INVALID_CURSOR")
		return
	}
	rows, err := s.DB.List()
	if err != nil {
		failure(w, err)
		return
	}
	items := []host.View{}
	result := map[string]any{}
	for _, row := range rows {
		if row.ID <= cursor {
			continue
		}
		if len(items) == 100 {
			result["nextCursor"] = items[len(items)-1].ID
			break
		}
		items = append(items, s.View(row))
	}
	result["items"] = items
	send(w, 200, result)
}
func (s server) read(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !serviceID.MatchString(id) {
		reject(w, 400, "INVALID_ID")
		return
	}
	row, err := s.DB.Get(id)
	if err != nil {
		failure(w, err)
		return
	}
	switch r.Pattern {
	case "GET /api/v1/services/{id}":
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, row.Revision))
		send(w, 200, s.View(row))
	case "GET /api/v1/services/{id}/one-page":
		page := s.Page(row)
		etag := fmt.Sprintf(`"%s-%d-%s-%s"`, page.Source, page.Revision, page.Freshness, control.StateOf(row).RunID)
		w.Header().Set("ETag", etag)
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(304)
			return
		}
		send(w, 200, page)
	case "GET /api/v1/services/{id}/logs":
		n := 50
		if v := r.URL.Query().Get("tail"); v != "" {
			n, err = strconv.Atoi(v)
		}
		if err != nil || n < 1 || n > 500 {
			reject(w, 400, "INVALID_TAIL")
			return
		}
		lines, err := s.Logs(row, n)
		if err != nil {
			failure(w, err)
			return
		}
		if lines == nil {
			lines = []string{}
		}
		send(w, 200, contracts.Logs{Lines: lines})
	case "GET /api/v1/services/{id}/metrics":
		window := time.Hour
		if v := r.URL.Query().Get("window"); v != "" {
			window, err = time.ParseDuration(v)
		}
		if err != nil || window <= 0 || window > 24*time.Hour {
			reject(w, 400, "INVALID_WINDOW")
			return
		}
		now := time.Now()
		samples, err := s.DB.Samples(id, now.Add(-window))
		if err != nil {
			failure(w, err)
			return
		}
		if samples == nil {
			samples = []contracts.Sample{}
		}
		result := contracts.Metrics{Samples: samples, Scope: "group", Stale: true}
		if len(samples) > 0 {
			last := samples[len(samples)-1]
			at, _ := time.Parse(time.RFC3339Nano, last.At)
			result.Scope = last.Scope
			result.Stale = last.Stale || metrics.Stale(at, now) || control.StateOf(row).RunID == ""
		}
		send(w, 200, result)
	}
}
func parse(r *http.Request) (control.Spec, []byte, string) {
	var d control.Spec
	format, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if format != "application/json" && format != "application/yaml" {
		return d, nil, "INVALID_CONTENT_TYPE"
	}
	m, err := contracts.ParseManifest(r.Body)
	if err != nil {
		return d, nil, "INVALID_MANIFEST"
	}
	raw, err := json.Marshal(m)
	if err != nil || json.Unmarshal(raw, &d) != nil {
		return d, nil, "INVALID_MANIFEST"
	}
	return d, raw, host.Validate(d)
}
func (s server) validate(w http.ResponseWriter, r *http.Request) {
	d, raw, code := parse(r)
	response := struct {
		contracts.Validation
		Manifest json.RawMessage `json:"manifest,omitempty"`
	}{Validation: contracts.Validation{Valid: code == "", FieldErrors: []string{}, Warnings: []string{}}}
	if code == "" {
		response.Manifest = raw
		if d.Kind == "managed" {
			response.Warnings = append(response.Warnings, "只读登记，当前版本不连接实际后端")
		}
	} else {
		response.FieldErrors = append(response.FieldErrors, code)
	}
	send(w, 200, response)
}

var quoted = regexp.MustCompile(`^"[1-9][0-9]{0,17}"$`)

func precondition(r *http.Request) (int64, bool) {
	match, newOnly := r.Header.Values("If-Match"), r.Header.Values("If-None-Match")
	if len(match) == 0 && len(newOnly) == 1 && newOnly[0] == "*" && r.Pattern == "PUT /api/v1/services/{id}" {
		return 0, true
	}
	if len(match) != 1 || len(newOnly) > 0 || !quoted.MatchString(match[0]) {
		return 0, false
	}
	rev, err := strconv.ParseInt(strings.Trim(match[0], `"`), 10, 64)
	return rev, err == nil
}

// Actions are flat objects. Reject duplicate, case-aliased or unknown fields.
func strict(r *http.Request, out any, fields ...string) bool {
	format, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if format != "application/json" {
		return false
	}
	b, err := io.ReadAll(r.Body)
	if err != nil {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return false
	}
	allowed := map[any]bool{}
	for _, field := range fields {
		allowed[field] = true
	}
	for d.More() {
		k, err := d.Token()
		if err != nil || !allowed[k] {
			return false
		}
		delete(allowed, k)
		v, err := d.Token()
		if err != nil || v == nil {
			return false
		}
		if _, nested := v.(json.Delim); nested {
			return false
		}
	}
	return json.Unmarshal(b, out) == nil
}
func (s server) write(w http.ResponseWriter, r *http.Request) {
	actor, key, id := session.Actor(r), r.Header.Get("Idempotency-Key"), r.PathValue("id")
	if !serviceID.MatchString(id) {
		reject(w, 400, "INVALID_ID")
		return
	}
	if len(r.Header.Values("Idempotency-Key")) != 1 || len(key) == 0 || len(key) > 200 {
		reject(w, 400, "INVALID_REQUEST_KEY")
		return
	}
	rev, ok := precondition(r)
	if !ok {
		reject(w, 412, "REVISION_REQUIRED")
		return
	}
	var answer store.Reply
	var err error
	switch r.Pattern {
	case "PUT /api/v1/services/{id}":
		d, raw, code := parse(r)
		if code != "" {
			reject(w, 422, code)
			return
		}
		if d.ID != id {
			reject(w, 422, "ID_MISMATCH")
			return
		}
		answer, err = s.Manager.Apply(actor, key, d, raw, rev)
	case "DELETE /api/v1/services/{id}":
		if r.ContentLength != 0 {
			reject(w, 400, "BODY_NOT_ALLOWED")
			return
		}
		answer, err = s.Manager.Remove(actor, key, id, rev)
	case "POST /api/v1/services/{id}/actions":
		var a contracts.Action
		if !strict(r, &a, "action", "logicalKey", "expectedRunId") {
			reject(w, 422, "INVALID_ACTION")
			return
		}
		answer, err = s.Manager.Action(actor, key, id, a, rev)
	case "PUT /api/v1/services/{id}/override":
		var o contracts.Override
		if !strict(r, &o, "rssMiB", "ttlSeconds") {
			reject(w, 422, "INVALID_OVERRIDE")
			return
		}
		answer, err = s.Boost(actor, key, id, rev, o)
	}
	if err != nil {
		failure(w, err)
		return
	}
	if answer.Replay {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	w.WriteHeader(answer.Code)
	if answer.Code != 204 {
		w.Write(answer.Body)
	}
}
