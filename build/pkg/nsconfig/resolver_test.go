package nsconfig

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func enabledNS(name, exclusions string) *corev1.Namespace {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   name,
		Labels: map[string]string{LabelEnabled: LabelValueEnabled},
	}}
	if exclusions != "" {
		ns.Annotations = map[string]string{AnnotExclusions: exclusions}
	}
	return ns
}

func TestClientResolverSettings(t *testing.T) {
	cl := fake.NewSimpleClientset(
		enabledNS("prod", "Deployment/payments"),
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}},
	)
	r := NewClientResolver(cl, time.Minute)

	s, err := r.Settings(context.Background(), "prod")
	require.NoError(t, err)
	assert.True(t, s.Enabled)
	assert.Equal(t, []Exclusion{{Kind: "Deployment", Pattern: "payments"}}, s.Exclusions)

	s, err = r.Settings(context.Background(), "dev")
	require.NoError(t, err)
	assert.False(t, s.Enabled)
}

func TestClientResolverCaches(t *testing.T) {
	cl := fake.NewSimpleClientset(enabledNS("prod", "Deployment/payments"))
	r := NewClientResolver(cl, time.Minute)

	first, err := r.Settings(context.Background(), "prod")
	require.NoError(t, err)

	// Mutate the namespace behind the cache's back.
	ns, _ := cl.CoreV1().Namespaces().Get(context.Background(), "prod", metav1.GetOptions{})
	ns.Annotations[AnnotExclusions] = "Deployment/other"
	_, _ = cl.CoreV1().Namespaces().Update(context.Background(), ns, metav1.UpdateOptions{})

	second, err := r.Settings(context.Background(), "prod")
	require.NoError(t, err)
	assert.Equal(t, first, second, "TTL cache must serve the stale value")
}

func TestClientResolverExpiry(t *testing.T) {
	cl := fake.NewSimpleClientset(enabledNS("prod", "Deployment/payments"))
	r := NewClientResolver(cl, 10*time.Millisecond)

	_, err := r.Settings(context.Background(), "prod")
	require.NoError(t, err)
	time.Sleep(20 * time.Millisecond)

	ns, _ := cl.CoreV1().Namespaces().Get(context.Background(), "prod", metav1.GetOptions{})
	ns.Annotations[AnnotExclusions] = "Deployment/other"
	_, _ = cl.CoreV1().Namespaces().Update(context.Background(), ns, metav1.UpdateOptions{})

	s, err := r.Settings(context.Background(), "prod")
	require.NoError(t, err)
	assert.Equal(t, []Exclusion{{Kind: "Deployment", Pattern: "other"}}, s.Exclusions)
}

func TestClientResolverFailOpen(t *testing.T) {
	cl := fake.NewSimpleClientset()
	cl.PrependReactor("get", "namespaces", func(action k8stesting.Action) (bool, k8sruntime.Object, error) {
		// return an error to simulate API unavailability
		return true, nil, fmt.Errorf("etcd is on fire")
	})
	r := NewClientResolver(cl, time.Minute)

	s, err := r.Settings(context.Background(), "prod")
	require.NoError(t, err, "resolver errors surface to caller as fail-open signal")
	assert.True(t, s.Enabled, "fail-open: webhook only receives enabled namespaces")
	assert.Empty(t, s.Exclusions)
	assert.NotEmpty(t, s.Warnings)
}
