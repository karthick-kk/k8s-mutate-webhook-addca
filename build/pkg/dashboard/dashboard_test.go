package dashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/bundle"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/inventory"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
)

type testEnv struct {
	srv *Server
	cl  *fake.Clientset
}

func newTestEnv(t *testing.T, readOnly bool, objs ...runtime.Object) *testEnv {
	t.Helper()
	cl := fake.NewSimpleClientset(objs...)
	factory := informers.NewSharedInformerFactory(cl, 0)
	resolver := nsconfig.NewInformerResolver(factory)
	eng := stats.NewEngine(100)
	inv := inventory.NewInventory(factory, "trust-bundle", eng)
	bundleRdr := bundle.NewReader(cl, "kubetrust-system", "trust-bundle", "trust-bundle.pem")
	// Pre-seed the bundle ConfigMap so /api/bundle works.
	factory.Start(t.Context().Done())
	require.True(t, resolver.WaitForCacheSync(t.Context().Done()))
	require.True(t, inv.WaitForCacheSync(t.Context().Done()))
	// Wire the metrics registry as main will in Task 8: the stats collector
	// registered so /metrics serves kubetrust_admission_total.
	reg := prometheus.NewRegistry()
	reg.MustRegister(eng.NewPromCollector())
	srv := New(Deps{
		Stats: eng, Resolver: resolver, Inventory: inv, Bundle: bundleRdr,
		Client: cl, ReadOnly: readOnly, Registry: reg,
	})
	return &testEnv{srv: srv, cl: cl}
}

func (e *testEnv) get(t *testing.T, path string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	out := map[string]any{}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func TestHealthz(t *testing.T) {
	e := newTestEnv(t, false)
	w, _ := e.get(t, "/healthz")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "ok", w.Body.String())
}

func TestSummaryShape(t *testing.T) {
	e := newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}},
		},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{Name: "ca-certificates", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "trust-bundle"}}}}},
			}}}},
	)
	w, out := e.get(t, "/api/summary")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, float64(1), out["namespacesEnabled"])
	workloads := out["workloads"].(map[string]any)
	assert.Equal(t, float64(1), workloads["protected"])
	assert.Equal(t, "webhook", out["engine"])
}

func TestNamespacesList(t *testing.T) {
	e := newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}},
		},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}},
	)
	w, out := e.get(t, "/api/namespaces")
	require.Equal(t, http.StatusOK, w.Code)
	list := out["namespaces"].([]any)
	require.Len(t, list, 2)
	first := list[0].(map[string]any)
	assert.Equal(t, "dev", first["name"])
	assert.Equal(t, false, first["enabled"])
}

func TestWorkloadsList(t *testing.T) {
	e := newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}},
		},
	)
	w, out := e.get(t, "/api/workloads")
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotNil(t, out["workloads"])
}

func TestBundleNotFound(t *testing.T) {
	e := newTestEnv(t, false) // no ConfigMap
	w, _ := e.get(t, "/api/bundle")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestReadOnlyFlagSurfaces(t *testing.T) {
	e := newTestEnv(t, true)
	_, out := e.get(t, "/api/summary")
	assert.Equal(t, true, out["readOnly"])
}

// do mirrors a curl/port-forward client: no Sec-Fetch-Site, no Origin. Bodies
// declare application/json exactly like the e2e script's PUTs.
func (e *testEnv) do(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	e.srv.Handler().ServeHTTP(w, req)
	return w
}

// writeReq is the raw form of do: tests control every header, which the
// cross-site-write protection tests need (browsers send Sec-Fetch-Site /
// Origin; curl sends neither).
func (e *testEnv) writeReq(t *testing.T, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, req)
	return w
}

func TestEnableDisableNamespace(t *testing.T) {
	e := newTestEnv(t, false, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}})

	w := e.do(t, http.MethodPost, "/api/namespaces/prod/enable", "")
	require.Equal(t, http.StatusOK, w.Code)
	ns, _ := e.cl.CoreV1().Namespaces().Get(t.Context(), "prod", metav1.GetOptions{})
	assert.Equal(t, nsconfig.LabelValueEnabled, ns.Labels[nsconfig.LabelEnabled])

	w = e.do(t, http.MethodPost, "/api/namespaces/prod/disable", "")
	require.Equal(t, http.StatusOK, w.Code)
	ns, _ = e.cl.CoreV1().Namespaces().Get(t.Context(), "prod", metav1.GetOptions{})
	_, has := ns.Labels[nsconfig.LabelEnabled]
	assert.False(t, has, "disable removes the label")
}

