package dashboard

import (
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
)

// restartedAtAnnotation is the rollout-restart marker (spec §10.2).
const restartedAtAnnotation = "kubectl.kubernetes.io/restartedAt"

// requireMethod enforces the expected verb for a write endpoint. The read
// handlers have no method filtering (ServeMux dispatches every verb), so each
// write route enforces its own: a mismatch answers 405 with the Allow header.
func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed,
		fmt.Sprintf("method %s not allowed: use %s", r.Method, method))
	return false
}

// crossSiteGuard is the spec §12 cross-site-write protection wrapping the two
// mutate subtrees (/api/namespaces/{ns}/{action}, /api/workloads/...). A
// browser write always carries Sec-Fetch-Site and/or Origin, so:
//   - Sec-Fetch-Site present and not same-origin → 403 (form posts send
//     same-site/cross-site; the address bar sends none — GETs only);
//   - else Origin present with a host differing from the request Host → 403.
//
// Same-origin curl/port-forward clients send neither header and pass
// unchanged. Requests carrying a body must declare application/json (charset
// params allowed) → 415 otherwise; bodyless POSTs (enable/disable/restart)
// skip that check but stay covered by the browser headers above.
func crossSiteGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			writeError(w, http.StatusForbidden, "cross-site write rejected")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				writeError(w, http.StatusForbidden, "cross-site write rejected")
				return
			}
		}
		if r.ContentLength != 0 {
			mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mt != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// handleNamespaceMutate dispatches /api/namespaces/{name}/{action}:
// enable|disable → POST, exclusions|mount-paths → PUT.
func (s *Server) handleNamespaceMutate(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/namespaces/")
	name, action, found := strings.Cut(rest, "/")
	if !found || name == "" || action == "" {
		writeError(w, http.StatusNotFound, "unknown namespace action")
		return
	}
	switch action {
	case "enable", "disable":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		s.handleEnableDisable(w, r, name, action)
	case "exclusions", "mount-paths":
		if !requireMethod(w, r, http.MethodPut) {
			return
		}
		s.handleNamespaceAnnotation(w, r, name, action)
	default:
		writeError(w, http.StatusNotFound, "unknown namespace action")
	}
}

// guardWrite is the write gate: read-only mode answers 403 for every
// mutation. action/target name the attempted operation for future logging.
func (s *Server) guardWrite(w http.ResponseWriter, r *http.Request, action, target string) bool {
	if s.deps.ReadOnly {
		writeError(w, http.StatusForbidden, "dashboard is in read-only mode")
		return false
	}
	return true
}

// patchNamespaceEnable sets (enable) or removes (disable) the kubetrust
// namespace label via a strategic-merge patch — the nil value under disable
// deletes the label key — and records the audit entry under the same action
// name the API uses. Shared by the API endpoint and the UI toggle fragment
// (task 4), so both mutate exactly the same way.
func (s *Server) patchNamespaceEnable(r *http.Request, name string, enable bool) error {
	patch := map[string]any{"metadata": map[string]any{
		"labels": map[string]any{nsconfig.LabelEnabled: nsconfig.LabelValueEnabled},
	}}
	action := "namespace.enable"
	if !enable {
		patch["metadata"].(map[string]any)["labels"].(map[string]any)[nsconfig.LabelEnabled] = nil
		action = "namespace.disable"
	}
	raw, _ := json.Marshal(patch)
	if _, err := s.deps.Client.CoreV1().Namespaces().Patch(r.Context(), name,
		types.StrategicMergePatchType, raw, metav1.PatchOptions{}); err != nil {
		return err
	}
	s.audit.Record(action, name, remoteIP(r))
	return nil
}

// writePatchError maps a namespace patch failure to its API error contract:
// a missing namespace is 404, every other upstream failure is 502 bad gateway
// (never a 500 — fail-open read rule).
func writePatchError(w http.ResponseWriter, name string, err error) {
	if apierrors.IsNotFound(err) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("namespace %q not found", name))
		return
	}
	writeError(w, http.StatusBadGateway, fmt.Sprintf("patch failed: %v", err))
}

