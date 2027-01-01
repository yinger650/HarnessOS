package api

import (
	"encoding/json"
	"fmt"
	"github.com/yinger650/HarnessOS/internal/onepage"
	"net/http"
	"strconv"
	"time"
)

func (s server) events(w http.ResponseWriter, r *http.Request) {
	cursor := int64(0)
	if value := r.Header.Get("Last-Event-ID"); value != "" {
		v, err := strconv.ParseInt(value, 10, 64)
		if err != nil || v < 0 {
			reject(w, 400, "INVALID_CURSOR")
			return
		}
		cursor = v
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		reject(w, 500, "STREAM_UNAVAILABLE")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	controller := http.NewResponseController(w)
	for {
		events, reset, err := s.DB.Events(cursor, 128)
		if err != nil {
			return
		}
		controller.SetWriteDeadline(time.Now().Add(20 * time.Second))
		if reset {
			cursor = 0
			if len(events) > 0 {
				cursor = events[0].Seq - 1
			}
			if _, err = fmt.Fprintf(w, "id: %d\nevent: reset\ndata: {}\n\n", cursor); err != nil {
				return
			}
		}
		for _, e := range events {
			var data any = e
			if e.Action == "page.changed" {
				rev, _ := strconv.ParseInt(e.Result, 10, 64)
				data = onepage.Event(e.Service, rev)
			}
			raw, _ := json.Marshal(data)
			if _, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.Seq, e.Action, raw); err != nil {
				return
			}
			cursor = e.Seq
		}
		flusher.Flush()
		if len(events) == 128 {
			continue
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		case <-ping.C:
			if _, err = fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
		}
	}
}
