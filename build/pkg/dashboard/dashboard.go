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
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
