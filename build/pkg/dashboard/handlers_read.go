package dashboard

import (
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/inventory"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
)

// injectionScanWindow bounds how far back the stats ring is scanned for
// injectionsLast24h: the most recent 1000 events (a floor once the ring wraps).
const injectionScanWindow = 1000

// summaryView is the overview snapshot behind /api/summary and the overview
// page's summary fragment (task 3). Field names mirror the JSON payload; the
// shape of /api/summary itself is pinned (spec §11) — EngineWarning is the one
// additive field (phase 5 final review, spec §5.2 red banner) and is omitted
// from the JSON payload when empty.
type summaryView struct {
	NamespacesEnabled  int
	NamespacesTotal    int
	WorkloadsProtected int
	WorkloadsMissing   int
	WorkloadsExcluded  int
	PodsProtected      int
	PodsTotal          int
	PodsDrift          int
	InjectionsLast24h  int
	DecisionCounters   map[string]uint64
	Engine             string
	EngineWarning      string
	Version            string
}

// engineMode reports the admission engine this release runs: Deps.Engine as
// threaded by main from ENGINE_MODE, defaulting to "webhook" when unset (cold
// start, tests that never wire it) and defensively normalizing unknown values
// to "webhook" — main already validates ENGINE_MODE, but a library consumer
// constructing Deps directly must not be able to re-create the split-brain of
// MAP banners for an engine that is not actually map. The UI branches on
// != webhook, so every consumer — /api/summary, the summary fragment, the
// Settings page and the shell header badge — must resolve through this one
// helper.
func (s *Server) engineMode() string {
	if s.deps.Engine == "map" {
		return "map"
	}
	return "webhook"
}

// engineWarning reports the startup MAP compatibility discovery result
// threaded by main into Deps.EngineWarning (spec §5.2): non-empty means
// ENGINE_MODE=map on a cluster that does not serve the MutatingAdmissionPolicy
// API — NO injection is active. Like engineMode it normalizes defensively: the
// warning only ever surfaces in map mode, so a garbage Engine value cannot
// carry a warning it could not have earned.
func (s *Server) engineWarning() string {
	if s.engineMode() != "map" {
		return ""
	}
	return s.deps.EngineWarning
}

// summarySnapshot computes the overview snapshot in one pass from the same
// in-process deps as /api/summary. Every input is an in-process snapshot, so
// cluster-data problems degrade to zero values (fail-open) rather than 500s —
// the UI keeps rendering. Nil collaborators (cold start, main not wired yet)
// degrade the same way instead of panicking.
func (s *Server) summarySnapshot() summaryView {
	v := summaryView{
		Engine:           s.engineMode(),
		EngineWarning:    s.engineWarning(),
		Version:          Version,
		DecisionCounters: map[string]uint64{},
	}
	if s.deps.Stats != nil {
		v.DecisionCounters = s.deps.Stats.Counters()
		v.InjectionsLast24h = s.injectionsLast24h()
	}
	if s.deps.Inventory != nil {
		counts := map[inventory.Status]int{}
		for _, wl := range s.deps.Inventory.Workloads() {
			counts[wl.Status]++
		}
		protected, totalPods, drift := s.deps.Inventory.PodsSummary(true)
		v.WorkloadsProtected = counts[inventory.StatusProtected]
		v.WorkloadsMissing = counts[inventory.StatusMissing]
		v.WorkloadsExcluded = counts[inventory.StatusExcluded]
		v.PodsProtected = protected
		v.PodsTotal = totalPods
		v.PodsDrift = len(drift)
	}
	if s.deps.Resolver != nil {
		entries := s.deps.Resolver.ListNamespaces()
		enabled := 0
		for _, e := range entries {
			if e.Settings.Enabled {
				enabled++
			}
		}
		v.NamespacesEnabled = enabled
		v.NamespacesTotal = len(entries)
	}
	return v
}

