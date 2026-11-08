package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
	admissionv1 "k8s.io/api/admission/v1"
	"k8s.io/apimachinery/pkg/types"
)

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
