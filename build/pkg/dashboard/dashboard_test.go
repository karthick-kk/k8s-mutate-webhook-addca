package dashboard

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/bundle"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/dashboard/web"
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

// trustBundlePodSpec is a pod spec carrying the injected CA volume; inventory
// classifies workloads with it as Protected, without it as Missing.
func trustBundlePodSpec() corev1.PodSpec {
	return corev1.PodSpec{Volumes: []corev1.Volume{{Name: "ca-certificates",
		VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: "trust-bundle"}}}}}}
}

// listWorkloads issues GET /api/workloads<query> and decodes the typed
// snapshot. It fails the test on any non-200: the filter contract answers
// invalid values with an empty result set, never an error status (spec §11).
func listWorkloads(t *testing.T, e *testEnv, query string) []inventory.Workload {
	t.Helper()
	w := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/workloads"+query, nil))
	require.Equal(t, http.StatusOK, w.Code, "query %q must never be an error status", query)
	var out struct {
		Workloads []inventory.Workload `json:"workloads"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), "body: %s", w.Body.String())
	return out.Workloads
}

// TestWorkloadsFilters covers the /api/workloads query matrix (spec §11):
// kind/namespace/status are case-insensitive exact matches, q is a
// case-insensitive name substring, filters AND together, no params returns
// everything, and an unknown status value yields an empty result set (still
// HTTP 200) because the UI sends chip states freely. Expected names follow
// the inventory order (namespace, kind, name).
func TestWorkloadsFilters(t *testing.T) {
	e := newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
			Labels:      map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled},
			Annotations: map[string]string{nsconfig.AnnotExclusions: "DaemonSet/agent"}}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "staging",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}}},
		// prod: protected Deployment "web", missing Job "sync", excluded DaemonSet "agent"
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "sync", Namespace: "prod"},
			Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{}}}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "prod"},
			Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
		// staging: missing Deployment "web2"
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web2", Namespace: "staging"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{}}}},
	)

	names := func(query string) []string {
		t.Helper()
		wls := listWorkloads(t, e, query)
		out := make([]string, 0, len(wls))
		for _, wl := range wls {
			out = append(out, wl.Name)
		}
		return out
	}

	cases := []struct {
		query string
		want  []string
	}{
		{"", []string{"agent", "web", "sync", "web2"}},           // no params → all
		{"?kind=Deployment", []string{"web", "web2"}},            // exact match
		{"?kind=deployment", []string{"web", "web2"}},            // case-insensitive
		{"?kind=JOB", []string{"sync"}},                          // case-insensitive
		{"?kind=StatefulSet", []string{}},                        // exact, no match
		{"?namespace=staging", []string{"web2"}},                 // exact match
		{"?namespace=STAGING", []string{"web2"}},                 // case-insensitive
		{"?namespace=ghost", []string{}},                         // no match
		{"?status=Missing", []string{"sync", "web2"}},            // exact match
		{"?status=missing", []string{"sync", "web2"}},            // case-insensitive
		{"?status=Protected", []string{"web"}},                   // exact match
		{"?status=Excluded", []string{"agent"}},                  // exact match
		{"?status=Bogus", []string{}},                            // invalid → empty set, not 400
		{"?q=eb", []string{"web", "web2"}},                       // substring
		{"?q=SYNC", []string{"sync"}},                            // case-insensitive substring
		{"?q=zzz", []string{}},                                   // substring, no match
		{"?kind=deployment&namespace=staging", []string{"web2"}}, // AND semantics
		{"?kind=job&status=missing", []string{"sync"}},           // AND semantics
		{"?kind=deployment&q=2", []string{"web2"}},               // AND with q
		{"?status=protected&namespace=staging", []string{}},      // AND, no match
	}
	for _, tc := range cases {
		t.Run("query="+tc.query, func(t *testing.T) {
			assert.Equal(t, tc.want, names(tc.query))
		})
	}

	// An empty result set serializes as [] (not null): filtering runs before
	// the empty-array normalization so clients iterate unconditionally.
	require.NotNil(t, listWorkloads(t, e, "?status=Bogus"), "invalid status must yield [] not null")
	require.NotNil(t, listWorkloads(t, e, "?q=zzz"), "no-match q must yield [] not null")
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

// getRaw fetches a path without JSON decoding, for HTML and static-asset
// assertions.
func (e *testEnv) getRaw(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

// TestIndexServesShell is the render smoke test for the Portainer-style shell
// (spec §10.1): sidebar with 7 nav links, theme toggle, engine badge + version,
// JSON content-type header for htmx writes, theme persistence script.
func TestIndexServesShell(t *testing.T) {
	e := newTestEnv(t, false)
	w := e.getRaw(t, "/")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	body := w.Body.String()

	// Sidebar: exactly 7 nav items, one per phase page (spec §10.2).
	assert.Equal(t, 7, strings.Count(body, `class="nav-item`), "sidebar must render 7 nav links")
	for _, page := range []string{"overview", "namespaces", "workloads", "bundle", "events", "audit", "settings"} {
		assert.Contains(t, body, `href="/?page=`+page+`"`, "missing nav link for %s", page)
	}
	assert.Contains(t, body, `aria-current="page"`, "default page must be highlighted as active")

	// Header: theme toggle (aria-pressed) + persisted theme script.
	assert.Contains(t, body, `id="theme-toggle"`)
	assert.Contains(t, body, `aria-pressed=`)
	assert.Contains(t, body, "kubetrust-theme", "localStorage theme persistence key")

	// Sidebar footer: engine badge + pinned version.
	assert.Contains(t, body, `class="engine-badge">webhook</span>`)
	assert.Contains(t, body, `class="sidebar-version num"`, "version pinned at sidebar bottom")

	// htmx writes must declare application/json (cross-site guard + PUTs).
	assert.Contains(t, body, `hx-headers='{"Content-Type": "application/json"}'`)

	// Vendored assets referenced by the shell.
	assert.Contains(t, body, `/static/htmx.min.js`)
	assert.Contains(t, body, `/static/ext/sse.js`)
	assert.Contains(t, body, `/static/tokens.css`)
	assert.Contains(t, body, `/static/base.css`)
}

// TestIndexPageSelect verifies ?page=<name> selects the content page with
// Overview as default, unknown names 404, and the active highlight follows.
func TestIndexPageSelect(t *testing.T) {
	e := newTestEnv(t, false)

	w := e.getRaw(t, "/")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "Overview", "no ?page must default to Overview")

	w = e.getRaw(t, "/?page=workloads")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "Workloads", "page title must follow ?page")
	assert.Regexp(t, `href="/\?page=workloads"[^>]*aria-current="page"`, body,
		"selected page must be the active nav item")
	assert.NotRegexp(t, `href="/\?page=overview"[^>]*aria-current="page"`, body,
		"non-selected pages must not be active")

	w = e.getRaw(t, "/?page=bogus")
	assert.Equal(t, http.StatusNotFound, w.Code)

	w = e.getRaw(t, "/nope")
	assert.Equal(t, http.StatusNotFound, w.Code, "non-root paths must 404, not render the shell")
}

// TestStaticAssetsServed verifies the embedded /static/ tree: vendored
// libraries, design tokens, base styles and the icon sprite all 200 with
// content; unknown assets 404.
func TestStaticAssetsServed(t *testing.T) {
	e := newTestEnv(t, false)
	for _, path := range []string{
		"/static/htmx.min.js",
		"/static/ext/sse.js",
		"/static/uplot.iife.min.js",
		"/static/uplot.min.css",
		"/static/tokens.css",
		"/static/base.css",
		"/static/icons/icons.svg",
		"/static/js/dash.js",
		"/static/js/overview.js",
		"/static/js/namespaces.js",
		"/static/js/workloads.js",
		"/static/js/events.js",
		"/static/js/settings.js",
	} {
		w := e.getRaw(t, path)
		require.Equal(t, http.StatusOK, w.Code, "%s must be served", path)
		assert.NotEmpty(t, w.Body.Bytes(), "%s must not be empty", path)
	}
	assert.Contains(t, e.getRaw(t, "/static/htmx.min.js").Body.String(), "htmx")
	assert.Contains(t, e.getRaw(t, "/static/icons/icons.svg").Body.String(), "i-dashboard")

	w := e.getRaw(t, "/static/no-such-asset.js")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// The shell must render even with zero collaborators configured (cold start):
// template data derives from server fields, never from a nil dereference.
func TestIndexShellWithoutDeps(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10)})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 7, strings.Count(w.Body.String(), `class="nav-item`))
}

// --- Task 3: overview page + summary fragment ---

// overviewEnv seeds one enabled namespace "prod" with a protected Deployment,
// a missing Job, and two recorded admission decisions (one injected, one
// error) — the full overview data set for fragment/page render tests.
func overviewEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}},
		},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "sync", Namespace: "prod"},
			Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{}}}},
	)
	e.srv.deps.Stats.Record(stats.Event{Kind: "Pod", Namespace: "prod", Decision: "injected"})
	e.srv.deps.Stats.Record(stats.Event{Kind: "Pod", Namespace: "prod", Decision: "error"})
	return e
}

