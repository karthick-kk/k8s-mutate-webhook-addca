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
	admissionv1 "k8s.io/api/admission/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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
			s.stats.Record(stats.Event{
				Kind: env.Request.Kind.Kind, Name: env.Request.Name, Namespace: env.Request.Namespace,
				Decision: "error", Reason: fmt.Sprintf("panic: %v", rec),
				DurationMS: time.Since(start).Milliseconds(),
			})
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
		s.stats.Record(stats.Event{Kind: kind, Name: name, Namespace: ns,
			Decision: "error", Reason: err.Error(),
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
