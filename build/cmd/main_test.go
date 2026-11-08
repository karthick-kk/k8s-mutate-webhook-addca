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

func TestHealthz(t *testing.T) {
	srv := &server{}
	w := httptest.NewRecorder()
	srv.handleHealthz(w, httptest.NewRequest("GET", "/healthz", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "ok", w.Body.String())
}