// TestSummaryFragmentRenders covers GET /ui/fragments/summary (task brief
// step 1): the stat-cards row + webhook health card partial, server-computed
// from the same deps as /api/summary. The response is exactly the content
// swapped into #summary-region — the hx-get/hx-trigger poll wiring lives on
// the region div the page renders (asserted in TestOverviewPageRenders) — so
// swapped content never nests a duplicate polling element.
func TestSummaryFragmentRenders(t *testing.T) {
	e := overviewEnv(t)
	w := e.getRaw(t, "/ui/fragments/summary")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()

	// Swapped content only: no region wrapper (would duplicate the ID + poller).
	assert.NotContains(t, body, `id="summary-region"`)
	assert.NotContains(t, body, `hx-get=`)

	// Six stat cards with server-computed values (1 enabled namespace, 1
	// protected workload, 1 missing, drift 0 → plain number).
	assert.Contains(t, body, `data-stat="namespaces-enabled">1</div>`)
	assert.Contains(t, body, `data-stat="workloads-protected">1</div>`)
	assert.Contains(t, body, `data-stat="pods-drift"><a href="/?page=workloads&amp;status=Missing">0</a></div>`)
	for _, label := range []string{
		"Namespaces enabled", "Workloads protected", "Pods protected",
		"Pods in drift", "Excluded workloads", "Injections (24 h)",
	} {
		assert.Contains(t, body, label, "stat card %q missing", label)
	}

	// Webhook health card: totals, one row per Kind/decision counter with its
	// reserved semantic chip, and the error chip (1 recorded error).
	assert.Contains(t, body, "Webhook health")
	assert.Equal(t, 2, strings.Count(body, `<td>Pod</td>`), "one row per Pod/decision counter")
	assert.Contains(t, body, `<span class="chip chip-danger">error</span>`)
	assert.Contains(t, body, `<span class="chip chip-success">injected</span>`)
	assert.Contains(t, body, `<span class="chip chip-danger">1 errors</span>`)

	// No engine banner while the engine is webhook.
	assert.NotContains(t, body, "engine — admission stats unavailable")
}

// The fragment must render on a cold start too (nil inventory/resolver): the
// snapshot degrades to zero values instead of panicking (fail-open read rule).
func TestSummaryFragmentWithoutDeps(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10)})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/fragments/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "Namespaces enabled")
	assert.Contains(t, w.Body.String(), "No admission decisions recorded yet")
}

// TestSummaryFragmentEngineBanner covers the defensive MAP path (task brief:
// engine != webhook → banner, no health card). The backend currently always
// sends engine=webhook, so the template is exercised directly with a MAP
// snapshot.
func TestSummaryFragmentEngineBanner(t *testing.T) {
	tpl, ok := web.Page("overview")
	require.True(t, ok, "overview template set must exist")
	data := &summaryFragmentData{View: summaryView{Engine: "MAP", Version: "dev"}}
	var buf bytes.Buffer
	require.NoError(t, tpl.ExecuteTemplate(&buf, "summary-cards", data))
	body := buf.String()

	assert.Contains(t, body, "MAP engine — admission stats unavailable")
	assert.Contains(t, body, `role="status"`, "banner is announced as a status region")
	assert.NotContains(t, body, "Webhook health")
	// Stat cards still render in MAP mode.
	assert.Contains(t, body, "Namespaces enabled")
}

// TestOverviewPageRenders covers GET /?page=overview (task brief step 2-3):
// the page inlines the cards region server-side, wires the sparkline region
// with its screen-reader data table, the bundle chip skeleton, the live mini
// feed (SSE ext, aria-live) and the page script. Later tasks' pages render
// from their own template sets (verified in their own tests).
func TestOverviewPageRenders(t *testing.T) {
	e := overviewEnv(t)
	w := e.getRaw(t, "/?page=overview")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()

	// Cards region inlined with real data at first paint (no skeleton flash).
	assert.Contains(t, body, `id="summary-region"`)
	assert.Contains(t, body, `hx-get="/ui/fragments/summary"`)
	assert.Contains(t, body, `hx-trigger="every 5s"`)
	assert.Contains(t, body, `data-stat="workloads-protected">1</div>`)

	// Sparkline: fixed-height region, sr-only data-table fallback, page script.
	assert.Contains(t, body, `id="sparkline"`)
	assert.Contains(t, body, `id="spark-data"`)
	assert.Contains(t, body, `<script src="/static/js/overview.js" defer></script>`)

	// Bundle chip: skeleton placeholder until the client fetch resolves. It is
	// a named live region (role=status) so the loading label is announced and
	// the resolved severity chip replaces it (task 7 a11y pass).
	assert.Contains(t, body, `<span class="skeleton chip-skeleton" id="bundle-chip" role="status" aria-busy="true"`)
	assert.Contains(t, body, "Trust bundle")

	// Mini live feed: SSE connection on the pinned events endpoint, polite
	// live region, and the sse:admission trigger sink for the JS renderer.
	assert.Contains(t, body, `sse-connect="/api/events"`)
	assert.Contains(t, body, `aria-live="polite"`)
	assert.Contains(t, body, `hx-trigger="sse:admission"`)
	assert.Contains(t, body, `id="feed-status"`)

	// Drift card links to the Workloads page filtered by status=Missing.
	assert.Contains(t, body, `href="/?page=workloads&amp;status=Missing"`)

	// The placeholder content is replaced by the real overview page.
	assert.NotContains(t, body, "UI pages arrive in later tasks.")

	// Task 6: the bundle page renders its own content — here the empty state,
	// since overviewEnv seeds no bundle ConfigMap (never the shell placeholder
	// now that every nav page has a template).
	w = e.getRaw(t, "/?page=bundle")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "empty-state")
	assert.NotContains(t, w.Body.String(), "UI pages arrive in later tasks.")
}

// --- Task 4: namespaces page, row toggle + drawer fragments ---

// nsEnv seeds the namespaces data set: "prod" (enabled, exclusions +
// mount-path override, one protected / one missing / two excluded workloads)
// and "dev" (disabled, no annotations) — the row/drawer render fixtures.
func nsEnv(t *testing.T) *testEnv {
	t.Helper()
	e := newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:   "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled},
			Annotations: map[string]string{
				nsconfig.AnnotExclusions: "Deployment/legacy,Job/sync-*",
				nsconfig.AnnotMountPaths: `[{"mountPath":"/etc/ssl/certs/trust-bundle.pem","subPath":"trust-bundle.pem"}]`,
			},
		}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "legacy", Namespace: "prod"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "loader", Namespace: "prod"},
			Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{}}}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "sync-job", Namespace: "prod"},
			Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
	)
	return e
}

// TestNamespacesPayloadSettings covers the settings half of the /api/namespaces
// payload (spec §11 "list + settings + counts"): exclusion entries as
// Kind/name strings, parsed mount paths with their JSON names, and the
// mount-override indicator. Lists serialize as [] even when empty.
func TestNamespacesPayloadSettings(t *testing.T) {
	e := nsEnv(t)
	w, out := e.get(t, "/api/namespaces")
	require.Equal(t, http.StatusOK, w.Code)
	list := out["namespaces"].([]any)
	require.Len(t, list, 2)

	byName := map[string]map[string]any{}
	for _, raw := range list {
		row := raw.(map[string]any)
		byName[row["name"].(string)] = row
	}

	prod := byName["prod"]
	assert.Equal(t, true, prod["enabled"])
	assert.Equal(t, []any{"Deployment/legacy", "Job/sync-*"}, prod["exclusions"])
	paths := prod["mountPaths"].([]any)
	require.Len(t, paths, 1)
	mp := paths[0].(map[string]any)
	assert.Equal(t, "/etc/ssl/certs/trust-bundle.pem", mp["mountPath"])
	assert.Equal(t, "trust-bundle.pem", mp["subPath"])
	assert.Equal(t, true, prod["mountOverride"])
	// Workload counts (existing contract, untouched).
	assert.Equal(t, float64(1), prod["protected"])
	assert.Equal(t, float64(1), prod["missing"])
	assert.Equal(t, float64(2), prod["excluded"])

	dev := byName["dev"]
	assert.Equal(t, false, dev["enabled"])
	assert.Equal(t, []any{}, dev["exclusions"], "no exclusions must serialize as [] not null")
	assert.Equal(t, []any{}, dev["mountPaths"])
	assert.Equal(t, false, dev["mountOverride"])
}

// TestNsRowsFragmentRenders covers GET /ui/fragments/namespaces/rows: one row
// per namespace (sorted), status chips with text labels, counts, mount-override
// indicator, row toggle (confirm on the destructive disable direction only) and
// the drawer-open action. Swapped content only — no tbody wrapper.
func TestNsRowsFragmentRenders(t *testing.T) {
	e := nsEnv(t)
	w := e.getRaw(t, "/ui/fragments/namespaces/rows")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()

	// Swapped content only: the tbody (and its poll wiring) stays on the page.
	assert.NotContains(t, body, `id="ns-rows"`)
	assert.NotContains(t, body, `hx-get="/ui/fragments/namespaces/rows"`)

	// dev row (sorted first): disabled chip, switch off, no confirm (enable is
	// not destructive), no mount override.
	assert.Contains(t, body, `<tr id="ns-row-dev" class="ns-row" data-ns-name="dev" data-ns-enabled="false">`)
	assert.Regexp(t, `aria-checked="false"[^>]*hx-post="/ui/fragments/namespaces/dev/toggle"`, body,
		"dev toggle must be an unchecked switch targeting its row")
	assert.NotRegexp(t, `hx-confirm[^>]*namespaces/dev/toggle`, body, "enable direction must not confirm")

	// prod row: enabled chip, switch on, destructive disable confirm naming the
	// affected protected workloads (1 protected Deployment "web").
	assert.Contains(t, body, `<tr id="ns-row-prod" class="ns-row" data-ns-name="prod" data-ns-enabled="true">`)
	assert.Regexp(t, `aria-checked="true"[^>]*hx-post="/ui/fragments/namespaces/prod/toggle"`, body)
	assert.Contains(t, body, `hx-confirm="Disable injection for prod? 1 protected workload will stop receiving the trust bundle on next rollout."`)
	assert.Contains(t, body, `<span class="chip chip-success">Enabled</span>`)
	assert.Contains(t, body, `<span class="chip chip-neutral">Disabled</span>`)

	// Counts + mount-override indicator (chip pairs color with a text label).
	assert.Regexp(t, `(?s)data-ns-name="prod".*?<td class="num">1</td>`, body)
	assert.Contains(t, body, `<span class="chip chip-info" title="1 configured mount path — overrides the default bundle mount">override · 1</span>`)

	// Drawer-open action per row (reused by Task 5's Exclude action).
	assert.Equal(t, 2, strings.Count(body, `data-ns-drawer-open="/ui/fragments/namespaces/`), "one drawer-open action per row")
	assert.Contains(t, body, `data-ns-drawer-open="/ui/fragments/namespaces/prod/drawer"`)
}

