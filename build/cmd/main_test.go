package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
)

// stubKubeClient swaps the in-cluster client constructor for the duration of
// a test: return an error to force the out-of-cluster path, or a fake
// clientset to exercise the informer wiring without a cluster.
func stubKubeClient(t *testing.T, fn func() (kubernetes.Interface, error)) {
	t.Helper()
	orig := newKubeClient
	newKubeClient = fn
	t.Cleanup(func() { newKubeClient = orig })
}

func TestHandleMutateErrors(t *testing.T) {
	// handleMutate now hangs off server; default settings, empty body still
	// errors on AdmissionReview parse.
	srv := &server{stats: stats.NewEngine(10),
		resolver: nsconfig.ResolverFunc(func(ctx context.Context, ns string) (nsconfig.Settings, error) {
			return nsconfig.Settings{Enabled: true}, nil
		})}
	ts := httptest.NewServer(http.HandlerFunc(srv.handleMutate))
	defer ts.Close()

	// default GET on the handle should throw an error trying to convert from empty JSON
	resp, err := http.Get(ts.URL)
	assert.NoError(t, err)

	body, err := io.ReadAll(resp.Body)
	defer resp.Body.Close()
	assert.NoError(t, err)

	admReview := admissionv1.AdmissionReview{}
	assert.Errorf(t, json.Unmarshal(body, &admReview), "body: %s", string(body))

	assert.Empty(t, admReview.Response)

}

func TestHandleMutateRecordsStats(t *testing.T) {
	eng := stats.NewEngine(10)
	srv := &server{stats: eng, resolver: nsconfig.ResolverFunc(func(ctx context.Context, ns string) (nsconfig.Settings, error) {
		return nsconfig.Settings{Enabled: true}, nil
	})}

	pod := map[string]interface{}{
		"request": map[string]interface{}{
			"uid": "u1", "name": "web", "namespace": "prod",
			"kind": map[string]string{"kind": "Pod"},
			"object": map[string]interface{}{
				"metadata": map[string]interface{}{"name": "web"},
				"spec":     map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": "a"}}},
			},
			"operation": "CREATE",
		},
	}
	body, _ := json.Marshal(pod)
	w := httptest.NewRecorder()
	srv.handleMutate(w, httptest.NewRequest("POST", "/mutate", bytes.NewReader(body)))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, uint64(1), eng.Total())
}

// Spec §7: a panic anywhere in the admission path must record an error event
// and answer allow-unmodified (HTTP 200), never fail the admission request.
func TestHandleMutateRecoversFromPanic(t *testing.T) {
	eng := stats.NewEngine(10)
	srv := &server{stats: eng,
		resolver: nsconfig.ResolverFunc(func(ctx context.Context, ns string) (nsconfig.Settings, error) {
			panic("boom")
		})}

	pod := map[string]interface{}{
		"request": map[string]interface{}{
			"uid": "u-panic", "name": "web", "namespace": "prod",
			"kind": map[string]string{"kind": "Pod"},
		},
	}
	body, _ := json.Marshal(pod)
	w := httptest.NewRecorder()
	srv.handleMutate(w, httptest.NewRequest("POST", "/mutate", bytes.NewReader(body)))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var ar admissionv1.AdmissionReview
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &ar))
	require.NotNil(t, ar.Response)
	assert.True(t, ar.Response.Allowed)
	assert.Nil(t, ar.Response.Patch, "panic path must allow unmodified")
	assert.Equal(t, types.UID("u-panic"), ar.Response.UID)

	require.Equal(t, uint64(1), eng.Total())
	evs := eng.Recent(0, 1)
	require.Len(t, evs, 1)
	assert.Equal(t, "error", evs[0].Decision)
	assert.Contains(t, evs[0].Reason, "boom")
	assert.Equal(t, "Pod", evs[0].Kind)
	assert.Equal(t, "web", evs[0].Name)
	assert.Equal(t, "prod", evs[0].Namespace)
}

// No admission UID in the envelope: the panic path still answers 200, with an
// empty body (there is no request to correlate a response with).
func TestHandleMutatePanicWithoutUID(t *testing.T) {
	srv := &server{stats: stats.NewEngine(10),
		resolver: nsconfig.ResolverFunc(func(ctx context.Context, ns string) (nsconfig.Settings, error) {
			panic("boom")
		})}
	w := httptest.NewRecorder()
	srv.handleMutate(w, httptest.NewRequest("POST", "/mutate", bytes.NewReader([]byte("{}"))))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, w.Body.String())
}

