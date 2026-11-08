package mutate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestResolveTarget(t *testing.T) {
	cases := []struct {
		kind     string
		obj      string
		wantPath string
	}{
		{
			kind:     "Pod",
			obj:      `{"metadata":{"name":"p"},"spec":{"containers":[{"name":"a","image":"nginx"}]}}`,
			wantPath: "/spec",
		},
		{
			kind:     "Deployment",
			obj:      `{"metadata":{"name":"d"},"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}`,
			wantPath: "/spec/template/spec",
		},
		{
			kind:     "StatefulSet",
			obj:      `{"metadata":{"name":"s"},"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}`,
			wantPath: "/spec/template/spec",
		},
		{
			kind:     "DaemonSet",
			obj:      `{"metadata":{"name":"ds"},"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}`,
			wantPath: "/spec/template/spec",
		},
		{
			kind:     "Job",
			obj:      `{"metadata":{"name":"j"},"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}`,
			wantPath: "/spec/template/spec",
		},
		{
			kind:     "CronJob",
			obj:      `{"metadata":{"name":"c"},"spec":{"jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}}}`,
			wantPath: "/spec/jobTemplate/spec/template/spec",
		},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			tgt, err := ResolveTarget(tc.kind, []byte(tc.obj))
			require.NoError(t, err)
			assert.Equal(t, tc.kind, tgt.Kind)
			assert.Equal(t, tc.wantPath, tgt.SpecPath)
			assert.NotEmpty(t, tgt.PodSpec.Containers)
		})
	}

	t.Run("unknown kind", func(t *testing.T) {
		_, err := ResolveTarget("ConfigMap", []byte(`{}`))
		assert.Error(t, err)
	})

	t.Run("bad object", func(t *testing.T) {
		_, err := ResolveTarget("Pod", []byte(`{not-json`))
		assert.Error(t, err)
	})

	t.Run("resolved pod spec is addressable", func(t *testing.T) {
		tgt, err := ResolveTarget("Deployment", []byte(`{"spec":{"template":{"spec":{"containers":[{"name":"a"}]}}}}`))
		require.NoError(t, err)
		var ps *corev1.PodSpec = tgt.PodSpec
		assert.NotNil(t, ps)
	})
}