// TestNsRowsFragmentEmpty covers the empty state (guardrail 7): zero
// namespaces at all → the empty state with the action that fixes it. The page
// lists every namespace, so an all-disabled cluster still renders rows with
// Disabled chips — no special state.
func TestNsRowsFragmentEmpty(t *testing.T) {
	e := newTestEnv(t, false)
	w := e.getRaw(t, "/ui/fragments/namespaces/rows")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `colspan="6"`)
	assert.Contains(t, body, "No namespaces found")
	assert.Contains(t, body, "kubetrust=enabled", "empty state must name the action that fixes it")

	// Cold start (nil resolver) degrades to the same empty state, no panic.
	srv := New(Deps{Stats: stats.NewEngine(10)})
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/fragments/namespaces/rows", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "No namespaces found")
}

// TestNsRowsFragmentReadOnly covers readOnly hiding (template level): the
// toggle is not rendered at all; the drawer stays available (it degrades to a
// viewer).
func TestNsRowsFragmentReadOnly(t *testing.T) {
	e := newTestEnv(t, true,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}},
		},
	)
	w := e.getRaw(t, "/ui/fragments/namespaces/rows")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.NotContains(t, body, `class="toggle"`, "toggle must be hidden server-side in read-only mode")
	assert.NotContains(t, body, `role="switch"`)
	assert.NotContains(t, body, `hx-post=`)
	assert.Contains(t, body, `data-ns-drawer-open="/ui/fragments/namespaces/prod/drawer"`,
		"the viewer drawer stays reachable in read-only mode")
}

// TestNsToggleFragment covers POST /ui/fragments/namespaces/{name}/toggle:
// the fragment handler reuses the API's enable/disable mutation (label patch +
// audit) and returns the updated row fragment rendering the target state.
func TestNsToggleFragment(t *testing.T) {
	e := nsEnv(t)

	// Disable prod: row fragment shows the disabled state, label is removed,
	// audit records the action under the same name the API uses.
	w := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/ui/fragments/namespaces/prod/toggle", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()
	assert.Contains(t, body, `id="ns-row-prod"`)
	assert.Contains(t, body, `data-ns-enabled="false"`)
	assert.Contains(t, body, `<span class="chip chip-neutral">Disabled</span>`)
	assert.Contains(t, body, `aria-checked="false"`)
	ns, err := e.cl.CoreV1().Namespaces().Get(t.Context(), "prod", metav1.GetOptions{})
	require.NoError(t, err)
	_, labeled := ns.Labels[nsconfig.LabelEnabled]
	assert.False(t, labeled, "disable must remove the kubetrust label")
	assert.Equal(t, 1, len(e.srv.audit.Recent(10)))
	assert.Equal(t, "namespace.disable", e.srv.audit.Recent(10)[0].Action)

	// Enable dev: same contract, opposite direction.
	w = httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/ui/fragments/namespaces/dev/toggle", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `data-ns-enabled="true"`)
	ns, err = e.cl.CoreV1().Namespaces().Get(t.Context(), "dev", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, nsconfig.LabelValueEnabled, ns.Labels[nsconfig.LabelEnabled])
}

// TestNsToggleFragmentErrors covers the toggle failure matrix: unknown
// namespace → 404 JSON, wrong method → 405, read-only → 403, cross-site →
// 403 (the fragment write is guarded exactly like the API write subtree).
func TestNsToggleFragmentErrors(t *testing.T) {
	e := nsEnv(t)

	w := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/ui/fragments/namespaces/ghost/toggle", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), `"error"`)

	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ui/fragments/namespaces/prod/toggle", nil)
	e.srv.Handler().ServeHTTP(w, req)
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.Equal(t, "POST", w.Header().Get("Allow"))

	ro := newTestEnv(t, true,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}},
		},
	)
	w = httptest.NewRecorder()
	ro.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/ui/fragments/namespaces/prod/toggle", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "read-only")

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/ui/fragments/namespaces/prod/toggle", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	e.srv.Handler().ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "cross-site write rejected")
}

// TestNsDrawerFragment covers GET /ui/fragments/namespaces/{name}/drawer: the
// drawer renders the namespace's current exclusions and mount paths for
// editing, with the kind dropdown, add/remove affordances and the sticky
// Cancel/Save footer.
func TestNsDrawerFragment(t *testing.T) {
	e := nsEnv(t)
	w := e.getRaw(t, "/ui/fragments/namespaces/prod/drawer")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()

	// Drawer chrome: dialog semantics, title, status chip, close control.
	assert.Contains(t, body, `role="dialog"`)
	assert.Contains(t, body, `aria-labelledby="ns-drawer-title"`)
	assert.Contains(t, body, `data-ns-name="prod"`)
	assert.Contains(t, body, `Namespace prod</h2>`)
	assert.Contains(t, body, `<span class="chip chip-success">Enabled</span>`)
	assert.Contains(t, body, `aria-label="Close"`)

	// Exclusions editor: current entries listed (mono — glob entries), each
	// removable; kind dropdown + name input + trailing-* hint; inline error
	// region for server 400s.
	assert.Contains(t, body, `data-ns-entry="Deployment/legacy"`)
	assert.Contains(t, body, `data-ns-entry="Job/sync-*"`)
	assert.Contains(t, body, `class="mono"`)
	assert.Contains(t, body, `aria-label="Remove Deployment/legacy"`)
	for _, kind := range []string{"Pod", "Job", "CronJob", "Deployment", "StatefulSet", "DaemonSet"} {
		assert.Contains(t, body, "<option>"+kind+"</option>", "kind dropdown missing %s", kind)
	}
	assert.Contains(t, body, `data-ns-add-entry`)
	assert.Contains(t, body, "trailing * matches by prefix")
	assert.Contains(t, body, `data-ns-excl-error`)

	// Mount-paths editor: one editable row pre-filled from the annotation.
	assert.Contains(t, body, `data-ns-mount-path`)
	mountInput := regexp.MustCompile(`data-ns-mount-path[^>]*value="/etc/ssl/certs/trust-bundle.pem"`)
	assert.True(t, mountInput.MatchString(body), "mount-path input must be pre-filled, body: %s", body)
	subInput := regexp.MustCompile(`data-ns-sub-path[^>]*value="trust-bundle.pem"`)
	assert.True(t, subInput.MatchString(body), "subPath input must be pre-filled, body: %s", body)
	assert.Contains(t, body, `data-ns-add-mount`)
	assert.Contains(t, body, `data-ns-mount-error`)

	// Sticky footer: Cancel + Save (save starts disabled — nothing changed).
	assert.Contains(t, body, `data-ns-drawer-save`)
	assert.Contains(t, body, `data-ns-drawer-close`)

	// dev (no annotations): editors still render so entries can be added.
	w = e.getRaw(t, "/ui/fragments/namespaces/dev/drawer")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `data-ns-name="dev"`)
	assert.NotContains(t, w.Body.String(), `data-ns-entry="`, "dev must have no exclusion entries")
	assert.Contains(t, w.Body.String(), "No exclusions")
	assert.Contains(t, w.Body.String(), `data-ns-empty-hint`,
		"the empty hint carries the marker dash.js toggles against pending entries")

	// prod (entries configured): the empty hint is not rendered at all — the
	// marker must not appear either, so dash.js's toggle has nothing to fight.
	assert.NotContains(t, body, `data-ns-empty-hint`,
		"the empty hint is server-rendered only for the no-exclusions case")
}

// TestNsDrawerFragmentReadOnly covers the viewer degrade (template level):
// no editors, no save — the drawer lists the current settings only.
func TestNsDrawerFragmentReadOnly(t *testing.T) {
	e := newTestEnv(t, true,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:        "prod",
			Labels:      map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled},
			Annotations: map[string]string{nsconfig.AnnotExclusions: "Deployment/legacy"},
		}},
	)
	w := e.getRaw(t, "/ui/fragments/namespaces/prod/drawer")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `data-ns-entry="Deployment/legacy"`, "current settings stay visible")
	assert.NotContains(t, body, `data-ns-drawer-save`, "save must be hidden server-side in read-only mode")
	assert.NotContains(t, body, `data-ns-add-entry`)
	assert.NotContains(t, body, `data-ns-add-mount`)
	assert.NotContains(t, body, `data-ns-remove-entry`)
	assert.NotContains(t, body, `<input`)
	assert.NotContains(t, body, `<select`)
}

// TestNsDrawerFragmentMissingNamespace: a namespace deleted since page load
// answers 404 JSON (the client surfaces it as an error toast).
func TestNsDrawerFragmentMissingNamespace(t *testing.T) {
	e := nsEnv(t)
	w := e.getRaw(t, "/ui/fragments/namespaces/ghost/drawer")
	require.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), `"error"`)
}

// TestNamespacesPageRenders covers GET /?page=namespaces: the table shell
// opens in the loading state (skeleton rows, no layout shift) and wires the
// rows fragment fetch on load, plus the toast stack, confirm dialog and page
// script.
func TestNamespacesPageRenders(t *testing.T) {
	e := nsEnv(t)
	w := e.getRaw(t, "/?page=namespaces")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()

	// Loading state: skeleton rows server-rendered at first paint.
	assert.Contains(t, body, `id="ns-rows"`)
	assert.Contains(t, body, `hx-get="/ui/fragments/namespaces/rows"`)
	assert.Contains(t, body, `hx-trigger="load`)
	assert.Contains(t, body, `class="skeleton`)
	assert.NotContains(t, body, `id="ns-row-prod"`, "rows load via the fragment, not inline")

	// Async feedback + destructive-confirm components (page chrome).
	assert.Contains(t, body, `id="toast-stack"`)
	assert.Contains(t, body, `aria-live="polite"`)
	assert.Contains(t, body, `id="confirm-dialog"`)
	assert.Contains(t, body, `class="confirm-dialog"`)

	// Refresh affordance + page scripts (dash.js carries the drawer editors).
	assert.Contains(t, body, `id="ns-refresh"`)
	assert.Contains(t, body, `<script src="/static/js/dash.js" defer></script>`)
	assert.Contains(t, body, `<script src="/static/js/namespaces.js" defer></script>`)
	assert.NotContains(t, body, "UI pages arrive in later tasks.")
}

