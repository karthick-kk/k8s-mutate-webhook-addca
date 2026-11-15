package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/bundle"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/dashboard"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/inventory"
	m "github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/mutate"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	admissionAddr        = ":8443"
	defaultDashboardPort = "8680"
	// cacheSyncTimeout bounds the startup wait for the shared informer caches;
	// on timeout we log a warning and serve anyway (fail-open, spec §6.3)
	// rather than refusing admission traffic.
	cacheSyncTimeout = 10 * time.Second
)

// buildServerOpts carries the dashboard-facing switches main parses from the
// DASHBOARD_* env vars. Version is accepted for future -ldflags wiring but
// deliberately unused: dashboard.Version stays "dev" for source builds.
type buildServerOpts struct {
	DashboardEnabled  bool
	DashboardPort     string
	DashboardReadOnly bool
	Version           string
}

// runtime is everything main needs to run and shut the process down.
type runtime struct {
	stats     *stats.Engine
	resolver  nsconfig.Resolver
	informer  *nsconfig.InformerResolver // concrete resolver for dashboard.Deps; nil out-of-cluster
	registry  *prometheus.Registry
	hist      *prometheus.HistogramVec
	admission *http.Server
	dashboard *http.Server // nil when disabled or no in-cluster config
	factory   informers.SharedInformerFactory
	inventory *inventory.Inventory
	cancel    context.CancelFunc // closes the factory stop channel; main calls it after both servers are down
}

// server carries the shared dependencies for HTTP handlers.
type server struct {
	stats    *stats.Engine
	resolver nsconfig.Resolver
	hist     *prometheus.HistogramVec
}

// observeDuration records admission latency on the shared registry's
// histogram. A nil histogram (tests building server literals directly) is a
// no-op.
func (s *server) observeDuration(kind string, d time.Duration) {
	if s.hist == nil {
		return
	}
	s.hist.WithLabelValues(kind).Observe(d.Seconds())
}

func handleRoot(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "hello %q", html.EscapeString(r.URL.Path))
}

func (s *server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "ok")
}

