package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/yinger650/HarnessOS/contracts"
	"time"
)

type Service struct {
	ID, Digest, Desired string
	Revision            int64
	Manifest            []byte
	State               []byte
}
type Run struct {
	ID, Service, LogicalKey string
	Revision                int64
	Identity                []byte
	Started                 time.Time
}
type Event struct {
	Seq     int64     `json:"seq"`
	At      time.Time `json:"at"`
	Service string    `json:"serviceId"`
	Run     string    `json:"runId,omitempty"`
	Actor   string    `json:"actor"`
	Action  string    `json:"action"`
	Result  string    `json:"result"`
}
type Query interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}
type scanner interface{ Scan(...any) error }

func readService(row scanner) (Service, error) {
	var s Service
	err := row.Scan(&s.ID, &s.Revision, &s.Digest, &s.Manifest, &s.Desired, &s.State)
	return s, err
}

const serviceFields = "SELECT id,revision,digest,manifest_json,desired,state FROM services"

func (s *Store) Get(id string) (Service, error) {
	return readService(s.db.QueryRow(serviceFields+" WHERE id=?", id))
}
func (tx *Tx) Get(id string) (Service, error) {
	return readService(tx.QueryRow(serviceFields+" WHERE id=?", id))
}
func (s *Store) List() ([]Service, error) { return list(s.db) }
func (tx *Tx) List() ([]Service, error)   { return list(tx) }
func list(q Query) ([]Service, error) {
	rows, err := q.Query(serviceFields + " ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Service
	for rows.Next() {
		v, err := readService(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
func (tx *Tx) Save(s Service) error {
	if len(s.State) == 0 {
		s.State = []byte("{}")
	}
	_, err := tx.Exec(`INSERT INTO services(id,revision,digest,manifest_json,desired,state) VALUES(?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,digest=excluded.digest,manifest_json=excluded.manifest_json,desired=excluded.desired,state=excluded.state`, s.ID, s.Revision, s.Digest, s.Manifest, s.Desired, s.State)
	return err
}
func (tx *Tx) Remove(id string) error {
	if _, err := tx.Exec("DELETE FROM overrides WHERE service_id=?", id); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM samples WHERE service_id=?", id); err != nil {
		return err
	}
	row, err := tx.Exec("DELETE FROM services WHERE id=? AND NOT EXISTS(SELECT 1 FROM runs WHERE service_id=? AND ended IS NULL)", id, id)
	return changed(row, err)
}
func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrMissing
	}
	return err
}
func (tx *Tx) BeginRun(r Run) error {
	_, err := tx.Exec("INSERT INTO runs(run_id,service_id,revision,identity,started,state,logical_key) VALUES(?,?,?,?,?,'running',?)", r.ID, r.Service, r.Revision, r.Identity, r.Started.UTC().Format(time.RFC3339Nano), r.LogicalKey)
	return err
}
func (tx *Tx) EndRun(id, state string, code int) error {
	return changed(tx.Exec("UPDATE runs SET state=?,exit_code=?,ended=? WHERE run_id=? AND ended IS NULL", state, code, time.Now().UTC().Format(time.RFC3339Nano), id))
}
func (s *Store) Current(service string) (Run, error) { return current(s.db, service) }
func (tx *Tx) Current(service string) (Run, error)   { return current(tx, service) }
func current(q Query, service string) (Run, error) {
	var r Run
	var at string
	err := q.QueryRow("SELECT run_id,service_id,revision,identity,started,logical_key FROM runs WHERE service_id=? AND ended IS NULL", service).Scan(&r.ID, &r.Service, &r.Revision, &r.Identity, &at, &r.LogicalKey)
	if err == nil {
		r.Started, err = time.Parse(time.RFC3339Nano, at)
	}
	return r, err
}
func (tx *Tx) Reserve(id, key, digest, owner string) error {
	r, err := tx.Exec("INSERT INTO triggers(service_id,logical_key,digest,owner) VALUES(?,?,?,?) ON CONFLICT DO NOTHING", id, key, digest, owner)
	if errors.Is(changed(r, err), ErrMissing) {
		return ErrDuplicate
	}
	return err
}
func (tx *Tx) Emit(id, run, action, result string) error {
	_, err := tx.Exec("INSERT INTO events(at,service_id,run_id,actor,action,result) VALUES(?,?,?,?,?,?)", time.Now().UnixMilli(), id, run, tx.Actor, action, result)
	return err
}
func (s *Store) Events(after int64, limit int) ([]Event, bool, error) {
	var first, last int64
	if err := s.db.QueryRow("SELECT coalesce(min(seq),0),coalesce(max(seq),0) FROM events").Scan(&first, &last); err != nil {
		return nil, false, err
	}
	reset := after < first-1 || after > last
	if reset {
		after = 0
	}
	rows, err := s.db.Query("SELECT seq,at,service_id,run_id,actor,action,result FROM events WHERE seq>? ORDER BY seq LIMIT ?", after, limit)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var ms int64
		if err = rows.Scan(&e.Seq, &ms, &e.Service, &e.Run, &e.Actor, &e.Action, &e.Result); err != nil {
			return nil, false, err
		}
		e.At = time.UnixMilli(ms).UTC()
		out = append(out, e)
	}
	return out, reset, rows.Err()
}