// --- Task 5: workloads page, rows fragment + YAML drawer ---

// wlEnv seeds the workloads data set: enabled "prod" with a protected
// Deployment "web" (created 2h ago), a missing Job "sync", an excluded
// DaemonSet "agent" (via the namespace exclusions annotation), and enabled
// "staging" with a missing Deployment "web2" — the row fragment fixtures.
// Objects without an explicit CreationTimestamp exercise the zero-time age.
func wlEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:        "prod",
			Labels:      map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled},
			Annotations: map[string]string{nsconfig.AnnotExclusions: "DaemonSet/agent"},
		}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "staging",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
			Name: "web", Namespace: "prod",
			CreationTimestamp: metav1.NewTime(time.Now().Add(-2 * time.Hour)),
		}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
		&batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "sync", Namespace: "prod"},
			Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{}}}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: "agent", Namespace: "prod"},
			Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web2", Namespace: "staging"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{}}}},
	)
}

// rowNames extracts the data-wl-name attribute of every row in order — the
// inventory's (namespace, kind, name) sort, served as-is by the fragment.
func rowNames(t *testing.T, body string) []string {
	t.Helper()
	re := regexp.MustCompile(`data-wl-name="([^"]+)"`)
	matches := re.FindAllStringSubmatch(body, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		out = append(out, m[1])
	}
	return out
}

// TestWorkloadRowsFragment covers GET /ui/fragments/workloads (task brief
// step 2): the tbody content proxying the /api/workloads filters through the
// same filterWorkloads helper, status chips with text labels, server-computed
// ages, and the kind-gated row actions.
func TestWorkloadRowsFragment(t *testing.T) {
	e := wlEnv(t)

	w := e.getRaw(t, "/ui/fragments/workloads")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()

	// Swapped content only: the tbody (and its poll wiring) stays on the page.
	assert.NotContains(t, body, `id="wl-rows"`)
	assert.NotContains(t, body, `hx-get="/ui/fragments/workloads`)

	// Every workload, in inventory order (namespace, kind, name).
	assert.Equal(t, []string{"agent", "web", "sync", "web2"}, rowNames(t, body))

	// Status chips pair the reserved color with a text label (guardrail 6).
	assert.Contains(t, body, `<span class="chip chip-success">Protected</span>`)
	assert.Contains(t, body, `<span class="chip chip-danger">Missing</span>`)
	assert.Contains(t, body, `<span class="chip chip-neutral">Excluded</span>`)

	// Age renders from the creation timestamp (2h-old deployment); objects
	// without one degrade to an em dash rather than a nonsensical number.
	assert.Regexp(t, `(?s)data-wl-name="web".*?<td class="num">2h</td>`, body)
	assert.Regexp(t, `(?s)data-wl-name="sync".*?<td class="num">—</td>`, body)

	// Restart rollout: kind-gated. The Deployment row posts to the pinned API
	// endpoint with the exact confirm sentence naming kind, name and
	// namespace; the Job row renders a disabled button with the tooltip.
	assert.Contains(t, body, `hx-post="/api/workloads/Deployment/prod/web/restart"`)
	assert.Contains(t, body, `hx-confirm="Restart rollout of Deployment web in prod? Pods will be replaced."`)
	assert.NotContains(t, body, `hx-post="/api/workloads/Job/`)
	assert.Regexp(t, `(?s)data-wl-name="sync".*?<button type="button" class="icon-btn" disabled[^>]*title="Restart is available for Deployment, StatefulSet and DaemonSet"`, body)

	// Exclude opens the shared namespace drawer (task 4) for the row's
	// namespace; YAML fetches the per-workload yaml fragment.
	assert.Contains(t, body, `hx-get="/ui/fragments/namespaces/prod/drawer"`)
	assert.Contains(t, body, `hx-get="/ui/fragments/workload/Deployment/prod/web/yaml"`)

	// Filter passthrough: the fragment endpoint applies the same filter matrix
	// as /api/workloads (the filter bar's params are proxied server-side).
	assert.Equal(t, []string{"web", "web2"}, rowNames(t, e.getRaw(t, "/ui/fragments/workloads?kind=Deployment").Body.String()))
	assert.Equal(t, []string{"web", "web2"}, rowNames(t, e.getRaw(t, "/ui/fragments/workloads?kind=deployment").Body.String()))
	assert.Equal(t, []string{"sync", "web2"}, rowNames(t, e.getRaw(t, "/ui/fragments/workloads?status=missing").Body.String()))
	assert.Equal(t, []string{"agent"}, rowNames(t, e.getRaw(t, "/ui/fragments/workloads?kind=DaemonSet&namespace=prod").Body.String()))
	assert.Equal(t, []string{"web", "web2"}, rowNames(t, e.getRaw(t, "/ui/fragments/workloads?q=web").Body.String()))
	assert.Equal(t, []string{"agent", "web", "web2"}, rowNames(t, e.getRaw(t, "/ui/fragments/workloads?q=e").Body.String()))
	assert.Equal(t, []string{}, rowNames(t, e.getRaw(t, "/ui/fragments/workloads?status=Bogus").Body.String()),
		"invalid status must yield an empty result set, never an error status")
}

// TestWorkloadRowsFragmentEmpty covers the table's empty state (guardrail 7):
// no workloads at all (or none matching the filters) renders the empty state
// with the action that fixes it. A nil inventory (cold start) degrades to the
// same state instead of panicking.
func TestWorkloadRowsFragmentEmpty(t *testing.T) {
	e := newTestEnv(t, false)
	w := e.getRaw(t, "/ui/fragments/workloads")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `colspan="6"`)
	assert.Contains(t, body, "No workloads match")
	assert.Contains(t, body, "kubetrust=enabled", "empty state must name the action that fixes it")

	srv := New(Deps{Stats: stats.NewEngine(10)})
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/fragments/workloads", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "No workloads match")
}

// TestWorkloadRowsFragmentReadOnly covers readOnly hiding (template level):
// restart and exclude are not rendered at all; the YAML viewer stays
// available (it is a read).
func TestWorkloadRowsFragmentReadOnly(t *testing.T) {
	e := newTestEnv(t, true,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}},
		},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
	)
	w := e.getRaw(t, "/ui/fragments/workloads")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `data-wl-name="web"`)
	assert.NotContains(t, body, "hx-post=", "restart must be hidden server-side in read-only mode")
	assert.NotContains(t, body, "data-wl-restart")
	assert.NotContains(t, body, "data-wl-exclude")
	assert.Contains(t, body, `hx-get="/ui/fragments/workload/Deployment/prod/web/yaml"`,
		"the YAML viewer stays reachable in read-only mode")
}

// TestWorkloadYamlFragment covers GET /ui/fragments/workload/{kind}/{ns}/{name}/yaml
// (task brief step 1): the drawer fragment with the live object's YAML
// (server-side typed Get + sigs.k8s.io/yaml), NotFound and unknown-kind
// rendering the drawer's error state (HTTP 200 so htmx swaps it), and
// malformed paths answering the JSON error contract.
func TestWorkloadYamlFragment(t *testing.T) {
	e := wlEnv(t)

	w := e.getRaw(t, "/ui/fragments/workload/Deployment/prod/web/yaml")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()

	// Drawer chrome: dialog semantics, title naming the object, close control.
	assert.Contains(t, body, `role="dialog"`)
	assert.Contains(t, body, `aria-labelledby="wl-yaml-title"`)
	assert.Contains(t, body, `Deployment web</h2>`)
	assert.Contains(t, body, `namespace/prod`)
	assert.Contains(t, body, `aria-label="Close"`)
	assert.Contains(t, body, `data-wl-drawer-close`)

	// The live object's YAML in the monospace pre (guardrail 3).
	assert.Contains(t, body, `<pre class="mono yaml-pre" data-wl-yaml>`)
	assert.Contains(t, body, "apiVersion: apps/v1")
	assert.Contains(t, body, "kind: Deployment")
	assert.Contains(t, body, "name: web")
	assert.Contains(t, body, "namespace: prod")

	// Other tracked kinds resolve through their typed clients.
	w = e.getRaw(t, "/ui/fragments/workload/Job/prod/sync/yaml")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "kind: Job")

	// NotFound → drawer error state (200 so the htmx swap lands in the open
	// drawer): names the missing object and the action that fixes it.
	w = e.getRaw(t, "/ui/fragments/workload/Deployment/prod/ghost/yaml")
	require.Equal(t, http.StatusOK, w.Code)
	body = w.Body.String()
	assert.Contains(t, body, `data-wl-yaml-error`)
	assert.Contains(t, body, "Deployment prod/ghost not found")
	assert.Contains(t, body, "Refresh the workloads list")
	assert.Contains(t, body, `data-wl-yaml-retry`)
	assert.NotContains(t, body, "apiVersion:", "the error state must not render a partial YAML")

	// Untracked kind → the same drawer error state, naming the tracked kinds.
	w = e.getRaw(t, "/ui/fragments/workload/Pod/prod/web/yaml")
	require.Equal(t, http.StatusOK, w.Code)
	body = w.Body.String()
	assert.Contains(t, body, `data-wl-yaml-error`)
	assert.Contains(t, body, "Deployment, StatefulSet, DaemonSet, Job and CronJob")

	// Malformed paths answer the JSON error contract (404).
	w = e.getRaw(t, "/ui/fragments/workload/Deployment/prod")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), `"error"`)
	w = e.getRaw(t, "/ui/fragments/workload/Deployment/prod/web/nope")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), `"error"`)

	// The fragment is a read: other methods answer 405 with Allow.
	w = httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/ui/fragments/workload/Deployment/prod/web/yaml", nil))
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.Equal(t, "GET", w.Header().Get("Allow"))
}

