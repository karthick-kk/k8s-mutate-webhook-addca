// Package mutate deals with AdmissionReview requests and responses, it takes in the request body and returns a readily converted JSON []byte that can be
// returned from a http Handler w/o needing to further convert or modify it, it also makes testing Mutate() kind of easy w/o need for a fake http server, etc.
package mutate

import (
	"encoding/json"
	"fmt"
	"log"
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
	return mutateInternal(body, verbose, config)
}

// Mutate mutates using configuration from environment variables
func Mutate(body []byte, verbose bool) ([]byte, error) {
	config := GetConfig()
	return mutateInternal(body, verbose, config)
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

// mutateInternal is the internal mutation logic
func mutateInternal(body []byte, verbose bool, config Config) ([]byte, error) {
	if verbose {
		log.Printf("recv: %s\n", string(body)) // untested section
	}

	// unmarshal request into AdmissionReview struct
	admReview := admissionv1.AdmissionReview{}
	if err := json.Unmarshal(body, &admReview); err != nil {
		return nil, fmt.Errorf("unmarshaling request failed with %s", err)
	}

	responseBody := []byte{}
	ar := admReview.Request
	resp := admissionv1.AdmissionResponse{}

	if ar == nil {
		return responseBody, nil
	}

	// set response options
	resp.Allowed = true
	resp.UID = ar.UID
	pT := admissionv1.PatchTypeJSONPatch
	resp.PatchType = &pT // it's annoying that this needs to be a pointer as you cannot give a pointer to a constant?

	if ar.Kind.Kind == "Pod" || ar.Kind.Kind == "Deployment" || ar.Kind.Kind == "StatefulSet" ||
		ar.Kind.Kind == "DaemonSet" || ar.Kind.Kind == "Job" || ar.Kind.Kind == "CronJob" {
		tgt, err := ResolveTarget(ar.Kind.Kind, ar.Object.Raw)
		if err != nil {
			return nil, err
		}
		if patches := buildPatches(tgt, config, nil); patches != nil {
			resp.Patch, _ = json.Marshal(patches)
			// audit annotation keys must be qualified (e.g. "example.com/key")
			resp.AuditAnnotations = map[string]string{
				"kubetrust.io/decision": "injected",
			}
		} else {
			resp.AuditAnnotations = map[string]string{
				"kubetrust.io/decision": "noop",
			}
		}
	}
	// non-intercepted kinds fall through: allowed unmodified (the webhook
	// should only be configured for our kinds, but must not break if rules drift).

	// Success, of course ;)
	resp.Result = &metav1.Status{
		Status: "Success",
	}

	admReview.Response = &resp
	// back into JSON so we can return the finished AdmissionReview w/ Response directly
	// w/o needing to convert things in the http handler
	responseBody, err := json.Marshal(admReview)
	if err != nil {
		return nil, err // untested section
	}

	if verbose {
		log.Printf("resp: %s\n", string(responseBody)) // untested section
	}

	return responseBody, nil
}
