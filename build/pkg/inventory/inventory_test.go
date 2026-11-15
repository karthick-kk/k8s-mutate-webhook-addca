package inventory

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
)

const bundleCM = "trust-bundle"

func enabledNS(name string, exclusions ...string) *corev1.Namespace {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   name,
		Labels: map[string]string{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled},
	}}
	if len(exclusions) > 0 {
		ns.Annotations = map[string]string{nsconfig.AnnotExclusions: joinEntries(exclusions)}
	}
	return ns
}

func joinEntries(entries []string) string {
	out := ""
	for i, e := range entries {
		if i > 0 {
			out += ","
		}
		out += e
	}
	return out
}

// protectedVol returns the volume the webhook injects.
func protectedVol() corev1.Volume {
	return corev1.Volume{Name: "ca-certificates", VolumeSource: corev1.VolumeSource{
		ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: bundleCM}},
	}}
}

func deployment(name, ns string, withVolume bool) *appsv1.Deployment {
	spec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}}
	if withVolume {
		spec.Volumes = []corev1.Volume{protectedVol()}
	}
	return &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, CreationTimestamp: metav1.Now()},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: spec}}}
}

func statefulset(name, ns string, withVolume bool) *appsv1.StatefulSet {
	spec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}}
	if withVolume {
		spec.Volumes = []corev1.Volume{protectedVol()}
	}
	return &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, CreationTimestamp: metav1.Now()},
		Spec: appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: spec}}}
}

func daemonset(name, ns string, withVolume bool) *appsv1.DaemonSet {
	spec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}}
	if withVolume {
		spec.Volumes = []corev1.Volume{protectedVol()}
	}
	return &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, CreationTimestamp: metav1.Now()},
		Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: spec}}}
}

func job(name, ns string, withVolume bool) *batchv1.Job {
	spec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}}
	if withVolume {
		spec.Volumes = []corev1.Volume{protectedVol()}
	}
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, CreationTimestamp: metav1.Now()},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: spec}}}
}

func cronjob(name, ns string, withVolume bool) *batchv1.CronJob {
	spec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}}
	if withVolume {
		spec.Volumes = []corev1.Volume{protectedVol()}
	}
	return &batchv1.CronJob{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, CreationTimestamp: metav1.Now()},
		Spec: batchv1.CronJobSpec{JobTemplate: batchv1.JobTemplateSpec{
			Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: spec}},
		}}}
}

func pod(name, ns string, withVolume bool) *corev1.Pod {
	spec := corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "nginx"}}}
	if withVolume {
		spec.Volumes = []corev1.Volume{protectedVol()}
	}
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: spec}
}

func newInventory(t *testing.T, objs ...runtime.Object) *Inventory {
	t.Helper()
	cl := fake.NewSimpleClientset(objs...)
	factory := informers.NewSharedInformerFactory(cl, 0)
	eng := stats.NewEngine(100)
	inv := NewInventory(factory, bundleCM, eng)
	factory.Start(t.Context().Done())
	require.True(t, inv.WaitForCacheSync(t.Context().Done()), "caches must sync")
	return inv
}

// findStatus scans the current workload snapshot for the named workload.
func findStatus(t *testing.T, inv *Inventory, kind, name, ns string) Status {
	t.Helper()
	for _, w := range inv.Workloads() {
		if w.Kind == kind && w.Name == name && w.Namespace == ns {
			return w.Status
		}
	}
	return ""
}

func TestClassifyAllKinds(t *testing.T) {
	inv := newInventory(t,
		enabledNS("prod"),
		deployment("web", "prod", true),
		statefulset("db", "prod", true),
		daemonset("agent", "prod", false),
		job("sync", "prod", false),
		cronjob("nightly", "prod", true),
	)
	byKind := map[string]Status{}
	for _, w := range inv.Workloads() {
		byKind[w.Kind] = w.Status
	}
	assert.Equal(t, StatusProtected, byKind["Deployment"])
	assert.Equal(t, StatusProtected, byKind["StatefulSet"])
	assert.Equal(t, StatusMissing, byKind["DaemonSet"])
	assert.Equal(t, StatusMissing, byKind["Job"])
	assert.Equal(t, StatusProtected, byKind["CronJob"])
}