// TestWorkloadYamlFragmentUpstreamError covers the non-NotFound Get failure:
// the drawer's error state surfaces the actionable message instead of a 500
// (fail-open read rule — the fragment endpoint never errors at the HTTP
// level once the path parses).
func TestWorkloadYamlFragmentUpstreamError(t *testing.T) {
	e := wlEnv(t)
	e.cl.PrependReactor("get", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("etcd is down")
	})
	w := e.getRaw(t, "/ui/fragments/workload/Deployment/prod/web/yaml")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `data-wl-yaml-error`)
	assert.Contains(t, body, "Could not load Deployment prod/web")
	assert.Contains(t, body, "etcd is down")
}

// TestWorkloadsPageRenders covers GET /?page=workloads (task brief step 3):
// the filter bar (kind/namespace/status/search), the status legend row, the
// table shell in its loading state, and the page chrome (toast stack, confirm
// dialog, drawer root, page scripts).
func TestWorkloadsPageRenders(t *testing.T) {
	e := wlEnv(t)
	w := e.getRaw(t, "/?page=workloads")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()

	// Loading state: skeleton rows server-rendered at first paint; rows load
	// via the fragment, not inline.
	assert.Contains(t, body, `id="wl-rows"`)
	assert.Contains(t, body, `hx-get="/ui/fragments/workloads"`)
	assert.Contains(t, body, `hx-trigger="load, wl-refresh from:body"`)
	assert.Contains(t, body, `class="skeleton`)
	assert.NotContains(t, body, `data-wl-name=`, "rows load via the fragment, not inline")

	// Filter bar: kind dropdown with All + the five tracked kinds, namespace
	// dropdown from /api/namespaces, status filter chips, text search.
	assert.Contains(t, body, `id="wl-kind"`)
	assert.Contains(t, body, `<option value="">All kinds</option>`)
	for _, kind := range []string{"Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob"} {
		assert.Contains(t, body, "<option value=\""+kind+"\">"+kind+"</option>", "kind dropdown missing %s", kind)
	}
	assert.Contains(t, body, `id="wl-ns"`)
	assert.Contains(t, body, `<option value="">All namespaces</option>`)
	assert.Contains(t, body, `<option value="prod">prod</option>`)
	assert.Contains(t, body, `<option value="staging">staging</option>`)
	for _, status := range []string{"protected", "missing", "excluded"} {
		assert.Contains(t, body, `data-wl-status="`+status+`"`, "status chip %s missing", status)
	}
	assert.Contains(t, body, `id="wl-search"`)

	// Status legend row atop the table (color + text chips per tokens).
	assert.Contains(t, body, `aria-label="Status legend"`)
	assert.Contains(t, body, `<span class="chip chip-success" role="listitem">Protected</span>`)
	assert.Contains(t, body, `<span class="chip chip-danger" role="listitem">Missing</span>`)
	assert.Contains(t, body, `<span class="chip chip-neutral" role="listitem">Excluded</span>`)

	// Async feedback + destructive-confirm components (page chrome).
	assert.Contains(t, body, `id="drawer-root"`)
	assert.Contains(t, body, `id="toast-stack"`)
	assert.Contains(t, body, `aria-live="polite"`)
	assert.Contains(t, body, `id="confirm-dialog"`)
	assert.Contains(t, body, `id="wl-refresh"`)

	// Page scripts: dash.js is the shared module that wires the namespace
	// drawer's exclusions editor (add/remove/save) the Exclude action opens —
	// without it the drawer's controls would be inert on this page — then the
	// page script.
	assert.Contains(t, body, `<script src="/static/js/dash.js" defer></script>`,
		"dash.js must load: it wires the exclusions editor the Exclude action opens")
	assert.Contains(t, body, `<script src="/static/js/workloads.js" defer></script>`)
	assert.NotContains(t, body, "UI pages arrive in later tasks.")
}

// TestWorkloadsPagePreselectsFilters covers the URL-param preselection (the
// overview drift card deep-links here with ?status=Missing&namespace=…): the
// filter bar renders the preselected state server-side and the first rows
// fetch carries the same filters. Unrecognized kind/status values normalize
// to "no filter" so the controls always show the state the query uses.
func TestWorkloadsPagePreselectsFilters(t *testing.T) {
	e := wlEnv(t)

	w := e.getRaw(t, "/?page=workloads&status=Missing&namespace=prod")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `hx-get="/ui/fragments/workloads?namespace=prod&amp;status=missing"`)
	assert.Regexp(t, `data-wl-status="missing"[^>]*aria-pressed="true"`, body)
	assert.NotRegexp(t, `data-wl-status="protected"[^>]*aria-pressed="true"`, body)
	assert.NotRegexp(t, `data-wl-status="excluded"[^>]*aria-pressed="true"`, body)
	assert.Contains(t, body, `<option value="prod" selected>prod</option>`)
	assert.NotContains(t, body, `<option value="staging" selected`)

	// Status-only deep link (the drift card's actual href shape).
	w = e.getRaw(t, "/?page=workloads&status=Missing")
	body = w.Body.String()
	assert.Contains(t, body, `hx-get="/ui/fragments/workloads?status=missing"`)
	assert.Regexp(t, `data-wl-status="missing"[^>]*aria-pressed="true"`, body)

	// Kind deep link: case-insensitive, canonicalized to the dropdown's value.
	w = e.getRaw(t, "/?page=workloads&kind=deployment")
	body = w.Body.String()
	assert.Contains(t, body, `hx-get="/ui/fragments/workloads?kind=Deployment"`)
	assert.Contains(t, body, `<option value="Deployment" selected>Deployment</option>`)

	// Text search deep link: value passthrough into the input and the query.
	w = e.getRaw(t, "/?page=workloads&q=web")
	body = w.Body.String()
	assert.Contains(t, body, `hx-get="/ui/fragments/workloads?q=web"`)
	assert.Regexp(t, `id="wl-search"[^>]*value="web"`, body)

	// Unrecognized values normalize to no filter: the controls render their
	// defaults and the rows query carries nothing. (Scoped to the status
	// chips: the theme toggle legitimately renders aria-pressed="true" —
	// dark is the default theme.)
	w = e.getRaw(t, "/?page=workloads&kind=Bogus&status=Bogus")
	body = w.Body.String()
	assert.Contains(t, body, `hx-get="/ui/fragments/workloads"`)
	assert.NotRegexp(t, `data-wl-status="[a-z]+"[^>]*aria-pressed="true"`, body)
	assert.Regexp(t, `data-wl-status="protected"\s+aria-pressed="false"`, body)
	assert.NotContains(t, body, `<option value="Deployment" selected`)

	// A namespace the resolver does not know normalizes to All namespaces.
	w = e.getRaw(t, "/?page=workloads&namespace=ghost")
	assert.Contains(t, w.Body.String(), `hx-get="/ui/fragments/workloads"`)
}

// TestWorkloadsListWithoutInventory covers the API endpoint's cold start (nil
// inventory — main not wired yet): it degrades to an empty [] payload with
// HTTP 200, the same fail-open rule the UI fragments apply, instead of
// panicking on the nil informer.
func TestWorkloadsListWithoutInventory(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10)})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/workloads", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"workloads":[]`, "nil inventory must serialize as [] not null")
}

// TestWorkloadYamlFragmentTruncates covers the drawer's defensive cap: a
// pathological multi-hundred-KB object renders its head plus a truncation
// notice (valid YAML comment), not megabytes of markup.
func TestWorkloadYamlFragmentTruncates(t *testing.T) {
	e := newTestEnv(t, false,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "prod",
			Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled}},
		},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
			Name: "web", Namespace: "prod",
			Annotations: map[string]string{"kubetrust.test/huge": strings.Repeat("a", 300*1024)},
		}, Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: trustBundlePodSpec()}}},
	)
	w := e.getRaw(t, "/ui/fragments/workload/Deployment/prod/web/yaml")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "truncated at 256 KB")
	assert.Contains(t, body, "kubectl get -o yaml", "the notice must name where the full content lives")
	assert.NotContains(t, body, strings.Repeat("a", 300*1024), "the full object must not render")
	assert.Less(t, len(body), 300*1024, "the drawer body must stay under the rendered cap")
}

// --- Task 6: trust bundle, events, audit and settings pages ---

// testCertPEMValid returns a PEM block for a self-signed CA certificate with
// the given CN and explicit validity window (mirrors pkg/bundle's fixture
// maker).
func testCertPEMValid(t *testing.T, cn string, notBefore, notAfter time.Time) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 1024)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		IsCA:         true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// testCertPEM returns a PEM block for a self-signed CA certificate with the
// given CN expiring in the given days (mirrors pkg/bundle's fixture maker).
func testCertPEM(t *testing.T, cn string, days int) []byte {
	t.Helper()
	return testCertPEMValid(t, cn, time.Now().Add(-time.Hour),
		time.Now().Add(time.Duration(days)*24*time.Hour))
}

// bundleConfigMap builds the trust-bundle ConfigMap fixture: three certs
// covering every expiry severity (365d ok, 20d warning, 3d critical), the
// resourceVersion the bundle page surfaces as the last-changed proxy.
func bundleConfigMap(t *testing.T) *corev1.ConfigMap {
	t.Helper()
	raw := string(testCertPEM(t, "system-ca", 365)) +
		string(testCertPEM(t, "aging-ca", 20)) +
		string(testCertPEM(t, "dying-ca", 3))
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: "trust-bundle", Namespace: "kubetrust-system", ResourceVersion: "42",
		},
		Data: map[string]string{"trust-bundle.pem": raw},
	}
}

// bundleEnv seeds the full bundle data set on top of the default test env.
func bundleEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnv(t, false, bundleConfigMap(t))
}

