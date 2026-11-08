// Package mutate deals with AdmissionReview requests and responses, it takes in the request body and returns a readily converted JSON []byte that can be
// returned from a http Handler w/o needing to further convert or modify it, it also makes testing Mutate() kind of easy w/o need for a fake http server, etc.
package mutate

import (
	"encoding/json"
	"fmt"
	"os"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	nsconfig "github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
)

// Config holds the configuration for CA injection
type Config struct {
	ConfigMapName string
	ConfigMapKey  string
	CertFileName  string
}

// getEnvOrDefault returns environment variable value or default
func getEnvOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// GetConfig returns configuration from environment variables with defaults
func GetConfig() Config {
	return Config{
		ConfigMapName: getEnvOrDefault("CA_CONFIGMAP_NAME", "trust-bundle"),
		ConfigMapKey:  getEnvOrDefault("CA_CONFIGMAP_KEY", "trust-bundle.pem"),
		CertFileName:  getEnvOrDefault("CA_CERT_FILENAME", "ca-certificates.crt"),
	}
}

// MutateWithConfig mutates with custom configuration
func MutateWithConfig(body []byte, verbose bool, config Config) ([]byte, error) {
	resp, _, _, err := MutateWithSettings(body, nsconfig.Settings{Enabled: true}, config)
	return resp, err
}

// Mutate mutates using configuration from environment variables. The settings
// gate is left to MutateWithSettings callers — the legacy entry point always
// applies defaults with no exclusions.
func Mutate(body []byte, verbose bool) ([]byte, error) {
	resp, _, _, err := MutateWithSettings(body, nsconfig.Settings{Enabled: true}, GetConfig())
	return resp, err
}

// volumeName is the injected volume's name and the idempotency key (spec §7).
const volumeName = "ca-certificates"

// DefaultMountPaths mirrors today's two mounts (spec §6.2).
func DefaultMountPaths() []nsconfig.MountPath {
	return []nsconfig.MountPath{
		{MountPath: "/etc/ssl/certs/"},
		{MountPath: "/var/lib/ca-certificates/ca-bundle.pem", SubPath: "ca-certificates.crt"},
	}
}

func volumeValue(cfg Config) map[string]interface{} {
	return map[string]interface{}{
		"name": volumeName,
		"configMap": map[string]interface{}{
			"name":        cfg.ConfigMapName,
			"items":       []map[string]interface{}{{"key": cfg.ConfigMapKey, "path": cfg.CertFileName}},
			"defaultMode": 420,
		},
	}
}

func mountValues(mounts []nsconfig.MountPath) []map[string]interface{} {
	if len(mounts) == 0 {
		mounts = DefaultMountPaths()
	}
	var vals []map[string]interface{}
	for _, m := range mounts {
		v := map[string]interface{}{
			"name":      volumeName,
			"mountPath": m.MountPath,
			"readOnly":  true,
		}
		if m.SubPath != "" {
			v["subPath"] = m.SubPath
		}
		vals = append(vals, v)
	}
	return vals
}

// buildPatches returns JSON-Patch ops adding the CA volume and mounts to the
// target's pod spec. nil means already present (idempotent no-op).
func buildPatches(t *Target, cfg Config, mounts []nsconfig.MountPath) []map[string]interface{} {
	for _, v := range t.PodSpec.Volumes {
		if v.Name == volumeName {
			return nil
		}
	}

	p := []map[string]interface{}{}
	base := t.SpecPath // "/spec" for Pod, "/spec/template/spec", etc.

	if t.PodSpec.Volumes == nil {
		p = append(p, map[string]interface{}{
			"op":    "add",
			"path":  base + "/volumes",
			"value": []corev1.Volume{},
		})
	}
	p = append(p, map[string]interface{}{
		"op":    "add",
		"path":  base + "/volumes/-",
		"value": volumeValue(cfg),
	})

	mountsVal := mountValues(mounts)
	addMounts := func(field string, containers []corev1.Container) {
		for i := range containers {
			cp := fmt.Sprintf("%s/%s/%d", base, field, i)
			if containers[i].VolumeMounts == nil {
				p = append(p, map[string]interface{}{
					"op":    "add",
					"path":  cp + "/volumeMounts",
					"value": []corev1.VolumeMount{},
				})
			}
			for _, mv := range mountsVal {
				p = append(p, map[string]interface{}{
					"op":    "add",
					"path":  cp + "/volumeMounts/-",
					"value": mv,
				})
			}
		}
	}
	addMounts("initContainers", t.PodSpec.InitContainers)
	addMounts("containers", t.PodSpec.Containers)
	return p
}

