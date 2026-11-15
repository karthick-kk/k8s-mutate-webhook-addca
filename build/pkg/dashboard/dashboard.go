// Package dashboard serves the kubetrust admin API (spec §11). Phase 3 adds
// the server-rendered UI shell; this phase ships the JSON + SSE + metrics
// surface.
package dashboard

import (
	"encoding/json"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/client-go/kubernetes"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/bundle"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/dashboard/web"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/inventory"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
)

// Version is the reported build version ("dev" for source builds; overridden
// via -ldflags -X at release time).
var Version = "dev"

// Deps carries the dashboard server's collaborators. All fields are owned by
// the caller (main wires one shared set for admission + dashboard).
type Deps struct {
	Stats     *stats.Engine
	Resolver  *nsconfig.InformerResolver
	Inventory *inventory.Inventory
	Bundle    *bundle.Reader
	Client    kubernetes.Interface
	ReadOnly  bool
	Registry  *prometheus.Registry // nil → /metrics returns 503 until wired in Task 8; main always provides one
	// Engine is the admission engine the release runs ("webhook"|"map"),
	// threaded by main from ENGINE_MODE. Empty → "webhook" (see engineMode).
	Engine string
	// EngineWarning is the startup MAP compatibility discovery result (spec
	// §5.2): non-empty when ENGINE_MODE=map but the cluster does not serve
	// admissionregistration.k8s.io/v1 MutatingAdmissionPolicy — i.e. NO
	// trust-bundle injection is active. Empty (the default, incl. out-of-cluster
	// runs) means healthy. Surfaced on /api/summary and the red banners; only
	// ever rendered in map mode (see engineWarning).
	EngineWarning string
}

// Server is the dashboard API server: a ServeMux plus the in-memory audit
// ring its write handlers (Task 6) append to and /api/audit reads back.
type Server struct {
	deps  Deps
	audit *Audit
	mux   *http.ServeMux
}

// New builds the server and registers every phase-2 route.
func New(deps Deps) *Server {
	s := &Server{deps: deps, audit: NewAudit(defaultAuditHistory), mux: http.NewServeMux()}
	s.routes()
	return s
}

// Handler returns the routed root handler.
func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) routes() {
	s.mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	s.mux.HandleFunc("/api/summary", s.handleSummary)
	s.mux.HandleFunc("/api/namespaces", s.handleNamespaces)
	// Write subtrees get the spec §12 cross-site-write protection; reads, SSE
	// and /metrics stay open to same-site tooling.
	s.mux.Handle("/api/namespaces/", crossSiteGuard(http.HandlerFunc(s.handleNamespaceMutate)))
	s.mux.HandleFunc("/api/workloads", s.handleWorkloads)
	s.mux.Handle("/api/workloads/", crossSiteGuard(http.HandlerFunc(s.handleWorkloadAction)))
	s.mux.HandleFunc("/api/bundle", s.handleBundle)
	s.mux.HandleFunc("/api/events", s.handleEvents) // Task 7: SSE stream
	s.mux.HandleFunc("/api/audit", s.handleAudit)
	s.mux.HandleFunc("/metrics", s.handleMetrics) // 503 until registry wired in Task 8
	// UI fragments (task 3): reads, polled by the overview page every 5s.
	s.mux.HandleFunc("/ui/fragments/summary", s.handleSummaryFragment)
	// UI fragments (task 4): namespaces table rows (read) and the per-row
	// toggle/drawer dispatch under the subtree.
	s.mux.HandleFunc("/ui/fragments/namespaces/rows", s.handleNsRowsFragment)
	s.mux.HandleFunc("/ui/fragments/namespaces/", s.handleNsFragment)
	// UI fragments (task 5): workloads table rows (read; the filter bar's
	// params are proxied) and the per-workload YAML drawer dispatch.
	s.mux.HandleFunc("/ui/fragments/workloads", s.handleWorkloadRowsFragment)
	s.mux.HandleFunc("/ui/fragments/workload/", s.handleWorkloadFragment)
	// UI fragments (task 6): audit table rows (read), polled every 10s.
	s.mux.HandleFunc("/ui/fragments/audit", s.handleAuditRowsFragment)
	s.mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(web.Static()))))
	s.mux.HandleFunc("/", s.handleIndex) // UI shell; falls through to 404 off-root
}

// uiPages is the sidebar/nav registry (spec §10.2): page name → label + icon.
// GET / serves the shell for these names; unknown ?page= values are 404s.
var uiPages = []struct {
	Name  string
	Label string
	Icon  string
}{
	{"overview", "Overview", "i-dashboard"},
	{"namespaces", "Namespaces", "i-cube"},
	{"workloads", "Workloads", "i-pods"},
	{"bundle", "Trust Bundle", "i-certificate"},
	{"events", "Events", "i-pulse"},
	{"audit", "Audit", "i-list"},
	{"settings", "Settings", "i-gear"},
}

// navItem is one sidebar entry; Active drives the highlight + aria-current.
type navItem struct {
	Name   string
	Label  string
	Icon   string
	Active bool
}

// pageData feeds layout.html and the content templates. Summary carries the
// overview fragment model for page=overview, Workloads the filter
// preselection for page=workloads, Bundle and Settings the task-6 page models
// (other pages leave them nil — their template sets never reference them).
type pageData struct {
	Title     string
	Page      string
	Engine    string
	Version   string
	ReadOnly  bool
	Nav       []navItem
	Summary   *summaryFragmentData
	Workloads *workloadPageData
	Bundle    *bundlePageData
	Settings  *settingsView
}

// handleIndex serves the Portainer-style shell (spec §10.1): sidebar nav with
// active highlight, header with page title + theme toggle, content column.
// ?page=<name> selects the page (Overview default); unknown names and
// non-root paths are 404s. Each page renders from its own template set
// (web.Page); pages without a file yet fall back to the index placeholder.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	name := r.URL.Query().Get("page")
	if name == "" {
		name = uiPages[0].Name
	}
	data := pageData{Engine: s.engineMode(), Version: Version, ReadOnly: s.deps.ReadOnly}
	for _, p := range uiPages {
		data.Nav = append(data.Nav, navItem{
			Name: p.Name, Label: p.Label, Icon: p.Icon, Active: p.Name == name,
		})
		if p.Name == name {
			data.Title = p.Label
			data.Page = p.Name
		}
	}
	if data.Title == "" {
		http.NotFound(w, r)
		return
	}
	if data.Page == "overview" {
		data.Summary = s.summaryFragmentData()
	}
	if data.Page == "workloads" {
		// URL params preselect the filter bar (the overview drift card
		// deep-links here with ?status=Missing&namespace=…).
		data.Workloads = s.workloadsPageData(r.URL.Query())
	}
	if data.Page == "bundle" {
		// The bundle read failure modes (missing ConfigMap, unwired reader,
		// upstream errors) degrade to the page's empty/error states — never a
		// 500 for a pre-provisioned cluster.
		data.Bundle = s.bundlePageData(r.Context())
	}
	if data.Page == "settings" {
		data.Settings = s.settingsPageData(r.Context())
	}
	tpl, ok := web.Page(data.Page)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = tpl.ExecuteTemplate(w, "layout.html", data)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
