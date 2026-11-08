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
	"time"

	m "github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/mutate"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// server carries the shared dependencies for HTTP handlers.
type server struct {
	stats    *stats.Engine
	resolver nsconfig.Resolver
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
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"request"`
}

func (s *server) handleMutate(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	body, err := io.ReadAll(r.Body)
	defer r.Body.Close()
	if err != nil {
		sendError(err, w)
		return
	}

	// Resolve namespace settings. On resolver failure we fail open with
	// defaults — pod creation must never block on configuration lookup.
	var env envelope
	_ = json.Unmarshal(body, &env)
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
		s.stats.Record(stats.Event{Kind: kind, Name: meta.Name,
			Namespace: meta.Namespace, Decision: "error", Reason: err.Error(),
			DurationMS: time.Since(start).Milliseconds()})
		sendError(err, w)
		return
	}

	s.stats.Record(stats.Event{
		Kind: meta.Kind, Name: meta.Name, Namespace: meta.Namespace,
		Decision: string(decision), DurationMS: time.Since(start).Milliseconds(),
	})

	w.WriteHeader(http.StatusOK)
	w.Write(resp)
}

func sendError(err error, w http.ResponseWriter) {
	log.Println(err)
	w.WriteHeader(http.StatusInternalServerError)
	fmt.Fprintf(w, "%s", err)
}

func newKubeClient() (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(cfg)
}

func main() {
	log.Println("Starting server ...")

	certFile := os.Getenv("TLS_CERT_FILE")
	if certFile == "" {
		certFile = "./ssl/kubetrust.pem"
	}
	keyFile := os.Getenv("TLS_KEY_FILE")
	if keyFile == "" {
		keyFile = "./ssl/kubetrust.key"
	}
	log.Printf("Using TLS cert: %s, key: %s", certFile, keyFile)

	srv := &server{stats: stats.NewEngine(1000)}

	// Namespace settings resolver. Outside a cluster (tests, local runs) the
	// webhook still serves /mutate with default settings.
	if client, err := newKubeClient(); err != nil {
		log.Printf("no in-cluster config, using default settings: %v", err)
		srv.resolver = nsconfig.ResolverFunc(func(ctx context.Context, ns string) (nsconfig.Settings, error) {
			return nsconfig.Settings{Enabled: true}, nil
		})
	} else {
		srv.resolver = nsconfig.NewClientResolver(client, 30*time.Second)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", handleRoot)
	mux.HandleFunc("/mutate", srv.handleMutate)
	mux.HandleFunc("/healthz", srv.handleHealthz)

	s := &http.Server{
		Addr:           ":8443",
		Handler:        mux,
		ReadTimeout:    10 * time.Second,
		WriteTimeout:   10 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}

	log.Fatal(s.ListenAndServeTLS(certFile, keyFile))
}
