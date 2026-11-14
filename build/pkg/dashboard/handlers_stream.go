package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
)

// handleMetrics exposes the wired Prometheus registry via promhttp. A nil
// registry means metrics were never wired by main (Task 8): 503 tells
// scrapers the endpoint exists but is unavailable.
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if s.deps.Registry == nil {
		writeError(w, http.StatusServiceUnavailable, "metrics registry not wired")
		return
	}
	promhttp.HandlerFor(s.deps.Registry, promhttp.HandlerOpts{}).ServeHTTP(w, r)
}

// handleEvents streams admission events as SSE (spec §11): one
// `id: <seq>` / `event: admission` / `data: <Event JSON>` frame per event,
// a 1s poll of the stats ring, and a 15s heartbeat comment. ?since= (or the
// Last-Event-ID header on reconnect) seeds the replay cursor; anything
// between the cursor and now drains immediately, and the stream exits when
// the request context is canceled.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	cursor := uint64(0)
	if since := r.URL.Query().Get("since"); since != "" {
		fmt.Sscanf(since, "%d", &cursor)
	} else if leid := r.Header.Get("Last-Event-ID"); leid != "" {
		fmt.Sscanf(leid, "%d", &cursor)
	}

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()

	write := func(ev stats.Event) {
		data, _ := json.Marshal(ev)
		fmt.Fprintf(w, "id: %d\nevent: admission\ndata: %s\n\n", ev.Seq, data)
		flusher.Flush()
	}

	// drain anything between cursor and now immediately
	for _, ev := range s.deps.Stats.Recent(cursor, 200) {
		write(ev)
		cursor = ev.Seq
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			for _, ev := range s.deps.Stats.Recent(cursor, 200) {
				write(ev)
				cursor = ev.Seq
			}
		case <-beat.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}
