package dashboard

import (
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/inventory"
)

// injectionScanWindow bounds how far back the stats ring is scanned for
// injectionsLast24h: the most recent 1000 events (a floor once the ring wraps).
const injectionScanWindow = 1000

// handleSummary renders the overview payload (spec §11). Every input is an
// in-process snapshot, so cluster-data problems degrade to zero values
// (fail-open) rather than 500s — the UI keeps rendering.
func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request) {
	workloads := s.deps.Inventory.Workloads()
	counts := map[inventory.Status]int{}
	for _, wl := range workloads {
		counts[wl.Status]++
	}
	protected, totalPods, drift := s.deps.Inventory.PodsSummary(true)
	entries := s.deps.Resolver.ListNamespaces()
	enabled := 0
	for _, e := range entries {
		if e.Settings.Enabled {
			enabled++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"namespacesEnabled": enabled,
		"namespacesTotal":   len(entries),
		"workloads": map[string]int{
			"protected": counts[inventory.StatusProtected],
			"missing":   counts[inventory.StatusMissing],
			"excluded":  counts[inventory.StatusExcluded],
		},
		"pods":              map[string]int{"protected": protected, "total": totalPods, "drift": len(drift)},
		"injectionsLast24h": s.injectionsLast24h(),
		"decisionCounters":  s.deps.Stats.Counters(),
		"engine":            "webhook",
		"readOnly":          s.deps.ReadOnly,
		"version":           Version,
	})
}

// injectionsLast24h counts "injected" decisions in the trailing 24h, scanning
// the stats ring window Recent(max(0, Total()-1000), 1000). Once the ring
// wraps this is a floor: older injected decisions are only visible while they
// remain in the ring.
func (s *Server) injectionsLast24h() int {
	total := s.deps.Stats.Total()
	since := uint64(0)
	if total > injectionScanWindow {
		since = total - injectionScanWindow
	}
	events := s.deps.Stats.Recent(since, injectionScanWindow)
	cutoff := time.Now().Add(-24 * time.Hour)
	count := 0
	for _, ev := range events {
		if ev.Decision == "injected" && ev.Time.After(cutoff) {
			count++
		}
	}
	return count
}

// namespaceEntry is one /api/namespaces row: enabled flag plus per-namespace
// workload status counts (spec §11 "list + settings + counts").
type namespaceEntry struct {
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Protected int    `json:"protected"`
	Missing   int    `json:"missing"`
	Excluded  int    `json:"excluded"`
}

// handleNamespaces lists every namespace with its settings-derived enabled
// flag and workload status tally. ListNamespaces already sorts by name; that
// order is preserved.
func (s *Server) handleNamespaces(w http.ResponseWriter, r *http.Request) {
	entries := s.deps.Resolver.ListNamespaces()
	counts := make(map[string]map[inventory.Status]int)
	for _, wl := range s.deps.Inventory.Workloads() {
		if counts[wl.Namespace] == nil {
			counts[wl.Namespace] = make(map[inventory.Status]int)
		}
		counts[wl.Namespace][wl.Status]++
	}
	out := make([]namespaceEntry, 0, len(entries))
	for _, e := range entries {
		entry := namespaceEntry{
			Name:    e.Name,
			Enabled: e.Settings.Enabled,
		}
		if c := counts[e.Name]; c != nil {
			entry.Protected = c[inventory.StatusProtected]
			entry.Missing = c[inventory.StatusMissing]
			entry.Excluded = c[inventory.StatusExcluded]
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"namespaces": out})
}

// statusFilters maps the lowercased ?status= value to its inventory status.
// Anything unrecognized matches nothing: the UI sends chip states freely, so
// an unknown status must yield an empty result set rather than a 400
// (spec §11 — validation errors are for write endpoints).
var statusFilters = map[string]inventory.Status{
	"protected": inventory.StatusProtected,
	"missing":   inventory.StatusMissing,
	"excluded":  inventory.StatusExcluded,
}

// filterWorkloads applies the /api/workloads query filters to a snapshot:
// kind/namespace/status are case-insensitive exact matches, q a
// case-insensitive substring on name; every provided filter ANDs with the
// rest and empty values mean "no filter". An unrecognized status returns nil,
// which handleWorkloads normalizes to an empty JSON array (never 400).
func filterWorkloads(in []inventory.Workload, kind, namespace, status, q string) []inventory.Workload {
	var wantStatus inventory.Status
	if status != "" {
		st, ok := statusFilters[strings.ToLower(status)]
		if !ok {
			return nil
		}
		wantStatus = st
	}
	needle := strings.ToLower(q)
	out := make([]inventory.Workload, 0, len(in))
	for _, wl := range in {
		if kind != "" && !strings.EqualFold(wl.Kind, kind) {
			continue
		}
		if namespace != "" && !strings.EqualFold(wl.Namespace, namespace) {
			continue
		}
		if status != "" && wl.Status != wantStatus {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(wl.Name), needle) {
			continue
		}
		out = append(out, wl)
	}
	return out
}

// handleWorkloads returns the inventory snapshot, already sorted by the
// inventory (namespace, kind, name), narrowed by the spec §11 query filters
// (kind, namespace, status, q — see filterWorkloads). Filtering runs before
// the empty-array normalization, so an empty or fully-filtered snapshot
// serializes as [] not null and clients can iterate unconditionally.
func (s *Server) handleWorkloads(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	workloads := filterWorkloads(s.deps.Inventory.Workloads(),
		query.Get("kind"), query.Get("namespace"), query.Get("status"), query.Get("q"))
	if workloads == nil {
		workloads = []inventory.Workload{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"workloads": workloads})
}

// handleBundle serves the parsed trust bundle. A missing ConfigMap is the one
// expected not-found state (pre-provision); every other read failure is
// upstream — 502 bad gateway, never a 500 (fail-open read rule). A nil reader
// (main skips it when CA_CONFIGMAP_NAMESPACE is unset) degrades to 503.
func (s *Server) handleBundle(w http.ResponseWriter, r *http.Request) {
	if s.deps.Bundle == nil {
		writeError(w, http.StatusServiceUnavailable, "bundle reader not configured")
		return
	}
	info, err := s.deps.Bundle.Read(r.Context())
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "bundle configmap not found")
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// handleAudit serves the audit ring, newest first, with the server's
// read-only flag so the UI can hide write affordances.
func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"entries":  s.audit.Recent(defaultAuditHistory),
		"readOnly": s.deps.ReadOnly,
	})
}

// handleNamespaceMutate and handleWorkloadAction (the Task 6 write routes under
// /api/namespaces/{name}/... and /api/workloads/{kind}/{ns}/{name}/...) live in
// handlers_write.go; the /api/events SSE stream and /metrics handlers live in
// handlers_stream.go.