// handleEnableDisable answers the API's enable/disable endpoint.
func (s *Server) handleEnableDisable(w http.ResponseWriter, r *http.Request, name, action string) {
	if !s.guardWrite(w, r, "namespace."+action, name) {
		return
	}
	if err := s.patchNamespaceEnable(r, name, action == "enable"); err != nil {
		writePatchError(w, name, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleNamespaceAnnotation validates and writes the exclusions or mount-paths
// annotation. Validation round-trips through the exact parsers the webhook
// enforces, so anything accepted here parses at admission time. Clearing
// exclusions ({"entries": []}) removes the annotation key instead of leaving
// an empty string; an empty mount-paths array is rejected (same rule as the
// parser: "no mounts" is exclusion's job, not this annotation's).
func (s *Server) handleNamespaceAnnotation(w http.ResponseWriter, r *http.Request, name, action string) {
	if !s.guardWrite(w, r, "namespace."+action, name) {
		return
	}
	var body map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	var annotValue string
	switch action {
	case "exclusions":
		// body["entries"] is the raw JSON of the entries value itself, so it
		// decodes into the slice directly (the brief's struct form would
		// reject every valid array as a type error).
		var entries []string
		if err := json.Unmarshal(body["entries"], &entries); err != nil {
			writeError(w, http.StatusBadRequest, "entries must be an array of strings")
			return
		}
		joined := strings.Join(entries, ",")
		if _, err := nsconfig.ParseExclusions(joined); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid exclusion entries: %v", err))
			return
		}
		annotValue = joined
	case "mount-paths":
		var paths []nsconfig.MountPath
		if err := json.Unmarshal(body["paths"], &paths); err != nil {
			writeError(w, http.StatusBadRequest, "paths must be an array of {mountPath, subPath?}")
			return
		}
		rawArr, _ := json.Marshal(paths)
		if _, err := nsconfig.ParseMountPaths(string(rawArr)); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid mount paths: %v", err))
			return
		}
		annotValue = string(rawArr)
	}
	var patchValue any = annotValue
	if action == "exclusions" && annotValue == "" {
		patchValue = nil // strategic-merge null removes the annotation
	}
	patch := map[string]any{"metadata": map[string]any{
		"annotations": map[string]any{annotationKey(action): patchValue},
	}}
	raw, _ := json.Marshal(patch)
	if _, err := s.deps.Client.CoreV1().Namespaces().Patch(r.Context(), name,
		types.StrategicMergePatchType, raw, metav1.PatchOptions{}); err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("namespace %q not found", name))
			return
		}
		writeError(w, http.StatusBadGateway, fmt.Sprintf("patch failed: %v", err))
		return
	}
	s.audit.Record("namespace."+action, name, remoteIP(r))
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// annotationKey maps a namespace action to its kubetrust annotation key.
func annotationKey(action string) string {
	if action == "exclusions" {
		return nsconfig.AnnotExclusions
	}
	return nsconfig.AnnotMountPaths
}

// handleWorkloadAction dispatches /api/workloads/{kind}/{ns}/{name}/{action}.
// Only rollout restarts on the three app/v1 controllers that own pod
// templates are supported (spec §10.2): the patch stamps the restartedAt
// annotation, and last-write-wins means no optimistic-concurrency retry.
func (s *Server) handleWorkloadAction(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/workloads/")
	parts := strings.Split(rest, "/")
	if len(parts) != 4 || parts[3] != "restart" {
		writeError(w, http.StatusNotFound, "unknown workload action")
		return
	}
	kind, nsName, name := parts[0], parts[1], parts[2]
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if !s.guardWrite(w, r, "workload.restart", kind+"/"+nsName+"/"+name) {
		return
	}
	switch kind {
	case "Deployment", "StatefulSet", "DaemonSet":
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("restart is not supported for %s (only Deployment, StatefulSet, DaemonSet)", kind))
		return
	}
	patch := map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
		"annotations": map[string]any{restartedAtAnnotation: time.Now().UTC().Format(time.RFC3339)},
	}}}}
	raw, _ := json.Marshal(patch)
	var err error
	switch kind {
	case "Deployment":
		_, err = s.deps.Client.AppsV1().Deployments(nsName).Patch(r.Context(), name, types.StrategicMergePatchType, raw, metav1.PatchOptions{})
	case "StatefulSet":
		_, err = s.deps.Client.AppsV1().StatefulSets(nsName).Patch(r.Context(), name, types.StrategicMergePatchType, raw, metav1.PatchOptions{})
	case "DaemonSet":
		_, err = s.deps.Client.AppsV1().DaemonSets(nsName).Patch(r.Context(), name, types.StrategicMergePatchType, raw, metav1.PatchOptions{})
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("%s %s/%s not found", kind, nsName, name))
			return
		}
		writeError(w, http.StatusBadGateway, fmt.Sprintf("patch failed: %v", err))
		return
	}
	s.audit.Record("workload.restart", kind+"/"+nsName+"/"+name, remoteIP(r))
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
