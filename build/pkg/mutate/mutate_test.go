package mutate

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	admissionv1 "k8s.io/api/admission/v1"

	nsconfig "github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
)

func TestMutatesValidRequest(t *testing.T) {
	rawJSON := `{
		"kind": "AdmissionReview",
		"apiVersion": "admission.k8s.io/v1",
		"request": {
			"uid": "7f0b2891-916f-4ed6-b7cd-27bff1815a8c",
			"kind": {
				"group": "",
				"version": "v1",
				"kind": "Pod"
			},
			"resource": {
				"group": "",
				"version": "v1",
				"resource": "pods"
			},
			"requestKind": {
				"group": "",
				"version": "v1",
				"kind": "Pod"
			},
			"requestResource": {
				"group": "",
				"version": "v1",
				"resource": "pods"
			},
			"namespace": "yolo",
			"operation": "CREATE",
			"userInfo": {
				"username": "kubernetes-admin",
				"groups": [
					"system:masters",
					"system:authenticated"
				]
			},
			"object": {
				"kind": "Pod",
				"apiVersion": "v1",
				"metadata": {
					"name": "c7m",
					"namespace": "yolo",
					"creationTimestamp": null,
					"labels": {
						"name": "c7m"
					},
					"annotations": {
						"kubectl.kubernetes.io/last-applied-configuration": "{\"apiVersion\":\"v1\",\"kind\":\"Pod\",\"metadata\":{\"annotations\":{},\"labels\":{\"name\":\"c7m\"},\"name\":\"c7m\",\"namespace\":\"yolo\"},\"spec\":{\"containers\":[{\"args\":[\"-c\",\"trap \\\"killall sleep\\\" TERM; trap \\\"kill -9 sleep\\\" KILL; sleep infinity\"],\"command\":[\"/bin/bash\"],\"image\":\"centos:7\",\"name\":\"c7m\"}]}}\n"
					}
				},
				"spec": {
					"volumes": [
						{
							"name": "default-token-5z7xl",
							"secret": {
								"secretName": "default-token-5z7xl"
							}
						}
					],
					"containers": [
						{
							"name": "c7m",
							"image": "centos:7",
							"command": [
								"/bin/bash"
							],
							"args": [
								"-c",
								"trap \"killall sleep\" TERM; trap \"kill -9 sleep\" KILL; sleep infinity"
							],
							"resources": {},
							"volumeMounts": [
								{
									"name": "default-token-5z7xl",
									"readOnly": true,
									"mountPath": "/var/run/secrets/kubernetes.io/serviceaccount"
								}
							],
							"terminationMessagePath": "/dev/termination-log",
							"terminationMessagePolicy": "File",
							"imagePullPolicy": "IfNotPresent"
						}
					],
					"restartPolicy": "Always",
					"terminationGracePeriodSeconds": 30,
					"dnsPolicy": "ClusterFirst",
					"serviceAccountName": "default",
					"serviceAccount": "default",
					"securityContext": {},
					"schedulerName": "default-scheduler",
					"tolerations": [
						{
							"key": "node.kubernetes.io/not-ready",
							"operator": "Exists",
							"effect": "NoExecute",
							"tolerationSeconds": 300
						},
						{
							"key": "node.kubernetes.io/unreachable",
							"operator": "Exists",
							"effect": "NoExecute",
							"tolerationSeconds": 300
						}
					],
					"priority": 0,
					"enableServiceLinks": true
				},
				"status": {}
			},
			"oldObject": null,
			"dryRun": false,
			"options": {
				"kind": "CreateOptions",
				"apiVersion": "meta.k8s.io/v1"
			}
		}
	}`
	response, err := Mutate([]byte(rawJSON), false)
	if err != nil {
		t.Errorf("failed to mutate AdmissionRequest %s with error %s", string(response), err)
	}

	r := admissionv1.AdmissionReview{}
	err = json.Unmarshal(response, &r)
	assert.NoError(t, err, "failed to unmarshal with error %s", err)

	rr := r.Response
	assert.Equal(t, `[{"op":"add","path":"/spec/volumes/-","value":{"configMap":{"defaultMode":420,"items":[{"key":"trust-bundle.pem","path":"ca-certificates.crt"}],"name":"trust-bundle"},"name":"ca-certificates"}},{"op":"add","path":"/spec/containers/0/volumeMounts/-","value":{"mountPath":"/etc/ssl/certs/","name":"ca-certificates","readOnly":true}},{"op":"add","path":"/spec/containers/0/volumeMounts/-","value":{"mountPath":"/var/lib/ca-certificates/ca-bundle.pem","name":"ca-certificates","readOnly":true,"subPath":"ca-certificates.crt"}}]`, string(rr.Patch))
	assert.Equal(t, "injected", rr.AuditAnnotations["kubetrust.io/decision"])

}