// handleSummary renders the overview payload (spec §11). engineWarning is the
// one additive field (spec §5.2 red banner): present only when the startup
// MAP discovery failed, absent otherwise — the pinned shape is unchanged for
// healthy clusters.
func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request) {
	v := s.summarySnapshot()
	payload := map[string]any{
		"namespacesEnabled": v.NamespacesEnabled,
		"namespacesTotal":   v.NamespacesTotal,
		"workloads": map[string]int{
			"protected": v.WorkloadsProtected,
			"missing":   v.WorkloadsMissing,
			"excluded":  v.WorkloadsExcluded,
		},
		"pods":              map[string]int{"protected": v.PodsProtected, "total": v.PodsTotal, "drift": v.PodsDrift},
		"injectionsLast24h": v.InjectionsLast24h,
		"decisionCounters":  v.DecisionCounters,
		"engine":            v.Engine,
		"readOnly":          s.deps.ReadOnly,
		"version":           v.Version,
	}
	if v.EngineWarning != "" {
		payload["engineWarning"] = v.EngineWarning
	}
	writeJSON(w, http.StatusOK, payload)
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

// namespaceEntry is one /api/namespaces row: enabled flag, the namespace's
// settings snapshot (exclusion entries, mount-path override) and per-namespace
// workload status counts (spec §11 "list + settings + counts"). The settings
// fields feed the namespaces page's drawer editors (task 4) — the same data
// the webhook acts on, never a re-read of raw annotations.
type namespaceEntry struct {
	Name          string               `json:"name"`
	Enabled       bool                 `json:"enabled"`
	Protected     int                  `json:"protected"`
	Missing       int                  `json:"missing"`
	Excluded      int                  `json:"excluded"`
	Exclusions    []string             `json:"exclusions"`
	MountPaths    []nsconfig.MountPath `json:"mountPaths"`
	MountOverride bool                 `json:"mountOverride"`
	Warnings      []string             `json:"warnings,omitempty"`
}

// namespaceEntries builds the /api/namespaces rows shared by the JSON endpoint
// and the task-4 UI fragments (rows / toggle / drawer) — one source of
// namespace truth, no extra JSON hop. ListNamespaces already sorts by name;
// that order is preserved. Nil collaborators (cold start) degrade to an empty
// list instead of panicking (fail-open read rule).
func (s *Server) namespaceEntries() []namespaceEntry {
	if s.deps.Resolver == nil {
		return []namespaceEntry{}
	}
	entries := s.deps.Resolver.ListNamespaces()
	counts := make(map[string]map[inventory.Status]int)
	if s.deps.Inventory != nil {
		for _, wl := range s.deps.Inventory.Workloads() {
			if counts[wl.Namespace] == nil {
				counts[wl.Namespace] = make(map[inventory.Status]int)
			}
			counts[wl.Namespace][wl.Status]++
		}
	}
	out := make([]namespaceEntry, 0, len(entries))
	for _, e := range entries {
		entry := namespaceEntry{
			Name:       e.Name,
			Enabled:    e.Settings.Enabled,
			Exclusions: make([]string, 0, len(e.Settings.Exclusions)),
			MountPaths: make([]nsconfig.MountPath, 0, len(e.Settings.MountPaths)),
			Warnings:   e.Settings.Warnings,
		}
		for _, x := range e.Settings.Exclusions {
			entry.Exclusions = append(entry.Exclusions, x.Kind+"/"+x.Pattern)
		}
		entry.MountPaths = append(entry.MountPaths, e.Settings.MountPaths...)
		entry.MountOverride = len(entry.MountPaths) > 0
		if c := counts[e.Name]; c != nil {
			entry.Protected = c[inventory.StatusProtected]
			entry.Missing = c[inventory.StatusMissing]
			entry.Excluded = c[inventory.StatusExcluded]
		}
		out = append(out, entry)
	}
	return out
}

// namespaceEntry returns the named namespace's row, ok=false when the resolver
// cache holds no such namespace (cold start, or deleted since page load).
func (s *Server) namespaceEntry(name string) (namespaceEntry, bool) {
	for _, e := range s.namespaceEntries() {
		if e.Name == name {
			return e, true
		}
	}
	return namespaceEntry{}, false
}

// handleNamespaces lists every namespace with its settings-derived enabled
// flag, settings snapshot and workload status tally.
func (s *Server) handleNamespaces(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"namespaces": s.namespaceEntries()})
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
// serializes as [] not null and clients can iterate unconditionally. A nil
// inventory (cold start, main not wired yet) degrades to the same [] instead
// of panicking — the same fail-open rule the UI fragments apply.
func (s *Server) handleWorkloads(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	var workloads []inventory.Workload
	if s.deps.Inventory != nil {
		workloads = filterWorkloads(s.deps.Inventory.Workloads(),
			query.Get("kind"), query.Get("namespace"), query.Get("status"), query.Get("q"))
	}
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
