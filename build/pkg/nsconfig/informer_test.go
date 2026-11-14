package nsconfig

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"
)

func nsFixture(name, labelValue, exclusions string) *corev1.Namespace {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if labelValue != "" {
		ns.Labels = map[string]string{LabelEnabled: labelValue}
	}
	if exclusions != "" {
		ns.Annotations = map[string]string{AnnotExclusions: exclusions}
	}
	return ns
}

func newSyncedResolver(t *testing.T, objs ...runtime.Object) (*InformerResolver, *fake.Clientset) {
	t.Helper()
	cl := fake.NewSimpleClientset(objs...)
	factory := informers.NewSharedInformerFactory(cl, 0)
	r := NewInformerResolver(factory)
	factory.Start(t.Context().Done())
	require.True(t, r.WaitForCacheSync(t.Context().Done()), "namespace cache must sync")
	return r, cl
}

func TestInformerResolverSettings(t *testing.T) {
	r, _ := newSyncedResolver(t,
		nsFixture("prod", LabelValueEnabled, "Deployment/payments"),
		nsFixture("dev", "", ""),
	)
	s, err := r.Settings(context.Background(), "prod")
	require.NoError(t, err)
	assert.True(t, s.Enabled)
	assert.Equal(t, []Exclusion{{Kind: "Deployment", Pattern: "payments"}}, s.Exclusions)

	s, err = r.Settings(context.Background(), "dev")
	require.NoError(t, err)
	assert.False(t, s.Enabled)
}

func TestInformerResolverLiveUpdates(t *testing.T) {
	r, cl := newSyncedResolver(t, nsFixture("prod", "", ""))
	s, err := r.Settings(context.Background(), "prod")
	require.NoError(t, err)
	assert.False(t, s.Enabled)

	// Update through the fake clientset's tracker — informer watch delivers it.
	ns, _ := cl.CoreV1().Namespaces().Get(context.Background(), "prod", metav1.GetOptions{})
	ns.Labels = map[string]string{LabelEnabled: LabelValueEnabled}
	_, _ = cl.CoreV1().Namespaces().Update(context.Background(), ns, metav1.UpdateOptions{})

	assert.Eventually(t, func() bool {
		s, err := r.Settings(context.Background(), "prod")
		return err == nil && s.Enabled
	}, 3*time.Second, 20*time.Millisecond, "informer must deliver the label update")
}

func TestInformerResolverFailOpenOnMiss(t *testing.T) {
	r, _ := newSyncedResolver(t)
	s, err := r.Settings(context.Background(), "ghost")
	require.NoError(t, err, "cache miss must never error (fail-open)")
	assert.True(t, s.Enabled)
	assert.NotEmpty(t, s.Warnings)
}

func TestInformerResolverListNamespaces(t *testing.T) {
	r, _ := newSyncedResolver(t,
		nsFixture("prod", LabelValueEnabled, ""),
		nsFixture("dev", "", ""),
		nsFixture("kube-system", "", ""),
	)
	entries := r.ListNamespaces()
	require.Len(t, entries, 3)
	assert.Equal(t, "dev", entries[0].Name, "sorted by name")
	assert.Equal(t, "kube-system", entries[1].Name)
	assert.Equal(t, "prod", entries[2].Name)
	assert.True(t, entries[2].Settings.Enabled)
}