func TestMutateAdmissionV1Review(t *testing.T) {
	pod := `{"metadata":{"name":"web"},"spec":{"containers":[{"name":"app","image":"nginx"}]}}`
	review := map[string]interface{}{
		"uid":       "test-uid",
		"kind":      map[string]string{"group": "", "version": "v1", "kind": "Pod"},
		"object":    json.RawMessage(pod),
		"operation": "CREATE",
	}
	req, _ := json.Marshal(map[string]interface{}{"request": review})
	out, err := Mutate(req, false)
	require.NoError(t, err)

	var ar admissionv1.AdmissionReview
	require.NoError(t, json.Unmarshal(out, &ar))
	require.NotNil(t, ar.Response)
	assert.Equal(t, admissionv1.PatchTypeJSONPatch, *ar.Response.PatchType)
	assert.Contains(t, string(ar.Response.Patch), "ca-certificates")
}

func TestErrorsOnInvalidJson(t *testing.T) {
	rawJSON := `Wut ?`
	_, err := Mutate([]byte(rawJSON), false)
	if err == nil {
		t.Error("did not fail when sending invalid json")
	}
}

func TestErrorsOnInvalidPod(t *testing.T) {
	rawJSON := `{
		"request": {
			"kind": {
				"group": "",
				"version": "v1",
				"kind": "Pod"
			},
			"object": 111
		}
	}`
	_, err := Mutate([]byte(rawJSON), false)
	if err == nil {
		t.Error("did not fail when sending invalid pod")
	}
}

func TestBuildPatchesAllKinds(t *testing.T) {
	cases := []struct {
		kind        string
		obj         string
		wantVolPath string
		wantMntPath string // first container's first mount op path
	}{
		{"Pod", `{"spec":{"containers":[{"name":"a"}]}}`, "/spec/volumes", "/spec/containers/0/volumeMounts"},
		{"Deployment", `{"spec":{"template":{"spec":{"containers":[{"name":"a"}]}}}}`, "/spec/template/spec/volumes", "/spec/template/spec/containers/0/volumeMounts"},
		{"StatefulSet", `{"spec":{"template":{"spec":{"containers":[{"name":"a"}]}}}}`, "/spec/template/spec/volumes", "/spec/template/spec/containers/0/volumeMounts"},
		{"DaemonSet", `{"spec":{"template":{"spec":{"containers":[{"name":"a"}]}}}}`, "/spec/template/spec/volumes", "/spec/template/spec/containers/0/volumeMounts"},
		{"Job", `{"spec":{"template":{"spec":{"containers":[{"name":"a"}]}}}}`, "/spec/template/spec/volumes", "/spec/template/spec/containers/0/volumeMounts"},
		{"CronJob", `{"spec":{"jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"a"}]}}}}}}`, "/spec/jobTemplate/spec/template/spec/volumes", "/spec/jobTemplate/spec/template/spec/containers/0/volumeMounts"},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			tgt, err := ResolveTarget(tc.kind, []byte(tc.obj))
			require.NoError(t, err)
			patches := buildPatches(tgt, Config{ConfigMapName: "trust-bundle", ConfigMapKey: "trust-bundle.pem", CertFileName: "ca-certificates.crt"}, nil)
			require.NotEmpty(t, patches)
			// volume op present (add or ensure-array then add)
			foundVol := false
			for _, p := range patches {
				if strings.HasSuffix(fmt.Sprint(p["path"]), "/volumes/-") {
					foundVol = true
					vol := p["value"].(map[string]interface{})
					assert.Equal(t, "ca-certificates", vol["name"])
					cm := vol["configMap"].(map[string]interface{})
					assert.Equal(t, "trust-bundle", cm["name"])
				}
			}
			assert.True(t, foundVol, "no volume patch for %s", tc.kind)
			// container mount ops present: check the first mount op at the
			// first container's path (default mounts emit two ops at that path)
			foundMnt := false
			for _, p := range patches {
				if p["path"] == tc.wantMntPath+"/-" {
					foundMnt = true
					m := p["value"].(map[string]interface{})
					assert.Equal(t, "ca-certificates", m["name"])
					assert.Equal(t, "/etc/ssl/certs/", m["mountPath"])
					break
				}
			}
			assert.True(t, foundMnt, "no container mount patch for %s", tc.kind)
		})
	}
}

