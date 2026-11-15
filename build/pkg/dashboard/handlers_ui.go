// handlers_ui.go serves the server-rendered UI beyond the shell: the overview
// page's polled summary fragment (task 3). Page handlers stay in dashboard.go;
// write handlers live in handlers_write.go, reads in handlers_read.go.
package dashboard

import (
	"net/http"
	"sort"
	"strings"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/dashboard/web"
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