func TestHealthz(t *testing.T) {
	srv := &server{}
	w := httptest.NewRecorder()
	srv.handleHealthz(w, httptest.NewRequest("GET", "/healthz", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "ok", w.Body.String())
}

// Out-of-cluster (no KUBECONFIG, no in-cluster env): dashboard must not
// start, admission must still serve.
func TestDashboardWiringDisabledWithoutCluster(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		return nil, rest.ErrNotInCluster
	})

	srv := buildServer(buildServerOpts{DashboardEnabled: true})
	assert.Nil(t, srv.dashboard, "no in-cluster config → dashboard disabled")
	assert.NotNil(t, srv.stats, "stats engine must always exist")
	assert.NotNil(t, srv.resolver, "resolver must fall back to the static one")
	assert.NotNil(t, srv.admission, "admission server must still be wired")
	assert.Nil(t, srv.factory, "no informer factory without a cluster")
	assert.Nil(t, srv.inventory, "no inventory without a cluster")
}

// In-cluster: the shared informer factory backs the resolver, inventory and
// dashboard deps. The seeded namespace surfacing on /api/namespaces proves
// the load-bearing ordering (constructors before factory.Start) end to end —
// with the wrong order cache sync never completes and the list stays empty.
func TestBuildServerInClusterWiring(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled},
		}}
		return fake.NewSimpleClientset(ns), nil
	})

	rt := buildServer(buildServerOpts{DashboardEnabled: true})
	require.NotNil(t, rt.dashboard, "in-cluster → dashboard wired")
	require.NotNil(t, rt.factory)
	require.NotNil(t, rt.inventory)
	require.IsType(t, &nsconfig.InformerResolver{}, rt.resolver)
	defer rt.cancel() // stop informer goroutines

	require.Eventually(t, func() bool {
		w := httptest.NewRecorder()
		rt.dashboard.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/namespaces", nil))
		if w.Code != http.StatusOK {
			return false
		}
		var body struct {
			Namespaces []struct {
				Name    string `json:"name"`
				Enabled bool   `json:"enabled"`
			} `json:"namespaces"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			return false
		}
		for _, e := range body.Namespaces {
			if e.Name == "prod" && e.Enabled {
				return true
			}
		}
		return false
	}, 10*time.Second, 50*time.Millisecond, "dashboard must serve the seeded namespace once informers sync")
}

// The dashboard http.Server must have WriteTimeout 0 (spec §11): the write
// deadline spans the handler lifetime, so any non-zero cap severs every SSE
// stream (/api/events polls each 1s, heartbeats every 15s) mid-flight. The
// admission server keeps its 10s deadline — admission responses are a single
// write, bounded by the request body.
func TestDashboardServerHasNoWriteTimeout(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		return fake.NewSimpleClientset(), nil
	})

	rt := buildServer(buildServerOpts{DashboardEnabled: true})
	require.NotNil(t, rt.dashboard)
	defer rt.cancel() // stop informer goroutines

	assert.Zero(t, rt.dashboard.WriteTimeout, "SSE streams must not be severed by a write deadline")
	assert.Equal(t, 10*time.Second, rt.dashboard.ReadTimeout, "reads stay bounded")
	assert.Equal(t, 10*time.Second, rt.admission.WriteTimeout, "admission server keeps its 10s write deadline")
}

// In-cluster with the dashboard opted out (chart off-mode): no inventory and
// no dashboard server, but the factory's namespace informer keeps backing the
// admission resolver — the fail-open admission path must be unaffected.
func TestBuildServerDashboardOptOutSkipsInventory(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		return fake.NewSimpleClientset(), nil
	})

	rt := buildServer(buildServerOpts{DashboardEnabled: false})
	defer rt.cancel() // stop informer goroutines

	assert.Nil(t, rt.dashboard, "dashboard opted out → no dashboard server")
	assert.Nil(t, rt.inventory, "inventory (and its workload informers) skipped when dashboard is off")
	assert.NotNil(t, rt.factory, "factory still runs the resolver's namespace informer")
	require.IsType(t, &nsconfig.InformerResolver{}, rt.resolver, "admission resolver unaffected")
	assert.NotNil(t, rt.admission, "admission server still wired")
}

// buildServer always wires the metrics registry: the stats decision collector,
// the go runtime collector and the admission-latency histogram. Both custom
// collectors are live — they only emit series once data exists, so the test
// records an event and an observation before gathering.
func TestBuildServerRegistersMetrics(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		return nil, rest.ErrNotInCluster
	})

	rt := buildServer(buildServerOpts{DashboardEnabled: true})
	rt.stats.Record(stats.Event{Kind: "Pod", Namespace: "prod", Decision: "injected"})
	rt.hist.WithLabelValues("Pod").Observe(0.001)

	mfs, err := rt.registry.Gather()
	require.NoError(t, err)
	names := map[string]bool{}
	for _, mf := range mfs {
		names[mf.GetName()] = true
	}
	assert.True(t, names["kubetrust_admission_total"], "stats collector registered")
	assert.True(t, names["kubetrust_admission_duration_seconds"], "admission latency histogram registered")
	assert.True(t, names["go_goroutines"], "go collector registered")
}

// The mutate path observes the admission-latency histogram with the request's
// kind label on both the success and the error branch.
func TestMutateObservesDurationHistogram(t *testing.T) {
	hist := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "kubetrust_admission_duration_seconds",
		Help:    "Admission mutation latency in seconds, by workload kind.",
		Buckets: prometheus.ExponentialBuckets(0.001, 2, 10),
	}, []string{"kind"})
	reg := prometheus.NewRegistry()
	reg.MustRegister(hist)

	srv := &server{stats: stats.NewEngine(10), hist: hist,
		resolver: nsconfig.ResolverFunc(func(ctx context.Context, ns string) (nsconfig.Settings, error) {
			return nsconfig.Settings{Enabled: true}, nil
		})}

	pod := map[string]interface{}{
		"request": map[string]interface{}{
			"uid": "u1", "name": "web", "namespace": "prod",
			"kind": map[string]string{"kind": "Pod"},
			"object": map[string]interface{}{
				"metadata": map[string]interface{}{"name": "web"},
				"spec":     map[string]interface{}{"containers": []interface{}{map[string]interface{}{"name": "a"}}},
			},
			"operation": "CREATE",
		},
	}
	body, _ := json.Marshal(pod)
	w := httptest.NewRecorder()
	srv.handleMutate(w, httptest.NewRequest("POST", "/mutate", bytes.NewReader(body)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Malformed body: the error branch must observe too (envelope kind fallback).
	wErr := httptest.NewRecorder()
	srv.handleMutate(wErr, httptest.NewRequest("POST", "/mutate", bytes.NewReader([]byte("not-json"))))
	require.Equal(t, http.StatusInternalServerError, wErr.Code)

	samples := map[string]uint64{}
	mfs, err := reg.Gather()
	require.NoError(t, err)
	for _, mf := range mfs {
		if mf.GetName() != "kubetrust_admission_duration_seconds" {
			continue
		}
		for _, m := range mf.GetMetric() {
			kind := ""
			for _, l := range m.GetLabel() {
				if l.GetName() == "kind" {
					kind = l.GetValue()
				}
			}
			samples[kind] = m.GetHistogram().GetSampleCount()
		}
	}
	assert.Equal(t, uint64(1), samples["Pod"], "success path observed with kind=Pod")
	assert.Equal(t, uint64(1), samples[""], "error path observed with envelope kind fallback")
}

// --- Phase 5: ENGINE_MODE → dashboard engine reporting ---

// TestBuildServerEngineModeFromEnv: buildServer reads ENGINE_MODE and threads
// it into the dashboard, so /api/summary reports the engine the chart installed
// (map mode) end to end.
func TestBuildServerEngineModeFromEnv(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		return fake.NewSimpleClientset(), nil
	})
	t.Setenv("ENGINE_MODE", "map")

	rt := buildServer(buildServerOpts{DashboardEnabled: true})
	require.NotNil(t, rt.dashboard)
	defer rt.cancel() // stop informer goroutines

	w := httptest.NewRecorder()
	rt.dashboard.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "map", body["engine"])
}

// Without ENGINE_MODE (or with an empty one) the dashboard reports the
// webhook default.
func TestBuildServerEngineModeDefault(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		return fake.NewSimpleClientset(), nil
	})
	t.Setenv("ENGINE_MODE", "")

	rt := buildServer(buildServerOpts{DashboardEnabled: true})
	require.NotNil(t, rt.dashboard)
	defer rt.cancel() // stop informer goroutines

	w := httptest.NewRecorder()
	rt.dashboard.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "webhook", body["engine"])
}

// normalizeEngineMode maps the two documented values (case-insensitive) and
// falls back to webhook with a warning on anything else — the UI branches on
// "not webhook", so a garbage value must not light the MAP banners.
func TestNormalizeEngineMode(t *testing.T) {
	assert.Equal(t, "webhook", normalizeEngineMode("webhook"))
	assert.Equal(t, "webhook", normalizeEngineMode("Webhook"))
	assert.Equal(t, "map", normalizeEngineMode("map"))
	assert.Equal(t, "map", normalizeEngineMode("MAP"))
	assert.Equal(t, "webhook", normalizeEngineMode(""))
	assert.Equal(t, "webhook", normalizeEngineMode("banana"))
}

// --- Phase 5 final review: startup MAP discovery check (red banner, spec §5.2) ---

// healthyMAPClient returns a fake clientset whose discovery serves the GA
// MutatingAdmissionPolicy group/version — the "cluster is new enough" case.
func healthyMAPClient() *fake.Clientset {
	cs := fake.NewSimpleClientset()
	cs.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{
		GroupVersion: "admissionregistration.k8s.io/v1",
		APIResources: []metav1.APIResource{{Name: "mutatingadmissionpolicies"}},
	}}
	return cs
}

// TestMapDiscoveryWarning: the startup check returns the red-banner warning
// exactly when discovery cannot serve admissionregistration.k8s.io/v1 — a
// fake clientset's discovery has no resource lists by default, which is the
// "k8s < 1.36" case. A MAP-capable discovery (or a nil client — no cluster,
// no expectation) is healthy and returns no warning.
func TestMapDiscoveryWarning(t *testing.T) {
	warn := mapDiscoveryWarning(fake.NewSimpleClientset())
	assert.Equal(t, engineWarningMessage, warn)
	assert.Contains(t, warn, "does not serve admissionregistration.k8s.io/v1")

	assert.Empty(t, mapDiscoveryWarning(healthyMAPClient()),
		"cluster serving the MAP API must stay warning-free")
	assert.Empty(t, mapDiscoveryWarning(nil),
		"out-of-cluster (nil client) must stay warning-free")
}

// TestBuildServerMapEngineWarning: ENGINE_MODE=map on a cluster whose
// discovery lacks the MAP API → the startup check surfaces end to end as the
// additive engineWarning field on /api/summary.
func TestBuildServerMapEngineWarning(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		return fake.NewSimpleClientset(), nil // discovery: no MAP group/version
	})
	t.Setenv("ENGINE_MODE", "map")

	rt := buildServer(buildServerOpts{DashboardEnabled: true})
	require.NotNil(t, rt.dashboard)
	defer rt.cancel() // stop informer goroutines

	w := httptest.NewRecorder()
	rt.dashboard.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Contains(t, body["engineWarning"], "does not serve admissionregistration.k8s.io/v1")
}

// TestBuildServerMapEngineHealthyNoWarning: ENGINE_MODE=map on a MAP-capable
// cluster (discovery serves the group/version) → no engineWarning key.
func TestBuildServerMapEngineHealthyNoWarning(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		return healthyMAPClient(), nil
	})
	t.Setenv("ENGINE_MODE", "map")

	rt := buildServer(buildServerOpts{DashboardEnabled: true})
	require.NotNil(t, rt.dashboard)
	defer rt.cancel() // stop informer goroutines

	w := httptest.NewRecorder()
	rt.dashboard.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	_, ok := body["engineWarning"]
	assert.False(t, ok, "healthy MAP cluster must not carry an engineWarning")
}

// TestBuildServerWebhookModeSkipsDiscovery: webhook mode never consults
// discovery — the fake's discovery would fail the check if it ran, so an
// absent engineWarning key proves the check is map-mode-only.
func TestBuildServerWebhookModeSkipsDiscovery(t *testing.T) {
	stubKubeClient(t, func() (kubernetes.Interface, error) {
		return fake.NewSimpleClientset(), nil
	})
	t.Setenv("ENGINE_MODE", "webhook")

	rt := buildServer(buildServerOpts{DashboardEnabled: true})
	require.NotNil(t, rt.dashboard)
	defer rt.cancel() // stop informer goroutines

	w := httptest.NewRecorder()
	rt.dashboard.Handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	_, ok := body["engineWarning"]
	assert.False(t, ok, "webhook mode must not run the MAP discovery check")
}