// TestBundlePageRenders covers GET /?page=bundle (task brief step 1): cert
// cards with severity chips, fingerprints, validity dates and countdown bars,
// the expiry warning banner listing the warning/critical subjects, the
// informational source note, the raw PEM collapsible and the ConfigMap
// metadata with resourceVersion as the last-changed proxy.
func TestBundlePageRenders(t *testing.T) {
	e := bundleEnv(t)
	w := e.getRaw(t, "/?page=bundle")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()

	// One card per cert, subject first.
	assert.Equal(t, 3, strings.Count(body, `class="cert-card"`), "one card per certificate")
	for _, subject := range []string{"system-ca", "aging-ca", "dying-ca"} {
		assert.Contains(t, body, `class="cert-subject">`+subject+"</span>")
	}

	// Severity chips carry the payload's expirySeverity with reserved colors
	// (ok green, warning amber <30d, critical red <7d — guardrail 6: text too).
	assert.Contains(t, body, `<span class="chip chip-success">ok</span>`)
	assert.Contains(t, body, `<span class="chip chip-warning">warning</span>`)
	assert.Contains(t, body, `<span class="chip chip-danger">critical</span>`)

	// Fingerprint: 16-hex with tabular numerals (mono is reserved for the PEM
	// block — guardrail 3), dates: server-rendered UTC timestamps.
	assert.Regexp(t, `<span class="num">[0-9a-f]{16}</span>`, body, "16-hex fingerprint")
	assert.Contains(t, body, "Not before")
	assert.Contains(t, body, "Not after")
	assert.Regexp(t, `[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2} UTC`, body)

	// Countdown bar to notAfter: fill width is data-driven; the fill picks the
	// reserved semantic for warning/critical certs. Days text comes from the
	// payload's truncated day count (20d fixture → 19 full days left).
	assert.Regexp(t, `class="cert-bar-fill" style="width: [0-9]{1,3}%"`, body)
	assert.Contains(t, body, `class="cert-bar-fill bar-warning"`)
	assert.Contains(t, body, `class="cert-bar-fill bar-danger"`)
	assert.Equal(t, 3, len(regexp.MustCompile(`class="cert-days num">[0-9]+d left</div>`).FindAllString(body, -1)),
		"one countdown line per cert")

	// Expiry banner: worst severity wins, lists every non-ok subject.
	assert.Contains(t, body, `class="banner banner-danger"`)
	assert.Contains(t, body, "dying-ca")
	assert.Contains(t, body, "aging-ca")

	// Source note + per-cert inferred source tag (all fixtures self-signed).
	assert.Contains(t, body, "Source is inferred")
	assert.Equal(t, 3, strings.Count(body, "custom (inferred)"))

	// Raw PEM collapsible: native details/summary, monospace pre.
	assert.Contains(t, body, `<details class="pem-details">`)
	assert.Contains(t, body, "BEGIN CERTIFICATE")
	assert.Contains(t, body, "pem-pre")

	// ConfigMap metadata: name/namespace/key + resourceVersion proxy.
	assert.Contains(t, body, `data-rv="42"`)
	assert.Contains(t, body, "trust-bundle.pem")
	assert.Contains(t, body, "kubetrust-system")
}

// TestExpiryPercentLongLived is the countdown-bar overflow regression: the
// naive `left * 100 / total` form wraps int64 once the remaining lifetime
// passes ~1067 days (2×10³ days of nanoseconds × 100 exceeds int64 max) —
// typical for fresh root/intermediate CAs with multi-year validity. A
// ten-year CA with ~55% of its life left must read a sane positive percent.
func TestExpiryPercentLongLived(t *testing.T) {
	now := time.Now()
	pct := expiryPercent(now.Add(-1650*24*time.Hour), now.Add(2000*24*time.Hour), now)
	assert.GreaterOrEqual(t, pct, 54, "55%% of lifetime must remain (float64 math, no wrap)")
	assert.LessOrEqual(t, pct, 55)

	// Full range sanity while at it: degenerate windows clamp, fresh certs
	// read 100.
	assert.Equal(t, 0, expiryPercent(now, now, now), "degenerate window")
	assert.Equal(t, 0, expiryPercent(now.Add(time.Hour), now, now), "expired window")
	assert.Equal(t, 100, expiryPercent(now, now.Add(3650*24*time.Hour), now), "untouched validity")
}

// TestBundlePageLongLivedCert renders the overflow end to end: a ten-year CA
// with two millennia of validity left must produce a non-negative, sane bar
// width and aria-label percent (the wrapped value previously produced
// `style="width: -N%"` — invalid CSS that pegged the bar full).
func TestBundlePageLongLivedCert(t *testing.T) {
	now := time.Now()
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: "trust-bundle", Namespace: "kubetrust-system", ResourceVersion: "7",
		},
		Data: map[string]string{"trust-bundle.pem": string(testCertPEMValid(t, "long-ca",
			now.Add(-1650*24*time.Hour), now.Add(2000*24*time.Hour)))},
	}
	e := newTestEnv(t, false, cm)
	w := e.getRaw(t, "/?page=bundle")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()

	assert.NotContains(t, body, `width: -`, "bar width must never go negative")
	assert.NotContains(t, body, "remaining: -", "aria-label percent must never go negative")
	assert.Regexp(t, `class="cert-bar-fill" style="width: 5[0-9]%"`, body,
		"~55%% of the ten-year lifetime must remain")
	assert.Contains(t, body, `<span class="chip chip-success">ok</span>`)
}

// TestBundlePageEmptyState: a missing bundle ConfigMap (the /api/bundle 404
// case) renders the empty state with the CA_CONFIGMAP_NAMESPACE hint — the
// page handler tolerates the miss, never a 500.
func TestBundlePageEmptyState(t *testing.T) {
	e := newTestEnv(t, false) // no ConfigMap
	w := e.getRaw(t, "/?page=bundle")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "empty-state")
	assert.Contains(t, body, "CA_CONFIGMAP_NAMESPACE")
	assert.NotContains(t, body, `class="cert-card"`, "no cards without a bundle")
	assert.NotContains(t, body, "BEGIN CERTIFICATE")
}

// TestBundlePageWithoutReader: CA_CONFIGMAP_NAMESPACE unset means main never
// wires the bundle reader — the page degrades to the same empty state (the
// /api/bundle 503 case), not a nil dereference.
func TestBundlePageWithoutReader(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10)})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?page=bundle", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "empty-state")
	assert.Contains(t, w.Body.String(), "CA_CONFIGMAP_NAMESPACE")
}

// TestBundleBodyErrorState covers the remaining read-failure branch (upstream
// API errors → 502 on /api/bundle): the page body renders an error state with
// the message, no cards. The branch is exercised directly on the template —
// a failing cluster client is not available in this test suite.
func TestBundleBodyErrorState(t *testing.T) {
	tpl, ok := web.Page("bundle")
	require.True(t, ok)
	var buf bytes.Buffer
	require.NoError(t, tpl.ExecuteTemplate(&buf, "bundle-body", bundlePageData{
		ErrorText: "connection refused — refresh to retry",
	}))
	body := buf.String()
	assert.Contains(t, body, "empty-state")
	assert.Contains(t, body, "connection refused")
	assert.NotContains(t, body, `class="cert-card"`)
	assert.NotContains(t, body, `class="banner`)
}

// TestEventsPageRenders covers GET /?page=events: the full-height SSE table
// (htmx SSE ext sink + status chip), the pause button with its buffered-count
// badge, the client-side filter chips (decision, kind, engine), the empty
// state and the page script wiring.
func TestEventsPageRenders(t *testing.T) {
	e := newTestEnv(t, false)
	w := e.getRaw(t, "/?page=events")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()

	// SSE wiring: stream connects through the htmx SSE extension; the sink
	// element turns frames into htmx:sseMessage events (reconnect replays
	// from Last-Event-ID natively via EventSource).
	assert.Contains(t, body, `sse-connect="/api/events"`)
	assert.Contains(t, body, `hx-trigger="sse:admission"`)

	// Table columns: time, kind, name, namespace, decision, reason, engine.
	for _, col := range []string{"Time", "Kind", "Name", "Namespace", "Decision", "Reason", "Engine"} {
		assert.Contains(t, body, "<th scope=\"col\">"+col+"</th>", "events table column %q missing", col)
	}

	// Live region (guardrail 10) + fixed-height rows are CSS; the region exists.
	assert.Contains(t, body, `aria-live="polite"`)
	assert.Contains(t, body, `id="ev-rows"`)

	// Empty state while waiting for the first frames.
	assert.Contains(t, body, "Waiting for admission events")

	// Pause control: pressed state + buffered count badge next to it.
	assert.Contains(t, body, `id="ev-pause"`)
	assert.Contains(t, body, `aria-pressed="false"`)
	assert.Contains(t, body, `id="ev-paused-badge"`)

	// Filter chips: decision, kind and engine groups (client-side). The engine
	// chips match the two values live events actually carry — webhook
	// (admission decisions from this process) and inventory (drift events);
	// MAP-engine admissions never flow through this process, so no map chip.
	assert.Contains(t, body, `data-ev-filter="decision" data-ev-value="injected"`)
	assert.Contains(t, body, `data-ev-filter="decision" data-ev-value="missing"`)
	assert.Contains(t, body, `data-ev-filter="decision" data-ev-value="error"`)
	assert.Contains(t, body, `data-ev-filter="kind" data-ev-value="Pod"`)
	assert.Contains(t, body, `data-ev-filter="kind" data-ev-value="CronJob"`)
	assert.Contains(t, body, `data-ev-filter="engine" data-ev-value="webhook"`)
	assert.Contains(t, body, `data-ev-filter="engine" data-ev-value="inventory"`)
	assert.NotContains(t, body, `data-ev-filter="engine" data-ev-value="map"`)

	// Connection status chip (live/connecting/paused) as on the overview feed.
	assert.Contains(t, body, `id="ev-status"`)

	// Page script only: events.js is self-contained (no dash.js helpers used).
	assert.Contains(t, body, `<script src="/static/js/events.js" defer></script>`)
}