func (tx *Tx) Complete(id, run, code string) error {
	state := "succeeded"
	if code != "" {
		state = "failed"
	}
	return changed(tx.Exec("UPDATE operations SET state=?,run_id=?,error=? WHERE id=? AND state='pending'", state, run, code, id))
}
func (s *Store) Operation(actor, id string) (contracts.Operation, error) {
	var op contracts.Operation
	var run, code sql.NullString
	err := s.db.QueryRow("SELECT id,state,run_id,error FROM operations WHERE actor=? AND id=?", actor, id).Scan(&op.OperationID, &op.State, &run, &code)
	if run.String != "" {
		op.RunID = &run.String
	}
	if code.String != "" {
		op.Error = &contracts.Problem{Code: code.String, Message: "操作未完成，请核对服务状态", RequestID: id}
	}
	return op, err
}
func (tx *Tx) SaveOverride(id string, data []byte) error {
	if data == nil {
		_, err := tx.Exec("DELETE FROM overrides WHERE service_id=?", id)
		return err
	}
	_, err := tx.Exec("INSERT INTO overrides(service_id,data) VALUES(?,?) ON CONFLICT(service_id) DO UPDATE SET data=excluded.data", id, data)
	return err
}
func (tx *Tx) Override(id string) ([]byte, error) {
	var buf []byte
	err := tx.QueryRow("SELECT data FROM overrides WHERE service_id=?", id).Scan(&buf)
	return buf, err
}
func (tx *Tx) Sample(id string, at time.Time, sample contracts.Sample) error {
	b, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO samples(service_id,at,data) VALUES(?,?,?)", id, at.UnixMilli(), b)
	return err
}
func (s *Store) Samples(id string, since time.Time) ([]contracts.Sample, error) {
	rows, err := s.db.Query("SELECT data FROM samples WHERE service_id=? AND at>=? ORDER BY at DESC LIMIT 43200", id, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contracts.Sample{}
	for rows.Next() {
		var data []byte
		var sample contracts.Sample
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &sample); err != nil {
			return nil, err
		}
		out = append(out, sample)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}
func (tx *Tx) Prune(now time.Time) error {
	if _, err := tx.Exec("DELETE FROM samples WHERE at<?", now.Add(-24*time.Hour).UnixMilli()); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM events WHERE at<?", now.Add(-30*24*time.Hour).UnixMilli()); err != nil {
		return err
	}
	_, err := tx.Exec("DELETE FROM operations WHERE created<? AND state!='pending'", now.Add(-48*time.Hour).Unix())
	return err
}
