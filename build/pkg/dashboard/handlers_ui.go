// handlers_ui.go serves the server-rendered UI beyond the shell: the overview
// page's polled summary fragment (task 3) and the namespaces page's table
// fragments (task 4: rows, row toggle, per-namespace drawer). Page handlers
// stay in dashboard.go; write handlers live in handlers_write.go, reads in
// handlers_read.go.
package dashboard

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/dashboard/web"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
)

// counterRow is one row of the webhook health card's decision table: a
// "Kind/decision" counter split for template rendering, with the chip variant
// precomputed (Go side) so the template needs no helper funcs.
type counterRow struct {
	Kind      string
	Decision  string
	Count     uint64
	ChipClass string
}

// healthView aggregates the decision counters for the health card: totals
// plus the per-kind/decision rows, sorted for deterministic rendering.
type healthView struct {
	Total    uint64
	Injected uint64
	Errors   uint64
	Rows     []counterRow
}

// decisionChipClass maps an admission decision to its reserved semantic chip
// variant (DESIGN.md usage rules: green = protected/ok, red = missing/error,
// gray = excluded/disabled). Unknown decisions stay neutral — never invent a
// semantic for them.
func decisionChipClass(decision string) string {
	switch decision {
	case "injected":
		return "chip-success"
	case "missing", "error":
		return "chip-danger"
	default: // excluded, noop, anything new
		return "chip-neutral"
	}
}

// newHealthView splits and aggregates the "Kind/decision" counters map.
func newHealthView(counters map[string]uint64) healthView {
	h := healthView{Rows: make([]counterRow, 0, len(counters))}
	for key, count := range counters {
		kind, decision, _ := strings.Cut(key, "/")
		h.Total += count
		switch decision {
		case "injected":
			h.Injected += count
		case "error":
			h.Errors += count
		}
		h.Rows = append(h.Rows, counterRow{
			Kind: kind, Decision: decision, Count: count,
			ChipClass: decisionChipClass(decision),
		})
	}
	sort.Slice(h.Rows, func(i, j int) bool {
		if h.Rows[i].Kind != h.Rows[j].Kind {
			return h.Rows[i].Kind < h.Rows[j].Kind
		}
		return h.Rows[i].Decision < h.Rows[j].Decision
	})
	return h
}

// summaryFragmentData is the render model for the overview summary fragment:
// the stat-cards snapshot plus the derived webhook health view.
type summaryFragmentData struct {
	View   summaryView
	Health healthView
}

// summaryFragmentData builds the model shared by the overview page's inline
// render and the polled fragment endpoint — one source of truth, no extra
// JSON hop (task brief step 1).
func (s *Server) summaryFragmentData() *summaryFragmentData {
	v := s.summarySnapshot()
	return &summaryFragmentData{View: v, Health: newHealthView(v.DecisionCounters)}
}