// TestAuditRowsFragment covers GET /ui/fragments/audit (task brief step 2):
// the audit table's tbody content, newest first, from the in-memory ring —
// the same data /api/audit serves, no extra JSON hop.
func TestAuditRowsFragment(t *testing.T) {
	e := newTestEnv(t, false)
	e.srv.audit.Record("namespace.toggle", "prod", "10.0.0.1")
	e.srv.audit.Record("workload.restart", "Deployment/prod/web", "10.0.0.2")

	w := e.getRaw(t, "/ui/fragments/audit")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()

	// Swapped content only: the tbody and its poll wiring stay on the page.
	assert.NotContains(t, body, `id="au-rows"`)
	assert.NotContains(t, body, `hx-get=`)

	// Rows carry action, target, source IP and a server-rendered timestamp.
	assert.Contains(t, body, "<td>namespace.toggle</td>")
	assert.Contains(t, body, "<td>workload.restart</td>")
	assert.Contains(t, body, "<td>Deployment/prod/web</td>")
	assert.Contains(t, body, "<td>10.0.0.2</td>")
	assert.Regexp(t, `<td class="num">[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}</td>`, body)

	// Newest first (ring order).
	assert.Less(t, strings.Index(body, "workload.restart"), strings.Index(body, "namespace.toggle"))
}

// TestAuditRowsFragmentEmpty: an empty ring renders the empty state with the
// action that fills it (guardrail 7).
func TestAuditRowsFragmentEmpty(t *testing.T) {
	e := newTestEnv(t, false)
	w := e.getRaw(t, "/ui/fragments/audit")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "empty-state")
	assert.Contains(t, body, "No audit entries yet")
	assert.NotContains(t, body, "<td>namespace.")
}

// TestAuditPageRenders covers GET /?page=audit: the polled tbody (load +
// every 10s), the source-IP honesty note, skeleton loading rows and the
// read-only chip that only renders in read-only mode.
func TestAuditPageRenders(t *testing.T) {
	e := newTestEnv(t, false)
	w := e.getRaw(t, "/?page=audit")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()

	assert.Contains(t, body, `hx-get="/ui/fragments/audit"`)
	assert.Contains(t, body, `hx-trigger="load, every 10s"`)
	assert.Contains(t, body, "Time (UTC)")
	assert.Contains(t, body, "source IP only", "the network-secured honesty note")
	assert.Contains(t, body, "10s", "poll cadence visible to the operator")
	assert.Contains(t, body, `class="skeleton`, "loading rows until the fragment lands")
	assert.NotContains(t, body, "Read-only", "writable replica shows no read-only chip")

	ro := newTestEnv(t, true)
	body = ro.getRaw(t, "/?page=audit").Body.String()
	assert.Contains(t, body, `<span class="chip chip-neutral">Read-only</span>`)
}

// TestSettingsPageRenders covers GET /?page=settings: engine card with the
// compatibility note (no MAP banner while engine == webhook), read-write
// indicator, webhook version, bundle ConfigMap metadata from the bundle
// payload, the HA stats-scope note and the README docs links.
func TestSettingsPageRenders(t *testing.T) {
	e := bundleEnv(t)
	w := e.getRaw(t, "/?page=settings")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()

	// Engine card + compatibility note; no MAP banner on the webhook engine.
	assert.Contains(t, body, "Engine mode")
	assert.Contains(t, body, "MutatingAdmissionWebhook")
	assert.NotContains(t, body, "engine — admission is enforced by network policy")

	// Read-write indicator (data-driven, not hidden server-side).
	assert.Contains(t, body, `<span class="chip chip-info">Read-write</span>`)

	// Webhook version.
	assert.Contains(t, body, `data-set-version>dev</div>`)

	// Bundle ConfigMap metadata from the /api/bundle payload.
	assert.Contains(t, body, `data-set-bundle-name>trust-bundle</div>`)
	assert.Contains(t, body, "kubetrust-system")
	assert.Contains(t, body, "trust-bundle.pem")
	assert.Contains(t, body, `data-set-bundle-rv>last changed: resourceVersion 42</div>`)

	// HA stats-scope note.
	assert.Contains(t, body, "/metrics", "the HA aggregation note names the metrics endpoint")

	// Docs links into the README sections.
	assert.Contains(t, body, `href="https://github.com/karthick-kk/k8s-mutate-webhook-addca#configuration"`)
	assert.Contains(t, body, `href="https://github.com/karthick-kk/k8s-mutate-webhook-addca#troubleshooting"`)

	// Refresh affordance wired by settings.js.
	assert.Contains(t, body, `<script src="/static/js/dash.js" defer></script>`)
	assert.Contains(t, body, `<script src="/static/js/settings.js" defer></script>`)
}

// TestSettingsReadOnlyIndicator: read-only mode flips the access card's chip
// and note (data-driven — the page renders in both modes).
func TestSettingsReadOnlyIndicator(t *testing.T) {
	e := newTestEnv(t, true, bundleConfigMap(t))
	w := e.getRaw(t, "/?page=settings")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `<span class="chip chip-neutral">Read-only</span>`)
	assert.Contains(t, body, "403")
	assert.NotContains(t, body, "Read-write")
}

// TestSettingsBundleNotConfigured: a missing bundle ConfigMap degrades the
// bundle card to "not configured" with the CA_CONFIGMAP_NAMESPACE hint —
// never a 500.
func TestSettingsBundleNotConfigured(t *testing.T) {
	e := newTestEnv(t, false)
	w := e.getRaw(t, "/?page=settings")
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "not configured")
	assert.Contains(t, body, "CA_CONFIGMAP_NAMESPACE")
	assert.NotContains(t, body, `data-set-bundle-name>trust-bundle`)
}

// TestSettingsCardsMAPBanner exercises the engine != webhook branch directly
// (the engine comes from ENGINE_MODE via the summary snapshot): the neutral
// MAP banner renders instead of the compatibility note.
func TestSettingsCardsMAPBanner(t *testing.T) {
	tpl, ok := web.Page("settings")
	require.True(t, ok)
	var buf bytes.Buffer
	require.NoError(t, tpl.ExecuteTemplate(&buf, "settings-cards", settingsView{
		Engine: "map", ReadOnly: true, Version: "dev",
		BundleNotConfiguredHint: "set CA_CONFIGMAP_NAMESPACE",
	}))
	body := buf.String()
	assert.Contains(t, body, "map engine")
	assert.Contains(t, body, "network policy")
	assert.NotContains(t, body, "MutatingAdmissionWebhook")
	assert.Contains(t, body, `<span class="chip chip-neutral">Read-only</span>`)
}

// --- Phase 5: engine mode from the environment ---

// TestSummaryEngineFromDeps: main threads ENGINE_MODE into Deps.Engine and
// /api/summary reports it (phase-5 task 3). The payload shape is unchanged —
// only the value stops being hardcoded. An empty dep (cold start, tests that
// never set it) keeps reporting the webhook default.
func TestSummaryEngineFromDeps(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10), Engine: "map"})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, "map", out["engine"])

	srv = New(Deps{Stats: stats.NewEngine(10)})
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	out = map[string]any{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, "webhook", out["engine"])

	// Defensive normalize: an unknown dep value must not light the MAP
	// banners (only "map" does; everything else resolves to webhook).
	srv = New(Deps{Stats: stats.NewEngine(10), Engine: "banana"})
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	out = map[string]any{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, "webhook", out["engine"])
}

// TestSummaryFragmentMapBannerLive: with Deps.Engine=map the polled overview
// fragment serves the MAP banner instead of the webhook health card — the
// phase-3 defensive branch over the live HTTP route, not just template-direct.
func TestSummaryFragmentMapBannerLive(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10), Engine: "map"})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/fragments/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "map engine — admission stats unavailable")
	assert.Contains(t, body, `role="status"`)
	assert.NotContains(t, body, "Webhook health")
}

// TestSettingsPageMapEngineLive: the Settings page shows the MAP banner and
// drops the webhook compatibility note when the dep says map.
func TestSettingsPageMapEngineLive(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10), Engine: "map"})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?page=settings", nil))
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "map engine — admission is enforced by network policy")
	assert.NotContains(t, body, "MutatingAdmissionWebhook")
}

// --- Phase 5 final review: MAP compatibility warning (red banner) ---

// TestSummaryEngineWarningFromDeps: main threads the startup MAP discovery
// result into Deps.EngineWarning and /api/summary surfaces it as the additive
// "engineWarning" field — present when set, absent (omitempty) when the
// cluster is healthy. The warning is map-mode-only: a non-map engine
// suppresses it (defensive normalize, same rule as engineMode).
func TestSummaryEngineWarningFromDeps(t *testing.T) {
	const warn = "ENGINE_MODE=map but this cluster does not serve " +
		"admissionregistration.k8s.io/v1 MutatingAdmissionPolicy"

	srv := New(Deps{Stats: stats.NewEngine(10), Engine: "map", EngineWarning: warn})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var out map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	assert.Equal(t, warn, out["engineWarning"])

	// Healthy map mode: empty warning → key absent from the payload.
	srv = New(Deps{Stats: stats.NewEngine(10), Engine: "map"})
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	out = map[string]any{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	_, ok := out["engineWarning"]
	assert.False(t, ok, "engineWarning must be absent when healthy (omitempty)")

	// Defensive: a warning without a map engine must never surface.
	srv = New(Deps{Stats: stats.NewEngine(10), Engine: "banana", EngineWarning: warn})
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	out = map[string]any{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	_, ok = out["engineWarning"]
	assert.False(t, ok, "engineWarning must be suppressed when engine is not map")
}

// TestSummaryFragmentRedBanner: map mode + EngineWarning renders the persistent
// red compatibility banner (spec §5.2) instead of the neutral info banner —
// exercised template-direct like TestSummaryFragmentEngineBanner.
func TestSummaryFragmentRedBanner(t *testing.T) {
	tpl, ok := web.Page("overview")
	require.True(t, ok, "overview template set must exist")
	const warn = "ENGINE_MODE=map but this cluster does not serve admissionregistration.k8s.io/v1"
	data := &summaryFragmentData{View: summaryView{Engine: "MAP", EngineWarning: warn, Version: "dev"}}
	var buf bytes.Buffer
	require.NoError(t, tpl.ExecuteTemplate(&buf, "summary-cards", data))
	body := buf.String()

	assert.Contains(t, body, `class="banner banner-danger"`, "warning renders the danger banner")
	assert.Contains(t, body, `role="alert"`, "the misconfiguration is announced assertively")
	assert.Contains(t, body, warn)
	assert.NotContains(t, body, "engine — admission stats unavailable", "neutral banner replaced")
	assert.NotContains(t, body, "Webhook health")
}

// TestSummaryFragmentMapBannerHealthyKeepsNeutral: map mode with an EMPTY
// warning keeps the neutral info banner (the red branch must not fire on
// healthy clusters).
func TestSummaryFragmentMapBannerHealthyKeepsNeutral(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10), Engine: "map"})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ui/fragments/summary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "map engine — admission stats unavailable")
	assert.Contains(t, body, `role="status"`)
	assert.NotContains(t, body, `banner-danger`)
}