func TestEnableMissingNamespace(t *testing.T) {
	e := newTestEnv(t, false)
	w := e.do(t, http.MethodPost, "/api/namespaces/ghost/enable", "")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestPutExclusionsValidates(t *testing.T) {
	e := newTestEnv(t, false, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}})

	w := e.do(t, http.MethodPut, "/api/namespaces/prod/exclusions",
		`{"entries": ["Deployment/payments", "Job/nightly-*"]}`)
	require.Equal(t, http.StatusOK, w.Code)
	ns, _ := e.cl.CoreV1().Namespaces().Get(t.Context(), "prod", metav1.GetOptions{})
	assert.Equal(t, "Deployment/payments,Job/nightly-*",
		ns.Annotations[nsconfig.AnnotExclusions])

	w = e.do(t, http.MethodPut, "/api/namespaces/prod/exclusions", `{"entries": ["Deployment/"]}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, "invalid entry must be rejected before write")

	w = e.do(t, http.MethodPut, "/api/namespaces/prod/exclusions", `{not json`)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestPutMountPathsValidates(t *testing.T) {
	e := newTestEnv(t, false, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}})
	w := e.do(t, http.MethodPut, "/api/namespaces/prod/mount-paths",
		`{"paths": [{"mountPath": "/opt/app/ca.pem", "subPath": "ca-certificates.crt"}]}`)
	require.Equal(t, http.StatusOK, w.Code)
	ns, _ := e.cl.CoreV1().Namespaces().Get(t.Context(), "prod", metav1.GetOptions{})
	assert.Contains(t, ns.Annotations[nsconfig.AnnotMountPaths], "/opt/app/ca.pem")

	w = e.do(t, http.MethodPut, "/api/namespaces/prod/mount-paths", `{"paths": []}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, "empty array is invalid (same rule as the webhook parser)")
}

func TestRestartDeployment(t *testing.T) {
	e := newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Containers: []corev1.Container{{Name: "app", Image: "nginx"}}}}}},
	)
	w := e.do(t, http.MethodPost, "/api/workloads/Deployment/prod/web/restart", "")
	require.Equal(t, http.StatusOK, w.Code)
	d, _ := e.cl.AppsV1().Deployments("prod").Get(t.Context(), "web", metav1.GetOptions{})
	ann := d.Spec.Template.Annotations
	assert.Contains(t, ann, "kubectl.kubernetes.io/restartedAt")

	w = e.do(t, http.MethodPost, "/api/workloads/Job/prod/web/restart", "")
	assert.Equal(t, http.StatusBadRequest, w.Code, "jobs are not restartable per spec §10.2")
}

