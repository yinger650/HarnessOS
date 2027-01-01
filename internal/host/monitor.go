package host

import (
	"encoding/json"
	"errors"
	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/control"
	"github.com/yinger650/HarnessOS/internal/metrics"
	"github.com/yinger650/HarnessOS/internal/onepage"
	"github.com/yinger650/HarnessOS/internal/store"
	"path/filepath"
	"strings"
	"time"
)

// Tick is called by one timer. Use the same time for every process so that
// all services share one OS process snapshot per interval.
func (h *Host) Tick(now time.Time) {
	h.Manager.Tick(now)
	if !now.Before(h.lastPrune.Add(time.Minute)) {
		if err := h.DB.Update(func(tx *store.Tx) error { return tx.Prune(now) }); err == nil {
			h.lastPrune = now
		}
	}
	rows, err := h.DB.List()
	if err != nil {
		return
	}
	for _, row := range rows {
		st := control.StateOf(row)
		active, ok := h.processes.Load(st.RunID)
		if !ok || st.Observed == "unknown" {
			h.DB.Update(func(tx *store.Tx) error { _, err := effective(tx, row, now); return err })
			continue
		}
		active.(*process).observe(row, now)
	}
}
func (p *process) observe(row store.Service, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.refresh(now, false, false)
	if !now.Before(p.nextScan) {
		p.nextScan = now.Add(time.Minute)
		go func() {
			n, partial := metrics.Directory(filepath.Join(p.h.root(p.service), "data"))
			p.mu.Lock()
			p.data, p.dataPartial = &n, partial
			p.mu.Unlock()
		}()
	}
	sample := p.sampler.Sample(p.Identity().PGID, now)
	var exceeded string
	err := p.h.DB.Update(func(tx *store.Tx) error {
		cur, err := tx.Current(p.service)
		if err != nil || cur.ID != p.run {
			return err
		}
		limits, err := effective(tx, row, now)
		if err != nil {
			return err
		}
		if err = tx.Sample(p.service, now, sample); err != nil {
			return err
		}
		exceeded = strings.Join(limits.Exceeded(sample, p.data), ",")
		if exceeded != p.exceeded {
			return tx.Emit(p.service, p.run, "alerts.changed", exceeded)
		}
		return nil
	})
	if err == nil {
		p.latest = &sample
		p.exceeded = exceeded
	}
}
func effective(tx *store.Tx, row store.Service, now time.Time) (metrics.Thresholds, error) {
	t := metrics.Thresholds(activeSpec(row).Alerts)
	b, err := tx.Override(row.ID)
	if errors.Is(err, store.ErrMissing) {
		return t, nil
	}
	if err != nil {
		return t, err
	}
	var o metrics.Override
	if err = json.Unmarshal(b, &o); err != nil {
		return t, err
	}
	limit, expired := o.Effective(now)
	if expired {
		if err = tx.SaveOverride(row.ID, nil); err != nil {
			return t, err
		}
		return t, tx.Emit(row.ID, "", "override.expired", "restored")
	}
	t.RssMiB = limit
	return t, nil
}

func (h *Host) Boost(actor, key, id string, rev int64, req contracts.Override) (store.Reply, error) {
	b, _ := json.Marshal([]any{rev, req})
	return h.DB.Do(store.Command{Actor: actor, Key: key, Action: "override", Service: id, Payload: b}, func(tx *store.Tx) (store.Reply, error) {
		row, err := tx.Get(id)
		if err != nil {
			return store.Reply{}, err
		}
		if row.Revision != rev {
			return store.Reply{}, &control.Fault{Status: 412, Code: "REVISION_MISMATCH"}
		}
		d := activeSpec(row)
		if d.Kind == "managed" {
			return store.Reply{}, &control.Fault{Status: 422, Code: "READ_ONLY"}
		}
		o, err := metrics.NewOverride(d.Alerts.RssMiB, req, time.Now())
		if err != nil {
			return store.Reply{}, &control.Fault{Status: 422, Code: "INVALID_OVERRIDE"}
		}
		data, _ := json.Marshal(o)
		if err = tx.SaveOverride(id, data); err != nil {
			return store.Reply{}, err
		}
		body, _ := json.Marshal(o.Expiry())
		return store.Reply{Code: 200, Body: body}, nil
	})
}

type View struct {
	contracts.ServiceView
	DependsOn   []string `json:"dependsOn,omitempty"`
	HealthPort  int      `json:"healthPort,omitempty"`
	AdapterRef  string   `json:"adapterRef,omitempty"`
	LastRunID   string   `json:"lastRunId,omitempty"`
	LastError   string   `json:"lastError,omitempty"`
	DataBytes   *int64   `json:"dataBytes,omitempty"`
	DataPartial bool     `json:"dataPartial,omitempty"`
	Alerts      []string `json:"alerts,omitempty"`
}

func (h *Host) View(row store.Service) View {
	d, st := activeSpec(row), control.StateOf(row)
	page := onepage.Summary(h.Page(row))
	v := View{ServiceView: contracts.ServiceView{ID: row.ID, Kind: d.Kind, Desired: row.Desired, Observed: st.Observed, Revision: row.Revision, Health: st.Health, Capabilities: []string{}, Page: &page}, DependsOn: d.DependsOn, HealthPort: d.HealthPort, AdapterRef: d.AdapterRef, LastError: st.LastError}
	if d.Kind == "job" && st.RunID == "" && (st.Observed == "succeeded" || st.Observed == "failed") {
		v.LastRunID = st.LastRunID
	}
	if st.Pending == "" && st.Observed != "unknown" {
		switch d.Kind {
		case "worker":
			v.Capabilities = []string{"start"}
			if st.RunID != "" {
				v.Capabilities = []string{"stop", "restart"}
			} else if row.Desired == "running" {
				v.Capabilities = append(v.Capabilities, "stop")
			}
		case "job":
			if row.Desired == "enabled" {
				v.Capabilities = []string{"stop"}
			} else {
				v.Capabilities = []string{"start"}
			}
			if st.RunID == "" {
				v.Capabilities = append(v.Capabilities, "run")
			}
		}
	}
	if st.RunID != "" {
		v.RunID = &st.RunID
		v.ActiveRevision = &st.ActiveRevision
	}
	if value, ok := h.processes.Load(st.RunID); ok && st.Observed != "unknown" {
		p := value.(*process)
		pid := int64(p.Identity().PID)
		v.PID = &pid
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.latest != nil {
			s := *p.latest
			t, _ := time.Parse(time.RFC3339Nano, s.At)
			s.Stale = s.Stale || metrics.Stale(t, time.Now())
			v.Sample = &s
		}
		v.DataBytes = p.data
		v.DataPartial = p.dataPartial
		if p.exceeded != "" {
			v.Alerts = strings.Split(p.exceeded, ",")
		}
	}
	return v
}
