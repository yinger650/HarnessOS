package host

import (
	"encoding/json"
	"strconv"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/control"
	"github.com/yinger650/HarnessOS/internal/store"
)

func (p *process) refresh(now time.Time, final, success bool) {
	if p.reader == nil {
		return
	}
	page, changed := p.reader.Refresh(now, final, success)
	if !changed && !p.dirtyPage {
		return
	}
	p.dirtyPage = true
	raw, err := json.Marshal(page)
	if err != nil {
		return
	}
	err = p.h.DB.Update(func(tx *store.Tx) error {
		current, err := tx.Current(p.service)
		if err != nil || current.ID != p.run {
			return err
		}
		_, err = tx.Exec(`INSERT INTO pages(service_id,run_id,revision,projection) VALUES(?,?,?,?)
    ON CONFLICT(service_id) DO UPDATE SET run_id=excluded.run_id,revision=excluded.revision,projection=excluded.projection`, p.service, p.run, page.Revision, raw)
		if err != nil {
			return err
		}
		return tx.Emit(p.service, p.run, "page.changed", strconv.FormatInt(page.Revision, 10))
	})
	p.dirtyPage = err != nil
}
func (h *Host) page(id string) (contracts.Page, string) {
	var result contracts.Page
	var run string
	err := h.DB.Update(func(tx *store.Tx) error {
		var raw []byte
		if err := tx.QueryRow("SELECT projection,run_id FROM pages WHERE service_id=?", id).Scan(&raw, &run); err != nil {
			return err
		}
		return json.Unmarshal(raw, &result)
	})
	if err != nil {
		return contracts.Page{}, ""
	}
	return result, run
}
func activeSpec(row store.Service) control.Spec {
	if m := control.StateOf(row).ActiveManifest; len(m) > 0 {
		return control.SpecOf(store.Service{Manifest: m})
	}
	return control.SpecOf(row)
}
func (h *Host) Page(row store.Service) contracts.Page {
	d, st := activeSpec(row), control.StateOf(row)
	if d.Profile != "ai" {
		return contracts.Page{Source: "fallback", Freshness: "waiting", Revision: row.Revision}
	}
	v, run := h.page(row.ID)
	endedJob := d.Kind == "job" && st.RunID == "" && st.LastRunID == run && (st.Observed == "succeeded" || st.Observed == "failed")
	if run != "" && (st.RunID == run || endedJob && (v.Freshness == "history" || v.Freshness == "error")) {
		if st.Observed == "unknown" || st.LastError == "RECONCILE_RECEIPT" {
			v.Freshness = "error"
		}
		return v
	}
	freshness := "waiting"
	if endedJob && st.LastRunID != "" {
		freshness = "error"
	}
	return contracts.Page{Source: "native", Freshness: freshness, Revision: v.Revision}
}