func TestReadOnlyRejectsWrites(t *testing.T) {
	e := newTestEnv(t, true, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}})
	w := e.do(t, http.MethodPost, "/api/namespaces/prod/enable", "")
	assert.Equal(t, http.StatusForbidden, w.Code)
	w = e.do(t, http.MethodPut, "/api/namespaces/prod/exclusions", `{"entries": []}`)
	assert.Equal(t, http.StatusForbidden, w.Code)
	w = e.do(t, http.MethodPost, "/api/workloads/Deployment/prod/web/restart", "")
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// Spec §12 cross-site-write protection on the two mutate subtrees: browsers
// always send Sec-Fetch-Site and/or Origin on a write, and a cross-site one
// is rejected; same-origin curl/port-forward clients send neither and pass
// unchanged. Requests carrying a body must declare application/json.
func TestCrossSiteWriteProtection(t *testing.T) {
	e := newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod"}},
	)

	// httptest.NewRequest pins Host "example.com"; Origin http://example.com is the same host.
	t.Run("SecFetchSite cross-site 403", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPost, "/api/namespaces/prod/enable", "",
			map[string]string{"Sec-Fetch-Site": "cross-site"})
		require.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), "cross-site write rejected")
	})
	t.Run("SecFetchSite same-site 403", func(t *testing.T) {
		// same-site = sibling-origin tab (attacker controlled subdomain): still rejected.
		w := e.writeReq(t, http.MethodPost, "/api/namespaces/prod/enable", "",
			map[string]string{"Sec-Fetch-Site": "same-site"})
		assert.Equal(t, http.StatusForbidden, w.Code)
	})
	t.Run("SecFetchSite none 403", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPost, "/api/namespaces/prod/enable", "",
			map[string]string{"Sec-Fetch-Site": "none"})
		assert.Equal(t, http.StatusForbidden, w.Code)
	})
	t.Run("SecFetchSite same-origin passes", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPost, "/api/namespaces/prod/enable", "",
			map[string]string{"Sec-Fetch-Site": "same-origin"})
		assert.Equal(t, http.StatusOK, w.Code)
	})
	t.Run("Origin host mismatch 403", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPost, "/api/namespaces/prod/enable", "",
			map[string]string{"Origin": "https://evil.example"})
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), "cross-site write rejected")
	})
	t.Run("Origin null 403", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPost, "/api/namespaces/prod/enable", "",
			map[string]string{"Origin": "null"})
		assert.Equal(t, http.StatusForbidden, w.Code)
	})
	t.Run("Origin same host 200", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPost, "/api/namespaces/prod/enable", "",
			map[string]string{"Origin": "http://example.com"})
		assert.Equal(t, http.StatusOK, w.Code)
	})
	t.Run("no browser headers curl-style 200", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPost, "/api/namespaces/prod/enable", "", nil)
		assert.Equal(t, http.StatusOK, w.Code)
		w = e.writeReq(t, http.MethodPost, "/api/workloads/Deployment/prod/web/restart", "", nil)
		assert.Equal(t, http.StatusOK, w.Code)
	})
	t.Run("body with wrong Content-Type 415", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPut, "/api/namespaces/prod/exclusions",
			`{"entries": []}`, map[string]string{"Content-Type": "text/plain"})
		require.Equal(t, http.StatusUnsupportedMediaType, w.Code)
		assert.Contains(t, w.Body.String(), "Content-Type must be application/json")
	})
	t.Run("body without Content-Type 415", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPut, "/api/namespaces/prod/exclusions", `{"entries": []}`, nil)
		assert.Equal(t, http.StatusUnsupportedMediaType, w.Code)
	})
	t.Run("charset suffix accepted", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPut, "/api/namespaces/prod/exclusions",
			`{"entries": ["Deployment/x"]}`, map[string]string{"Content-Type": "application/json; charset=utf-8"})
		assert.Equal(t, http.StatusOK, w.Code)
	})
	t.Run("protection applies to workload subtree", func(t *testing.T) {
		w := e.writeReq(t, http.MethodPost, "/api/workloads/Deployment/prod/web/restart", "",
			map[string]string{"Origin": "https://evil.example"})
		assert.Equal(t, http.StatusForbidden, w.Code)
	})
	t.Run("reads unaffected", func(t *testing.T) {
		w := e.writeReq(t, http.MethodGet, "/api/summary", "", map[string]string{"Sec-Fetch-Site": "cross-site"})
		assert.Equal(t, http.StatusOK, w.Code)
		w = e.writeReq(t, http.MethodGet, "/api/namespaces", "", map[string]string{"Origin": "https://evil.example"})
		assert.Equal(t, http.StatusOK, w.Code)
	})
}

func TestAuditRecordsActions(t *testing.T) {
	e := newTestEnv(t, false, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}})
	_ = e.do(t, http.MethodPost, "/api/namespaces/prod/enable", "")
	w, out := e.get(t, "/api/audit")
	require.Equal(t, http.StatusOK, w.Code)
	entries := out["entries"].([]any)
	require.Len(t, entries, 1)
	first := entries[0].(map[string]any)
	assert.Equal(t, "namespace.enable", first["action"])
	assert.Equal(t, "prod", first["target"])
}

func TestWriteMethodsEnforced(t *testing.T) {
	e := newTestEnv(t, false, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod"}})
	w := e.do(t, http.MethodGet, "/api/namespaces/prod/enable", "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.Equal(t, http.MethodPost, w.Header().Get("Allow"))
	w = e.do(t, http.MethodPost, "/api/namespaces/prod/exclusions", `{"entries": []}`)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.Equal(t, http.MethodPut, w.Header().Get("Allow"))
	w = e.do(t, http.MethodGet, "/api/workloads/Deployment/prod/web/restart", "")
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.Equal(t, http.MethodPost, w.Header().Get("Allow"))
}

func TestClearExclusionsRemovesAnnotation(t *testing.T) {
	e := newTestEnv(t, false, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
		Annotations: map[string]string{nsconfig.AnnotExclusions: "Deployment/payments"}},
	})
	w := e.do(t, http.MethodPut, "/api/namespaces/prod/exclusions", `{"entries": []}`)
	require.Equal(t, http.StatusOK, w.Code)
	ns, _ := e.cl.CoreV1().Namespaces().Get(t.Context(), "prod", metav1.GetOptions{})
	_, has := ns.Annotations[nsconfig.AnnotExclusions]
	assert.False(t, has, "clearing exclusions removes the annotation, not an empty string")
}