// handleSummaryFragment serves the overview stat-cards row + webhook health
// card (or MAP engine banner) as an htmx HTML fragment; the overview page
// polls it every 5s via hx-trigger="every 5s". It renders the same
// "summary-cards" template the page inlines, computed from the same deps as
// /api/summary. Responses are no-store: every poll must be fresh.
func (s *Server) handleSummaryFragment(w http.ResponseWriter, r *http.Request) {
	tpl, ok := web.Page("overview")
	if !ok {
		// Unreachable while overview.html exists; guarded for template-set changes.
		writeError(w, http.StatusInternalServerError, "overview template missing")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = tpl.ExecuteTemplate(w, "summary-cards", s.summaryFragmentData())
}

// --- Namespaces page fragments (task 4) ---

// nsRowView is the render model for one namespaces-table row. Chip variants
// and the destructive-confirm sentence are precomputed here so the template
// needs no helper funcs (task-3 pattern); the confirm text bakes in the
// affected protected-workload count the guardrail requires.
type nsRowView struct {
	Name            string
	Enabled         bool
	StatusChip      string
	Protected       int
	ExclusionsCount int
	MountOverride   bool
	MountPathCount  int
	ReadOnly        bool
	ConfirmText     string
}

// nsDrawerView is the render model for the per-namespace drawer: the row's
// identity plus the settings the two editors act on. Warnings carries the
// namespace's annotation parse warnings (fail-open §6.3) so the drawer can
// explain why configured entries are missing from the lists.
type nsDrawerView struct {
	nsRowView
	Exclusions []string
	MountPaths []nsconfig.MountPath
	Warnings   []string
}

// nsRowViews maps the shared namespaceEntries rows to the table's render
// model. Disabled renders with the reserved neutral chip (gray = disabled);
// Enabled with success (green = ok).
func nsRowViews(entries []namespaceEntry, readOnly bool) []nsRowView {
	out := make([]nsRowView, 0, len(entries))
	for _, e := range entries {
		out = append(out, nsRowViewFor(e, readOnly))
	}
	return out
}

// nsRowViewFor builds one row view; ConfirmText is only set on enabled rows
// (the disable direction — the destructive one that must confirm).
func nsRowViewFor(e namespaceEntry, readOnly bool) nsRowView {
	v := nsRowView{
		Name:            e.Name,
		Enabled:         e.Enabled,
		StatusChip:      "chip-neutral",
		Protected:       e.Protected,
		ExclusionsCount: len(e.Exclusions),
		MountOverride:   e.MountOverride,
		MountPathCount:  len(e.MountPaths),
		ReadOnly:        readOnly,
	}
	if e.Enabled {
		v.StatusChip = "chip-success"
		v.ConfirmText = fmt.Sprintf(
			"Disable injection for %s? %d protected workload%s will stop receiving the trust bundle on next rollout.",
			e.Name, e.Protected, plural(e.Protected))
	}
	return v
}

// plural returns the workload noun suffix for a count ("1 workload",
// "2 workloads", "0 workloads").
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// nsDrawerViewFor builds the drawer render model from the namespace's shared
// row data.
func nsDrawerViewFor(e namespaceEntry, readOnly bool) nsDrawerView {
	return nsDrawerView{
		nsRowView:  nsRowViewFor(e, readOnly),
		Exclusions: e.Exclusions,
		MountPaths: e.MountPaths,
		Warnings:   e.Warnings,
	}
}

// renderNsFragment executes a namespaces-page fragment define with the shared
// headers the htmx swaps expect (fresh every response — no-store).
func renderNsFragment(w http.ResponseWriter, define string, data any) {
	tpl, ok := web.Page("namespaces")
	if !ok {
		// Unreachable while namespaces.html exists; guarded for template-set changes.
		writeError(w, http.StatusInternalServerError, "namespaces template missing")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = tpl.ExecuteTemplate(w, define, data)
}

// handleNsRowsFragment serves the namespaces table's tbody content: one row
// per namespace (or the empty state when the cluster has none). The page
// renders skeleton rows and fetches this fragment via hx-trigger="load",
// giving the table its loading/empty/populated states (guardrail 7).
func (s *Server) handleNsRowsFragment(w http.ResponseWriter, r *http.Request) {
	renderNsFragment(w, "ns-rows", nsRowViews(s.namespaceEntries(), s.deps.ReadOnly))
}

// handleNsFragment dispatches /ui/fragments/namespaces/{name}/{action}:
// toggle (POST, cross-site guarded like the API write subtree it mutates
// through) and drawer (GET, a plain read). The rows fragment above is its own
// exact-match route.
func (s *Server) handleNsFragment(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/ui/fragments/namespaces/")
	name, action, found := strings.Cut(rest, "/")
	if !found || name == "" || action == "" {
		writeError(w, http.StatusNotFound, "unknown namespace fragment")
		return
	}
	switch action {
	case "toggle":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		crossSiteGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleNsToggleFragment(w, r, name)
		})).ServeHTTP(w, r)
	case "drawer":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		s.handleNsDrawerFragment(w, r, name)
	default:
		writeError(w, http.StatusNotFound, "unknown namespace fragment")
	}
}

// handleNsToggleFragment flips a namespace's enabled state through the same
// patchNamespaceEnable mutation the API endpoint uses and returns the updated
// row fragment. The row renders the target state directly: the informer cache
// may lag the patch by a tick, and the operator must see the result now.
// Errors keep the JSON error contract ({\"error\"}) so the client's toast can
// surface them; htmx does not swap non-2xx responses by default.
func (s *Server) handleNsToggleFragment(w http.ResponseWriter, r *http.Request, name string) {
	if !s.guardWrite(w, r, "namespace.toggle", name) {
		return // read-only answers 403 (the toggle is hidden server-side anyway)
	}
	entry, ok := s.namespaceEntry(name)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("namespace %q not found", name))
		return
	}
	enable := !entry.Enabled
	if err := s.patchNamespaceEnable(r, name, enable); err != nil {
		writePatchError(w, name, err)
		return
	}
	entry.Enabled = enable
	renderNsFragment(w, "ns-row", nsRowViewFor(entry, s.deps.ReadOnly))
}

// handleNsDrawerFragment serves the per-namespace drawer with the namespace's
// current exclusions and mount paths (the same settings snapshot /api/namespaces
// serves — no re-read of raw annotations). Task 5's Exclude action reuses this
// endpoint to open the same drawer pre-focused on the exclusions editor.
func (s *Server) handleNsDrawerFragment(w http.ResponseWriter, r *http.Request, name string) {
	entry, ok := s.namespaceEntry(name)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("namespace %q not found", name))
		return
	}
	renderNsFragment(w, "ns-drawer", nsDrawerViewFor(entry, s.deps.ReadOnly))
}