// Decision is the mutation outcome: injected (patch added), excluded (matched
// a namespace exclusion), or noop (nothing to patch / disabled namespace).
type Decision string

const (
	DecisionInjected Decision = "injected"
	DecisionExcluded Decision = "excluded"
	DecisionNoop     Decision = "noop"
)

// RequestMeta identifies the admitted object for stats/event recording.
type RequestMeta struct {
	Kind      string
	Name      string
	Namespace string
}

// MutateWithSettings mutates the review honoring namespace settings: excluded
// workloads are allowed unmodified; mount overrides replace default mounts.
// meta is always populated when err == nil (even for excluded/noop).
func MutateWithSettings(body []byte, settings nsconfig.Settings, cfg Config) ([]byte, RequestMeta, Decision, error) {
	// Envelope parse first: settings apply per namespace, and callers need meta
	// even for excluded/noop outcomes.
	admReview := admissionv1.AdmissionReview{}
	if err := json.Unmarshal(body, &admReview); err != nil {
		return nil, RequestMeta{}, "", fmt.Errorf("unmarshaling request failed with %s", err)
	}
	ar := admReview.Request
	if ar == nil {
		return nil, RequestMeta{}, "", nil
	}
	meta := RequestMeta{Kind: ar.Kind.Kind, Name: ar.Name, Namespace: ar.Namespace}

	if settings.Enabled {
		for _, e := range settings.Exclusions {
			if e.Matches(meta.Kind, meta.Name) {
				out, err := respond(admReview, ar, nil, DecisionExcluded)
				return out, meta, DecisionExcluded, err
			}
		}
		tgt, err := ResolveTarget(meta.Kind, ar.Object.Raw)
		if err != nil {
			return nil, meta, "", err
		}
		patches := buildPatches(tgt, cfg, settings.MountPaths)
		d := DecisionInjected
		// nil and zero-length both mean nothing to patch (idempotent no-op)
		if len(patches) == 0 {
			d = DecisionNoop
		}
		out, err := respond(admReview, ar, patches, d)
		return out, meta, d, err
	}

	// Disabled namespaces: allow unmodified (defensive — API server's
	// namespaceSelector already filters these).
	out, err := respond(admReview, ar, nil, DecisionNoop)
	return out, meta, DecisionNoop, err
}

// respond writes an AdmissionReview response, optional patch, and annotation.
func respond(admReview admissionv1.AdmissionReview, ar *admissionv1.AdmissionRequest, patches []map[string]interface{}, d Decision) ([]byte, error) {
	resp := admissionv1.AdmissionResponse{}
	resp.Allowed = true
	resp.UID = ar.UID
	pT := admissionv1.PatchTypeJSONPatch
	resp.PatchType = &pT
	if len(patches) > 0 {
		resp.Patch, _ = json.Marshal(patches)
	}
	// audit annotation keys must be qualified (e.g. "example.com/key");
	// AuditAnnotations is map[string]string in k8s.io/api v0.31.0
	resp.AuditAnnotations = map[string]string{
		"kubetrust.io/decision": string(d),
	}
	resp.Result = &metav1.Status{Status: "Success"}
	admReview.Response = &resp
	return json.Marshal(admReview)
}