func TestDisabledNamespaceOmitted(t *testing.T) {
	inv := newInventory(t,
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}}, // no label
		deployment("web", "dev", false),
	)
	assert.Empty(t, inv.Workloads())
}

func TestExcludedWorkload(t *testing.T) {
	inv := newInventory(t,
		enabledNS("prod", "Deployment/payments"),
		deployment("payments", "prod", false),
		deployment("other", "prod", false),
	)
	for _, w := range inv.Workloads() {
		if w.Name == "payments" {
			assert.Equal(t, StatusExcluded, w.Status)
		} else {
			assert.Equal(t, StatusMissing, w.Status)
		}
	}
}

func TestGlobExclusion(t *testing.T) {
	inv := newInventory(t,
		enabledNS("prod", "Job/nightly-*"),
		job("nightly-2026-11-14", "prod", false),
	)
	require.Len(t, inv.Workloads(), 1)
	assert.Equal(t, StatusExcluded, inv.Workloads()[0].Status)
}

func TestWrongConfigMapIsMissing(t *testing.T) {
	// volume present but pointing at a different configmap → Missing
	inv := newInventory(t,
		enabledNS("prod"),
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "prod"},
			Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				Volumes: []corev1.Volume{{Name: "ca-certificates", VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "other-bundle"}}}}},
			}}}},
	)
	require.Len(t, inv.Workloads(), 1)
	assert.Equal(t, StatusMissing, inv.Workloads()[0].Status)
}

func TestStatusTransitionRecordsEvent(t *testing.T) {
	cl := fake.NewSimpleClientset(enabledNS("prod"), deployment("web", "prod", false))
	factory := informers.NewSharedInformerFactory(cl, 0)
	eng := stats.NewEngine(100)
	inv := NewInventory(factory, bundleCM, eng)
	factory.Start(t.Context().Done())
	require.True(t, inv.WaitForCacheSync(t.Context().Done()))

	assert.Equal(t, StatusMissing, findStatus(t, inv, "Deployment", "web", "prod"))

	// Apply the injection via the fake tracker → informer watch → event.
	d, _ := cl.AppsV1().Deployments("prod").Get(t.Context(), "web", metav1.GetOptions{})
	d.Spec.Template.Spec.Volumes = []corev1.Volume{protectedVol()}
	_, _ = cl.AppsV1().Deployments("prod").Update(t.Context(), d, metav1.UpdateOptions{})

	assert.Eventually(t, func() bool {
		return findStatus(t, inv, "Deployment", "web", "prod") == StatusProtected
	}, 3*time.Second, 20*time.Millisecond)

	// The event is recorded by the informer's handler goroutine, which may lag
	// the store update the Eventually above observes — poll the ring itself.
	var evs []stats.Event
	assert.Eventually(t, func() bool {
		evs = eng.Recent(0, 10)
		return len(evs) == 1
	}, 3*time.Second, 20*time.Millisecond, "exactly one transition event: missing→protected")
	require.Len(t, evs, 1)
	assert.Equal(t, "injected", evs[0].Decision)
	assert.Equal(t, "inventory", evs[0].Engine)
	assert.Equal(t, "Deployment", evs[0].Kind)
	assert.Equal(t, "web", evs[0].Name)
}

func TestPodsSummaryDrift(t *testing.T) {
	inv := newInventory(t,
		enabledNS("prod"),
		pod("has-mount", "prod", true),
		pod("drifty", "prod", false),
	)
	protected, total, drift := inv.PodsSummary(true)
	assert.Equal(t, 1, protected)
	assert.Equal(t, 2, total)
	require.Len(t, drift, 1)
	assert.Equal(t, "drifty", drift[0].Name)
}

func TestCountByStatus(t *testing.T) {
	inv := newInventory(t,
		enabledNS("prod"),
		deployment("web", "prod", true),
		job("sync", "prod", false),
	)
	c := inv.CountByStatus()
	assert.Equal(t, 1, c[StatusProtected])
	assert.Equal(t, 1, c[StatusMissing])
}