// envelope extracts just the request metadata needed before mutation.
type envelope struct {
	Request struct {
		Kind struct {
			Kind string `json:"kind"`
		} `json:"kind"`
		UID       string `json:"uid"`
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"request"`
}

// allowUnmodified marshals an allow-unmodified AdmissionReview response for
// the given admission UID — the reply served when a request panics (spec §7).
func allowUnmodified(uid string) ([]byte, error) {
	review := admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{Kind: "AdmissionReview", APIVersion: admissionv1.SchemeGroupVersion.String()},
		Response: &admissionv1.AdmissionResponse{
			UID:     types.UID(uid),
			Allowed: true,
			Result:  &metav1.Status{Status: "Success"},
		},
	}
	return json.Marshal(review)
}

func (s *server) handleMutate(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	body, err := io.ReadAll(r.Body)
	defer r.Body.Close()
	if err != nil {
		sendError(err, w)
		return
	}

	// Envelope parse: the metadata needed before mutation, plus the fallbacks
	// for stats events and the panic path.
	var env envelope
	_ = json.Unmarshal(body, &env)

	s.mutateUnderRecover(w, r, body, env, start)
}

// mutateUnderRecover runs resolve → mutate → stats record under a per-request
// recover (spec §7): a panic anywhere in the admission path records an error
// event and allows the request unmodified instead of failing admission.
func (s *server) mutateUnderRecover(w http.ResponseWriter, r *http.Request, body []byte, env envelope, start time.Time) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("panic serving /mutate: %v", rec)
			elapsed := time.Since(start)
			s.stats.Record(stats.Event{
				Kind: env.Request.Kind.Kind, Name: env.Request.Name, Namespace: env.Request.Namespace,
				Decision: "error", Reason: fmt.Sprintf("panic: %v", rec),
				DurationMS: elapsed.Milliseconds(),
			})
			s.observeDuration(env.Request.Kind.Kind, elapsed)
			w.WriteHeader(http.StatusOK)
			if uid := env.Request.UID; uid != "" {
				if out, err := allowUnmodified(uid); err == nil {
					w.Write(out)
				}
			}
		}
	}()

	// Resolve namespace settings. On resolver failure we fail open with
	// defaults — pod creation must never block on configuration lookup.
	settings, err := s.resolver.Settings(r.Context(), env.Request.Namespace)
	if err != nil {
		log.Printf("resolver error for namespace %q: %v", env.Request.Namespace, err)
		settings = nsconfig.Settings{Enabled: true}
	}
	for _, warn := range settings.Warnings {
		log.Printf("namespace %q config warning: %s", env.Request.Namespace, warn)
	}

	resp, meta, decision, err := m.MutateWithSettings(body, settings, m.GetConfig())
	if err != nil {
		// meta may be partially empty on early failure — fall back to the envelope.
		kind := meta.Kind
		if kind == "" {
			kind = env.Request.Kind.Kind
		}
		name := meta.Name
		if name == "" {
			name = env.Request.Name
		}
		ns := meta.Namespace
		if ns == "" {
			ns = env.Request.Namespace
		}
		elapsed := time.Since(start)
		s.stats.Record(stats.Event{Kind: kind, Name: name, Namespace: ns,
			Decision: "error", Reason: err.Error(),
			DurationMS: elapsed.Milliseconds()})
		s.observeDuration(kind, elapsed)
		sendError(err, w)
		return
	}

	elapsed := time.Since(start)
	s.stats.Record(stats.Event{
		Kind: meta.Kind, Name: meta.Name, Namespace: meta.Namespace,
		Decision: string(decision), DurationMS: elapsed.Milliseconds(),
	})
	s.observeDuration(meta.Kind, elapsed)

	w.WriteHeader(http.StatusOK)
	w.Write(resp)
}

func sendError(err error, w http.ResponseWriter) {
	log.Println(err)
	w.WriteHeader(http.StatusInternalServerError)
	fmt.Fprintf(w, "%s", err)
}

// newKubeClient builds the in-cluster client. A package var so tests can stub
// the cluster (fake clientset, or a forced error for the out-of-cluster path).
var newKubeClient = func() (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(cfg)
}

// buildServer assembles the admission server and (in-cluster, when enabled)
// the dashboard server with their shared stats engine and metrics registry.
func buildServer(opts buildServerOpts) *runtime {
	rt := &runtime{stats: stats.NewEngine(1000)}

	// One registry shared by admission metrics and the dashboard /metrics
	// endpoint: decision counters, go runtime gauges and the admission
	// latency histogram.
	rt.registry = prometheus.NewRegistry()
	rt.hist = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "kubetrust_admission_duration_seconds",
		Help:    "Admission mutation handling duration in seconds, by workload kind.",
		Buckets: prometheus.ExponentialBuckets(0.001, 2, 10), // 1ms .. ~0.5s
	}, []string{"kind"})
	rt.registry.MustRegister(rt.stats.NewPromCollector(), prometheus.NewGoCollector(), rt.hist)

	// Stop channel for the shared informer factory: main cancels it only
	// after both HTTP servers have shut down.
	factoryCtx, cancel := context.WithCancel(context.Background())
	rt.cancel = cancel

	srv := &server{stats: rt.stats, hist: rt.hist}

	// Outside a cluster (tests, local runs) the webhook still serves /mutate
	// with default settings; the dashboard needs a client, so it stays down.
	client, err := newKubeClient()
	if err != nil {
		log.Printf("no in-cluster config, dashboard disabled, using default settings: %v", err)
		srv.resolver = nsconfig.ResolverFunc(func(ctx context.Context, ns string) (nsconfig.Settings, error) {
			return nsconfig.Settings{Enabled: true}, nil
		})
		rt.resolver = srv.resolver
		rt.admission = newAdmissionServer(srv)
		return rt
	}

	// In-cluster: the shared informer factory backs the settings resolver, the
	// workload inventory (dashboard only) and the dashboard. ORDER IS
	// LOAD-BEARING: the constructors register all their informers eagerly, so
	// factory.Start must come after them — started first, cache sync would
	// hang forever.
	cfg := m.GetConfig()
	factory := informers.NewSharedInformerFactory(client, 30*time.Second)
	rt.factory = factory
	informer := nsconfig.NewInformerResolver(factory)
	rt.informer = informer
	rt.resolver = informer
	srv.resolver = informer
	// DASHBOARD_ENABLED=false skips the inventory (and its seven workload
	// informers) entirely: only the dashboard reads it, and the dashboard
	// server stays nil in this mode. The resolver's namespace informer is
	// unaffected — admission still resolves settings through it.
	if opts.DashboardEnabled {
		rt.inventory = inventory.NewInventory(factory, cfg.ConfigMapName, rt.stats)
	}

	factory.Start(factoryCtx.Done())

	syncCtx, syncCancel := context.WithTimeout(factoryCtx, cacheSyncTimeout)
	defer syncCancel()
	if !informer.WaitForCacheSync(syncCtx.Done()) || (rt.inventory != nil && !rt.inventory.WaitForCacheSync(syncCtx.Done())) {
		log.Printf("warning: informer caches not synced within %s, proceeding fail-open", cacheSyncTimeout)
	}

	// Bundle reader for the dashboard's certificate inspection. Its namespace
	// is deployment-specific (CA_CONFIGMAP_NAMESPACE); without it there is no
	// reader and /api/bundle degrades to a 503.
	var bundleReader *bundle.Reader
	if ns := os.Getenv("CA_CONFIGMAP_NAMESPACE"); ns != "" {
		bundleReader = bundle.NewReader(client, ns, cfg.ConfigMapName, cfg.ConfigMapKey)
	} else {
		log.Println("warning: CA_CONFIGMAP_NAMESPACE unset, bundle reader disabled")
	}

	if opts.DashboardEnabled {
		port := opts.DashboardPort
		if port == "" {
			port = defaultDashboardPort
		}
		// ENGINE_MODE (chart sets webhook|map): what the dashboard reports as
		// the active admission engine on /api/summary, the header badge and
		// the mode banners. The admission listener itself is unaffected.
		engineMode := normalizeEngineMode(envDefault("ENGINE_MODE", "webhook"))
		// Startup discovery check (spec §5.2): map mode on a cluster that does
		// not serve the MutatingAdmissionPolicy API protects nothing — the
		// returned warning lights the persistent red banner instead of the
		// neutral map banner. Webhook mode never consults discovery.
		engineWarning := ""
		if engineMode == "map" {
			engineWarning = mapDiscoveryWarning(client)
		}
		ds := dashboard.New(dashboard.Deps{
			Stats:         rt.stats,
			Resolver:      informer,
			Inventory:     rt.inventory,
			Bundle:        bundleReader,
			Client:        client,
			ReadOnly:      opts.DashboardReadOnly,
			Registry:      rt.registry,
			Engine:        engineMode,
			EngineWarning: engineWarning,
		})
		rt.dashboard = &http.Server{
			Addr:    ":" + port,
			Handler: ds.Handler(),
			// WriteTimeout must stay 0: the write deadline spans the handler
			// lifetime, so any cap severs every SSE stream (/api/events polls
			// each 1s, heartbeats every 15s) mid-flight. JSON routes remain
			// bounded by ReadTimeout plus the request context.
			ReadTimeout:    10 * time.Second,
			WriteTimeout:   0,
			MaxHeaderBytes: 1 << 20,
		}
	}

	rt.admission = newAdmissionServer(srv)
	return rt
}

// newAdmissionServer builds the :8443 TLS admission server (behavior
// unchanged from phase 1 apart from the latency histogram on the handler).
func newAdmissionServer(srv *server) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/", handleRoot)
	mux.HandleFunc("/mutate", srv.handleMutate)
	mux.HandleFunc("/healthz", srv.handleHealthz)

	return &http.Server{
		Addr:           admissionAddr,
		Handler:        mux,
		ReadTimeout:    10 * time.Second,
		WriteTimeout:   10 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}
}

func envDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	raw := os.Getenv(key)
	if raw == "" {
		return def
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		log.Printf("warning: invalid %s %q, using default %v", key, raw, def)
		return def
	}
	return v
}

// normalizeEngineMode maps the two documented ENGINE_MODE values
// (webhook|map, case-insensitive) and falls back to "webhook" with a warning
// on anything else — the dashboard UI branches on "not webhook" to light the
// MAP banners, so a garbage value must not impersonate map mode.
func normalizeEngineMode(raw string) string {
	switch strings.ToLower(raw) {
	case "map":
		return "map"
	case "", "webhook":
		return "webhook"
	default:
		log.Printf("warning: invalid ENGINE_MODE %q, using \"webhook\"", raw)
		return "webhook"
	}
}

// mapAPIGroupVersion is the group/version the GA MutatingAdmissionPolicy API
// serves under (k8s >= 1.36) — what the startup discovery check probes.
const mapAPIGroupVersion = "admissionregistration.k8s.io/v1"

// engineWarningMessage is the compatibility warning for ENGINE_MODE=map on a
// cluster that does not serve the MAP API: nothing protects pods in this
// state, so the dashboard shows it as the persistent red banner (spec §5.2)
// and it is logged at startup. Empty EngineWarning (healthy) never carries it.
const engineWarningMessage = "ENGINE_MODE=map but this cluster does not serve " +
	"admissionregistration.k8s.io/v1 MutatingAdmissionPolicy (k8s < 1.36): " +
	"NO trust-bundle injection is active. Switch to engine.mode=webhook."

// mapDiscoveryWarning probes the cluster's discovery for the MAP API
// group/version once at startup (spec §5.2): an error means the cluster is too
// old for MutatingAdmissionPolicy, so with ENGINE_MODE=map NO trust-bundle
// injection is active — the returned warning drives the dashboard's persistent
// red banner and /api/summary's engineWarning field. Empty string = healthy.
// A nil client (out-of-cluster runs) is healthy by definition: no cluster, no
// map expectation.
func mapDiscoveryWarning(client kubernetes.Interface) string {
	if client == nil {
		return ""
	}
	if _, err := client.Discovery().ServerResourcesForGroupVersion(mapAPIGroupVersion); err != nil {
		log.Printf("ERROR: %s", engineWarningMessage)
		return engineWarningMessage
	}
	return ""
}

func main() {
	log.Println("Starting server ...")

	certFile := envDefault("TLS_CERT_FILE", "./ssl/kubetrust.pem")
	keyFile := envDefault("TLS_KEY_FILE", "./ssl/kubetrust.key")
	log.Printf("Using TLS cert: %s, key: %s", certFile, keyFile)

	rt := buildServer(buildServerOpts{
		DashboardEnabled:  envBool("DASHBOARD_ENABLED", true),
		DashboardPort:     envDefault("DASHBOARD_PORT", defaultDashboardPort),
		DashboardReadOnly: envBool("DASHBOARD_READ_ONLY", false),
		Version:           dashboard.Version,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()

	serveErrs := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Printf("admission server listening on %s (TLS)", rt.admission.Addr)
		serveErrs <- rt.admission.ListenAndServeTLS(certFile, keyFile)
	}()
	if rt.dashboard != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Printf("dashboard server listening on %s", rt.dashboard.Addr)
			serveErrs <- rt.dashboard.ListenAndServe()
		}()
	}

	var serveErr error
	select {
	case serveErr = <-serveErrs: // a server died on its own: shut everything down and exit
	case <-ctx.Done():
	}

	shutdownServers(rt)
	wg.Wait()

	if serveErr != nil {
		log.Fatalf("server error: %v", serveErr)
	}
	log.Println("shutdown complete")
}

// shutdownServers drains the dashboard (3s) then admission (5s), and only
// then stops the shared informer factory via the runtime's stop channel —
// informers outliving the HTTP servers keeps dashboard reads consistent
// while in-flight requests finish.
func shutdownServers(rt *runtime) {
	if rt.dashboard != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := rt.dashboard.Shutdown(ctx); err != nil {
			log.Printf("dashboard shutdown: %v", err)
		}
		cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := rt.admission.Shutdown(ctx); err != nil {
		log.Printf("admission shutdown: %v", err)
	}
	cancel()

	if rt.cancel != nil {
		rt.cancel()
	}
}