func TestBuildPatchesIdempotent(t *testing.T) {
	obj := `{"spec":{"volumes":[{"name":"ca-certificates","configMap":{"name":"other"}}],"containers":[{"name":"a"}]}}`
	tgt, err := ResolveTarget("Pod", []byte(obj))
	require.NoError(t, err)
	patches := buildPatches(tgt, Config{}, nil)
	assert.Empty(t, patches, "existing ca-certificates volume must be a no-op")
}

func TestBuildPatchesMountOverrides(t *testing.T) {
	tgt, _ := ResolveTarget("Pod", []byte(`{"spec":{"containers":[{"name":"a"}]}}`))
	mounts := []nsconfig.MountPath{
		{MountPath: "/custom/ca/"},
		{MountPath: "/opt/app/ca.pem", SubPath: "ca-certificates.crt"},
	}
	patches := buildPatches(tgt, Config{}, mounts)

	var got []map[string]interface{}
	for _, p := range patches {
		if strings.HasPrefix(fmt.Sprint(p["path"]), "/spec/containers/0/volumeMounts") {
			if v, ok := p["value"].(map[string]interface{}); ok {
				got = append(got, v)
			}
		}
	}
	require.Len(t, got, 2)
	assert.Equal(t, "/custom/ca/", got[0]["mountPath"])
	assert.NotContains(t, got[0], "subPath")
	assert.Equal(t, "/opt/app/ca.pem", got[1]["mountPath"])
	assert.Equal(t, "ca-certificates.crt", got[1]["subPath"])
	for _, m := range got {
		assert.Equal(t, true, m["readOnly"])
	}
}

func TestBuildPatchesInitContainers(t *testing.T) {
	tgt, _ := ResolveTarget("Pod", []byte(`{"spec":{"initContainers":[{"name":"init"}],"containers":[{"name":"a"}]}}`))
	patches := buildPatches(tgt, Config{}, nil)
	found := false
	for _, p := range patches {
		if p["path"] == "/spec/initContainers/0/volumeMounts/-" {
			found = true
		}
	}
	assert.True(t, found, "init containers must receive the mount")
}

func TestBuildPatchesEnsuresArrays(t *testing.T) {
	// Template spec with no volumes and no containers: the volumes-array
	// ensure op must still be emitted; container loops simply don't run.
	tgt, err := ResolveTarget("Deployment", []byte(`{"spec":{"template":{"spec":{}}}}`))
	require.NoError(t, err)
	patches := buildPatches(tgt, Config{}, nil)
	found := false
	for _, p := range patches {
		if p["path"] == "/spec/template/spec/volumes" && p["op"] == "add" {
			found = true
		}
	}
	assert.True(t, found, "must ensure volumes array exists before appending")
}

func admissionReq(t *testing.T, kind, name, ns, obj string) []byte {
	t.Helper()
	req, err := json.Marshal(map[string]interface{}{
		"request": map[string]interface{}{
			"uid":       "uid-" + name,
			"name":      name,
			"namespace": ns,
			"kind":      map[string]string{"group": "", "version": "v1", "kind": kind},
			"object":    json.RawMessage(obj),
			"operation": "CREATE",
		},
	})
	require.NoError(t, err)
	return req
}

func TestMutateWithSettingsExcluded(t *testing.T) {
	body := admissionReq(t, "Deployment", "payments", "prod",
		`{"metadata":{"name":"payments","namespace":"prod"},"spec":{"template":{"spec":{"containers":[{"name":"a"}]}}}}`)
	settings := nsconfig.Settings{
		Enabled:    true,
		Exclusions: []nsconfig.Exclusion{{Kind: "Deployment", Pattern: "payments"}},
	}
	resp, meta, decision, err := MutateWithSettings(body, settings, Config{})
	require.NoError(t, err)
	assert.Equal(t, DecisionExcluded, decision)
	assert.Equal(t, RequestMeta{Kind: "Deployment", Name: "payments", Namespace: "prod"}, meta)

	var ar admissionv1.AdmissionReview
	require.NoError(t, json.Unmarshal(resp, &ar))
	assert.True(t, ar.Response.Allowed)
	assert.Nil(t, ar.Response.Patch, "excluded workload must be unmodified")
}