// TestSettingsPageRedBannerLive: the Settings page surfaces the compatibility
// warning the same way the overview does — red banner, persistent.
func TestSettingsPageRedBannerLive(t *testing.T) {
	const warn = "ENGINE_MODE=map but this cluster does not serve admissionregistration.k8s.io/v1"
	srv := New(Deps{Stats: stats.NewEngine(10), Engine: "map", EngineWarning: warn})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?page=settings", nil))
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, `class="banner banner-danger"`)
	assert.Contains(t, body, `role="alert"`)
	assert.Contains(t, body, warn)
	assert.NotContains(t, body, "admission is enforced by network policy", "neutral map banner replaced")
}

// TestLayoutEngineBadgeFollowsMode: the shell header's engine badge reports
// the same value as /api/summary — no webhook/map split-brain between header
// and pages.
func TestLayoutEngineBadgeFollowsMode(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10), Engine: "map"})
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `<span class="engine-badge">map</span>`)

	srv = New(Deps{Stats: stats.NewEngine(10)})
	w = httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `<span class="engine-badge">webhook</span>`)
}

// TestTask6PagesRenderWithoutDeps: cold start (nil bundle reader, empty
// audit) — every new page still renders 200, degrading to its empty states.
func TestTask6PagesRenderWithoutDeps(t *testing.T) {
	srv := New(Deps{Stats: stats.NewEngine(10)})
	for _, page := range []string{"bundle", "events", "audit", "settings"} {
		w := httptest.NewRecorder()
		srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/?page="+page, nil))
		assert.Equal(t, http.StatusOK, w.Code, "?page=%s must render on cold start", page)
	}
}

// --- Task 7: page titles, theme toggle, a11y pass ---

// TestIndexPageTitles covers the page-title contract (task brief item 2):
// every nav page renders "<Label> · kubetrust" as document.title and as the
// header h1 — exactly one h1 per page (headings hierarchy). Navigation is
// full-page GETs, so the server-rendered title is the sync mechanism; the
// sidebar's aria-current follows the selected page.
func TestIndexPageTitles(t *testing.T) {
	e := newTestEnv(t, false)
	for _, tc := range []struct{ page, label string }{
		{"", "Overview"},
		{"overview", "Overview"},
		{"namespaces", "Namespaces"},
		{"workloads", "Workloads"},
		{"bundle", "Trust Bundle"},
		{"events", "Events"},
		{"audit", "Audit"},
		{"settings", "Settings"},
	} {
		t.Run("page="+tc.page, func(t *testing.T) {
			path := "/"
			if tc.page != "" {
				path = "/?page=" + tc.page
			}
			w := e.getRaw(t, path)
			require.Equal(t, http.StatusOK, w.Code)
			body := w.Body.String()

			assert.Contains(t, body, "<title>"+tc.label+" · kubetrust</title>",
				"document.title must be %q", tc.label+" · kubetrust")
			assert.Equal(t, 1, strings.Count(body, "<h1"), "exactly one h1 per page")
			assert.Contains(t, body, `<h1 class="page-title">`+tc.label+"</h1>",
				"the header h1 names the page")

			// Sidebar active state stays server-rendered and correct.
			for _, p := range []string{"overview", "namespaces", "workloads", "bundle", "events", "audit", "settings"} {
				re := regexp.MustCompile(`href="/\?page=` + p + `"[^>]*aria-current="page"`)
				if p == tc.page || (tc.page == "" && p == "overview") {
					assert.True(t, re.MatchString(body), "%s must be the active nav item", p)
				} else {
					assert.False(t, re.MatchString(body), "%s must not be active", p)
				}
			}
		})
	}
}

// TestThemeToggleAccessibility covers the theme-toggle contract (task brief
// item 1): the button renders the dark default (aria-pressed="true",
// "Switch to light theme" — dark is the 2026-11-15 palette-revision default),
// the inline sync script flips both aria-pressed and aria-label for both
// themes and persists the choice, and the pre-paint bootstrap sits in <head>
// so a persisted theme applies before first paint (no flash). Also covers the
// skip link (brief item 4): it targets the content main, which is focusable
// via tabindex="-1".
func TestThemeToggleAccessibility(t *testing.T) {
	e := newTestEnv(t, false)
	body := e.getRaw(t, "/").Body.String()

	// Default (dark) state matches the markup so first paint and the
	// accessibility tree agree before the sync script runs.
	assert.Contains(t, body,
		`<button id="theme-toggle" class="icon-btn" type="button" aria-pressed="true" aria-label="Switch to light theme">`)

	// The sync script updates both attributes for both themes and persists.
	assert.Contains(t, body, `btn.setAttribute("aria-pressed", dark ? "true" : "false");`)
	assert.Contains(t, body, `btn.setAttribute("aria-label", dark ? "Switch to light theme" : "Switch to dark theme");`)
	assert.Contains(t, body, `localStorage.setItem("kubetrust-theme", next)`)

	// Pre-paint bootstrap: in <head>, reading the persisted theme before the
	// body (and its first paint) exist.
	head := strings.SplitN(body, "</head>", 2)[0]
	assert.Contains(t, head, "kubetrust-theme", "bootstrap must read the persisted key in <head>")
	assert.Contains(t, head, "document.documentElement.dataset.theme")

	// Skip-to-content target: the content main is programmatically focusable.
	assert.Contains(t, body, `<a class="skip-link" href="#content">Skip to content</a>`)
	assert.Regexp(t, `<main id="content"[^>]*tabindex="-1"`, body)
}

// TestMotionAndColorSchemeTokens pins the reduced-motion and theme-scheme
// contract at the asset level (task brief item 5): prefers-reduced-motion
// collapses the duration tokens and disables the shimmer/spin feedback
// animations; the drawer slides via a CSS transform transition (no JS-driven
// animation to bypass it); color-scheme follows the theme so native controls
// match in dark mode.
func TestMotionAndColorSchemeTokens(t *testing.T) {
	e := newTestEnv(t, false)

	tokens := e.getRaw(t, "/static/tokens.css").Body.String()
	assert.Contains(t, tokens, "@media (prefers-reduced-motion: reduce)")
	assert.Contains(t, tokens, "--dur-fast: 1ms")
	assert.Contains(t, tokens, "--dur-base: 1ms")

	base := e.getRaw(t, "/static/base.css").Body.String()
	assert.Contains(t, base, "color-scheme: light")
	assert.Contains(t, base, "color-scheme: dark")
	assert.Contains(t, base, "transition: transform var(--dur-base) var(--ease-out)",
		"the drawer slide is a CSS transform transition")
	assert.Contains(t, base, "@media (prefers-reduced-motion: reduce)",
		"shimmer/spin collapse under reduced motion")
}

// TestQaPassCssContracts pins the phase-3 live-QA CSS fixes at the asset
// level: the events filter bar gets the workloads filterbar's breathing room
// with labels that cannot clip and chips that tighten at narrow widths; the
// countdown fill must not animate width (layout thrash — detector finding);
// the settings stat cards cannot have a track inflated by an unbreakable
// value, which would clip the last card.
func TestQaPassCssContracts(t *testing.T) {
	e := newTestEnv(t, false)
	base := e.getRaw(t, "/static/base.css").Body.String()

	// Events filter bar (QA finding): padding + hairline like .wl-filterbar,
	// group labels that never clip mid-word, chip groups that wrap as a unit,
	// and tighter chip padding at narrow widths.
	assert.Regexp(t, `(?s)\.ev-filterbar \{[^}]*padding: var\(--space-2\) var\(--space-3\)`, base,
		"the events filter bar matches the workloads filterbar treatment")
	assert.Regexp(t, `(?s)\.ev-filterbar \.ev-filter-label \{[^}]*white-space: nowrap`, base,
		"the three group labels must not clip at 1280px")
	assert.Contains(t, base, `.ev-filterbar > [role="group"]`,
		"chip groups wrap as a unit instead of squeezing their label")
	assert.Contains(t, base, "@media (max-width: 1280px)",
		"chip padding shrinks at narrow widths")

	// Countdown fill (QA finding): the bar is server-rendered at its final
	// width — animating width only layout-thrashes (detector: layout-transition).
	assert.NotContains(t, base, "transition: width",
		"no width animation on the countdown fill (or anywhere else)")

	// Settings stat cards (QA finding): an unbreakable value must never
	// inflate its grid track and clip the last card.
	assert.Regexp(t, `(?s)\.stat-card \{[^}]*min-width: 0`, base,
		"stat-card tracks stay at their fr share regardless of content")
}
