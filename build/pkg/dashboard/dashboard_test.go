package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
	srv := New(Deps{
		Stats: eng, Resolver: resolver, Inventory: inv, Bundle: bundleRdr,
		Client: cl, ReadOnly: readOnly, Registry: prometheus.NewRegistry(),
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