func TestMutateWithSettingsGlobExcluded(t *testing.T) {
	body := admissionReq(t, "Job", "nightly-2026-11-08", "prod",
		`{"metadata":{"name":"nightly-2026-11-08"},"spec":{"template":{"spec":{"containers":[{"name":"a"}]}}}}`)
	settings := nsconfig.Settings{
		Enabled:    true,
		Exclusions: []nsconfig.Exclusion{{Kind: "Job", Pattern: "nightly-*"}},
	}
	_, _, decision, err := MutateWithSettings(body, settings, Config{})
	require.NoError(t, err)
	assert.Equal(t, DecisionExcluded, decision)
}

func TestMutateWithSettingsInjectedMeta(t *testing.T) {
	body := admissionReq(t, "CronJob", "nightly", "prod",
		`{"metadata":{"name":"nightly"},"spec":{"jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"a"}]}}}}}}`)
	settings := nsconfig.Settings{Enabled: true}
	resp, meta, decision, err := MutateWithSettings(body, settings,
		Config{ConfigMapName: "trust-bundle", ConfigMapKey: "trust-bundle.pem", CertFileName: "ca-certificates.crt"})
	require.NoError(t, err)
	assert.Equal(t, DecisionInjected, decision)
	assert.Equal(t, RequestMeta{Kind: "CronJob", Name: "nightly", Namespace: "prod"}, meta)
	assert.Contains(t, string(resp), "jobTemplate")
}

func TestMutateWithSettingsNoop(t *testing.T) {
	body := admissionReq(t, "Pod", "p", "prod",
		`{"metadata":{"name":"p"},"spec":{"volumes":[{"name":"ca-certificates"}],"containers":[{"name":"a"}]}}`)
	resp, _, decision, err := MutateWithSettings(body, nsconfig.Settings{Enabled: true}, Config{})
	require.NoError(t, err)
	assert.Equal(t, DecisionNoop, decision)

	var ar admissionv1.AdmissionReview
	require.NoError(t, json.Unmarshal(resp, &ar))
	assert.Nil(t, ar.Response.Patch, "noop must not serialize a patch")
}

// Disabled namespaces allow unmodified (defensive — the API server's
// namespaceSelector already filters these), but callers still get meta.
func TestMutateWithSettingsDisabledNamespace(t *testing.T) {
	body := admissionReq(t, "Pod", "p", "default",
		`{"metadata":{"name":"p"},"spec":{"containers":[{"name":"a"}]}}`)
	resp, meta, decision, err := MutateWithSettings(body, nsconfig.Settings{}, Config{})
	require.NoError(t, err)
	assert.Equal(t, DecisionNoop, decision)
	assert.Equal(t, RequestMeta{Kind: "Pod", Name: "p", Namespace: "default"}, meta)

	var ar admissionv1.AdmissionReview
	require.NoError(t, json.Unmarshal(resp, &ar))
	assert.True(t, ar.Response.Allowed)
	assert.Nil(t, ar.Response.Patch, "disabled namespace must be unmodified")
}

// Settings mount overrides replace the default mounts end to end.
func TestMutateWithSettingsMountOverrides(t *testing.T) {
	body := admissionReq(t, "Pod", "p", "prod",
		`{"metadata":{"name":"p"},"spec":{"containers":[{"name":"a"}]}}`)
	settings := nsconfig.Settings{
		Enabled:    true,
		MountPaths: []nsconfig.MountPath{{MountPath: "/custom/ca/"}},
	}
	resp, _, decision, err := MutateWithSettings(body, settings, Config{})
	require.NoError(t, err)
	assert.Equal(t, DecisionInjected, decision)

	var ar admissionv1.AdmissionReview
	require.NoError(t, json.Unmarshal(resp, &ar))
	require.NotNil(t, ar.Response.Patch)
	assert.NotContains(t, string(ar.Response.Patch), "/etc/ssl/certs/")
	assert.Contains(t, string(ar.Response.Patch), `"/custom/ca/"`)
}