// syncRecorder serializes access to an httptest.ResponseRecorder for the SSE
// test: the handler goroutine writes frames while assert.Eventually polls the
// body from the test goroutine, and ResponseRecorder itself is not
// goroutine-safe.
type syncRecorder struct {
	mu  sync.Mutex
	rec *httptest.ResponseRecorder
}

func (s *syncRecorder) Body() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rec.Body.String()
}

func (s *syncRecorder) Header() http.Header { return s.rec.Header() }

func (s *syncRecorder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rec.Write(p)
}

func (s *syncRecorder) WriteHeader(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rec.WriteHeader(code)
}

func (s *syncRecorder) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rec.Flush()
}

func TestEventsSSEStreams(t *testing.T) {
	e := newTestEnv(t, false)
	e.srv.deps.Stats.Record(stats.Event{Kind: "Pod", Name: "p", Namespace: "prod", Decision: "injected"})

	w := &syncRecorder{rec: httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodGet, "/api/events?since=0", nil)
	ctx, cancel := context.WithCancel(req.Context())
	req = req.WithContext(ctx)
	done := make(chan struct{})
	go func() { e.srv.Handler().ServeHTTP(w, req); close(done) }()

	assert.Eventually(t, func() bool {
		body := w.Body()
		return strings.Contains(body, "data:") && strings.Contains(body, "\"injected\"")
	}, 4*time.Second, 50*time.Millisecond, "SSE must deliver the recorded event within ~1s poll")
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("SSE handler must exit on context cancel")
	}
}

// The runtime must serve SSE streams without severing them (spec §11): a
// non-zero http.Server WriteTimeout spans the handler lifetime and would cut
// every stream off at the deadline. This test drives the real handler behind
// httptest.NewServer — no write deadline — and proves frames keep arriving
// through separate 1s poll ticks for >2.5s of stream life. (The WriteTimeout
// wiring itself is asserted in cmd/main_test.go against buildServer.)
func TestEventsSSEStreamSurvivesMultiplePollTicks(t *testing.T) {
	e := newTestEnv(t, false)
	ts := httptest.NewServer(e.srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events?since=0", nil)
	require.NoError(t, err)

	frames := make(chan string, 16)
	streamErr := make(chan error, 1)
	go func() {
		resp, err := ts.Client().Do(req)
		if err != nil {
			streamErr <- err
			close(frames)
			return
		}
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if line, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				frames <- line
			}
		}
		streamErr <- nil
		close(frames)
	}()

	// Events recorded after connect: each delivery must ride its own 1s poll
	// tick, so two deliveries prove the stream stayed open >2.5s.
	time.Sleep(300 * time.Millisecond)
	e.srv.deps.Stats.Record(stats.Event{Kind: "Pod", Name: "one", Namespace: "prod", Decision: "injected"})
	time.Sleep(1500 * time.Millisecond)
	e.srv.deps.Stats.Record(stats.Event{Kind: "Pod", Name: "two", Namespace: "prod", Decision: "injected"})

	var got []string
	deadline := time.After(4 * time.Second)
collect:
	for {
		select {
		case err := <-streamErr:
			require.NoError(t, err, "stream severed mid-read")
		case f, ok := <-frames:
			if !ok {
				require.GreaterOrEqual(t, len(got), 2, "connection closed before two poll deliveries")
				break collect
			}
			got = append(got, f)
			if len(got) >= 2 {
				break collect
			}
		case <-deadline:
			break collect
		}
	}
	cancel()
	require.GreaterOrEqual(t, len(got), 2, "stream must deliver both post-connect events via separate poll ticks")
	require.Contains(t, got[0], `"one"`)
	require.Contains(t, got[1], `"two"`)
}

func TestMetricsEndpoint(t *testing.T) {
	e := newTestEnv(t, false)
	e.srv.deps.Stats.Record(stats.Event{Kind: "Pod", Namespace: "prod", Decision: "injected"})
	w, _ := e.get(t, "/metrics") // body is text; reuse raw recorder
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "kubetrust_admission_total")
	assert.Contains(t, w.Body.String(), `decision="injected"`)
}

// main passes a nil Bundle when CA_CONFIGMAP_NAMESPACE is unset; /api/bundle
// must degrade to 503 (fail-open read rule), not panic on the nil reader.
func TestBundleReaderNotConfigured(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10)})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/bundle", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "bundle reader not configured")
}
