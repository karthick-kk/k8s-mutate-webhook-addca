# Phase 1 — Core Webhook Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Extend the kubetrust webhook to intercept all workload kinds, honor namespace-scoped exclusions and mount-path overrides, migrate to admission/v1, and record admission decisions in an in-process stats engine.

**Architecture:** The existing pure-JSON patcher (`build/pkg/mutate`) is refactored around a normalized `Target` (any kind → pod spec + JSON path prefix). A new `pkg/nsconfig` derives per-namespace settings (exclusions, mount overrides) from labels/annotations via a client-go resolver with TTL cache. `pkg/stats` holds atomic counters + an event ring buffer consumed by phase 2's dashboard API. `cmd/main.go` wires: envelope parse → resolver → mutate (exclusion check inside) → stats record.

**Tech Stack:** Go 1.25 (module `github.com/karthick-kk/k8s-mutate-webhook-addca`, code under `build/`), `k8s.io/api` + `k8s.io/apimachinery` (existing), `k8s.io/client-go` (new, Task 9), stdlib `net/http`.

**Spec:** `docs/superpowers/specs/2026-11-08-admin-dashboard-design.md` (§5.1 webhook mode, §6 configuration model, §7 admission flow, §8 inventory groundwork, §16 testing).

## Global Constraints

- All Go code lives under `build/`; module path stays `github.com/karthick-kk/k8s-mutate-webhook-addca`.
- Go toolchain 1.25.3 (`build/go.mod`).
- **Fail-open principle** (spec §6.3): malformed annotations or resolver errors never block pod creation — warn and inject normally.
- `failurePolicy: Ignore` in MutatingWebhookConfiguration is preserved (spec §7).
- Annotation keys exactly: `kubetrust.io/exclude-workloads`, `kubetrust.io/mount-paths`; enable label exactly `kubetrust=enabled`.
- Exclusion entry format `Kind/name`, trailing `*` = prefix glob; kinds: Pod, Job, CronJob, Deployment, StatefulSet, DaemonSet.
- Mount-path annotation is a JSON array `[{"mountPath": "...", "subPath": "..."}]`; absent = default two mounts (`/etc/ssl/certs/` dir mount, `/var/lib/ca-certificates/ca-bundle.pem` subPath mount); present = full replacement.
- Injected volume name is exactly `ca-certificates` (idempotency key, spec §7).
- No new CLI flags in phase 1; env vars only (`CA_CONFIGMAP_NAME`, `CA_CONFIGMAP_KEY`, `CA_CERT_FILENAME` unchanged).
- Tests run from `build/`: `go test ./...` (add `-race` for stats tests).
- Commits: conventional-commit style (`feat:`, `test:`, `chore:`), one commit per task.
- The repo may have no `.git` yet — Task 1 handles that.

---

### Task 1: Repository bootstrap

**Files:**
- Create: none (initializes git; commits existing tree)

**Interfaces:**
- Produces: a git repository on branch `main` with the pristine tree as the first commit; all later tasks commit on top.

- [ ] **Step 1: Initialize repository if absent**

```bash
cd /home/kk/dev/projects/kubetrust
if [ ! -d .git ]; then git init -b main && git add -A && git commit -m "chore: baseline kubetrust tree before dashboard work"; fi
git status --short
```

Expected: clean status; if `.git` existed, no-op.

- [ ] **Step 2: Verify Go baseline**

```bash
cd build && go build ./... && go test ./...
```

Expected: build OK, existing tests PASS.

---

### Task 2: Migrate admission review to admission/v1

The API server stopped sending `admission/v1beta1` reviews in k8s 1.22; the current `v1beta1` structs work only because the wire format overlaps. This task makes it correct before exclusion logic depends on reliable Kind/name.

**Files:**
- Modify: `build/pkg/mutate/mutate.go`
- Modify: `build/pkg/mutate/mutate_test.go` (fixtures using `admission/v1beta1`)
- Test: `build/pkg/mutate/mutate_test.go`

**Interfaces:**
- Consumes: nothing new.
- Produces: `mutate.Mutate(body []byte, verbose bool) ([]byte, error)` — same signature, now `admission/v1` internally. `resp.AuditAnnotations` becomes `[]admissionv1.AuditAnnotation` with qualified keys.

- [ ] **Step 1: Write the failing test**

Add to `mutate_test.go` (keeping existing v1beta1 tests for now to be updated in step 3):

```go
func TestMutateAdmissionV1Review(t *testing.T) {
	pod := `{"metadata":{"name":"web"},"spec":{"containers":[{"name":"app","image":"nginx"}]}}`
	review := map[string]interface{}{
		"uid":      "test-uid",
		"kind":     map[string]string{"group": "", "version": "v1", "kind": "Pod"},
		"object":   json.RawMessage(pod),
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
```

Update imports: `admissionv1 "k8s.io/api/admission/v1"`.

- [ ] **Step 2: Run test to verify it fails**

Run: `cd build && go test ./pkg/mutate/ -run TestMutateAdmissionV1Review -v`
Expected: FAIL — response unmarshals but `PatchType` / patch assertions fail or error.

- [ ] **Step 3: Migrate mutate.go to admission/v1**

In `build/pkg/mutate/mutate.go`:

- Replace import `v1beta1 "k8s.io/api/admission/v1beta1"` with `admissionv1 "k8s.io/api/admission/v1"`.
- Replace all `v1beta1.AdmissionReview` → `admissionv1.AdmissionReview`, `v1beta1.AdmissionResponse` → `admissionv1.AdmissionResponse`, `v1beta1.PatchTypeJSONPatch` → `admissionv1.PatchTypeJSONPatch`.
- Replace the audit-annotation map (invalid qualified key in v1):

```go
	resp.AuditAnnotations = []admissionv1.AuditAnnotation{
		{Key: "kubetrust.io/decision", Value: "injected"},
	}
```

- [ ] **Step 4: Update existing test fixtures to v1**

In `mutate_test.go`, change all `v1beta1.` references to `admissionv1.` and audit-annotation assertions to the `[]admissionv1.AuditAnnotation` shape.

- [ ] **Step 5: Run all mutate tests**

Run: `cd build && go test ./pkg/mutate/ -v`
Expected: PASS (existing + new).

- [ ] **Step 6: Run main tests**

Run: `cd build && go test ./cmd/... -v`
Expected: PASS.

- [ ] **Step 7: Commit**

```bash
git add build/pkg/mutate/
git commit -m "feat: migrate admission review from v1beta1 to v1"
```

---

### Task 3: nsconfig — exclusion parsing and matching

**Files:**
- Create: `build/pkg/nsconfig/config.go`
- Test: `build/pkg/nsconfig/config_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces:

```go
const (
	LabelEnabled      = "kubetrust"
	LabelValueEnabled = "enabled"
	AnnotExclusions   = "kubetrust.io/exclude-workloads"
	AnnotMountPaths   = "kubetrust.io/mount-paths"
)

type Exclusion struct {
	Kind    string // canonical: Pod, Job, CronJob, Deployment, StatefulSet, DaemonSet
	Pattern string // exact name, or prefix glob with trailing '*'
}

// ParseExclusions parses "Deployment/payments,Job/nightly-*". Errors on empty
// kind, empty name, unknown kind, or "*" alone.
func ParseExclusions(raw string) ([]Exclusion, error)

// Matches reports whether kind and name match this exclusion (glob = prefix match).
func (e Exclusion) Matches(kind, name string) bool
```

- [ ] **Step 1: Write the failing tests**

`build/pkg/nsconfig/config_test.go`:

```go
package nsconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseExclusions(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []Exclusion
		wantErr bool
	}{
		{name: "empty", raw: "", want: nil},
		{name: "single", raw: "Deployment/payments", want: []Exclusion{{Kind: "Deployment", Pattern: "payments"}}},
		{
			name: "multiple with spaces",
			raw:  "Deployment/payments , Job/nightly-*",
			want: []Exclusion{
				{Kind: "Deployment", Pattern: "payments"},
				{Kind: "Job", Pattern: "nightly-*"},
			},
		},
		{name: "glob prefix", raw: "Job/nightly-*", want: []Exclusion{{Kind: "Job", Pattern: "nightly-*"}}},
		{name: "unknown kind", raw: "ReplicaSet/foo", wantErr: true},
		{name: "missing name", raw: "Deployment/", wantErr: true},
		{name: "missing kind", raw: "/payments", wantErr: true},
		{name: "bare star", raw: "Deployment/*", want: []Exclusion{{Kind: "Deployment", Pattern: "*"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseExclusions(tc.raw)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestExclusionMatches(t *testing.T) {
	cases := []struct {
		exc   Exclusion
		kind  string
		name  string
		match bool
	}{
		{Exclusion{"Deployment", "payments"}, "Deployment", "payments", true},
		{Exclusion{"Deployment", "payments"}, "Deployment", "payments-api", false},
		{Exclusion{"Deployment", "payments"}, "Job", "payments", false},           // kind must match
		{Exclusion{"Job", "nightly-*"}, "Job", "nightly-2026-11-08", true},
		{Exclusion{"Job", "nightly-*"}, "Job", "weekly-nightly-1", false},
		{Exclusion{"Deployment", "*"}, "Deployment", "anything", true},
		{Exclusion{"Pod", "debug-shell"}, "Pod", "debug-shell", true},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.match, tc.exc.Matches(tc.kind, tc.name),
			"%s/%s vs %s/%s", tc.exc.Kind, tc.exc.Pattern, tc.kind, tc.name)
	}
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd build && go test ./pkg/nsconfig/ -v`
Expected: FAIL — package doesn't exist.

- [ ] **Step 3: Implement**

`build/pkg/nsconfig/config.go`:

```go
// Package nsconfig derives per-namespace kubetrust settings from namespace
// labels and annotations. Parsing is fail-open by design: callers convert
// parse warnings into log events and proceed with defaults (spec §6.3).
package nsconfig

import (
	"fmt"
	"strings"
)

const (
	LabelEnabled      = "kubetrust"
	LabelValueEnabled = "enabled"
	AnnotExclusions   = "kubetrust.io/exclude-workloads"
	AnnotMountPaths   = "kubetrust.io/mount-paths"
)

// canonicalKinds are the kinds the webhook intercepts (spec §6.1).
var canonicalKinds = map[string]bool{
	"Pod": true, "Job": true, "CronJob": true,
	"Deployment": true, "StatefulSet": true, "DaemonSet": true,
}

type Exclusion struct {
	Kind    string
	Pattern string
}

// ParseExclusions parses a comma-separated list of Kind/name entries. A
// trailing '*' in the name means prefix glob.
func ParseExclusions(raw string) ([]Exclusion, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []Exclusion
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kind, name, ok := strings.Cut(part, "/")
		kind, name = strings.TrimSpace(kind), strings.TrimSpace(name)
		if !ok || kind == "" || name == "" {
			return nil, fmt.Errorf("invalid exclusion entry %q: want Kind/name", part)
		}
		if !canonicalKinds[kind] {
			return nil, fmt.Errorf("invalid exclusion kind %q", kind)
		}
		out = append(out, Exclusion{Kind: kind, Pattern: name})
	}
	return out, nil
}

// Matches reports whether kind and name match this exclusion. A trailing '*'
// in the pattern is a prefix glob; "*" alone matches every name of the kind.
func (e Exclusion) Matches(kind, name string) bool {
	if e.Kind != kind {
		return false
	}
	if strings.HasSuffix(e.Pattern, "*") {
		return strings.HasPrefix(name, strings.TrimSuffix(e.Pattern, "*"))
	}
	return e.Pattern == name
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd build && go test ./pkg/nsconfig/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add build/pkg/nsconfig/
git commit -m "feat: add nsconfig exclusion parsing and glob matching"
```

---

### Task 4: nsconfig — mount paths and Settings

**Files:**
- Modify: `build/pkg/nsconfig/config.go`
- Test: `build/pkg/nsconfig/config_test.go`

**Interfaces:**
- Consumes: Task 3 types.
- Produces:

```go
type MountPath struct {
	MountPath string `json:"mountPath"`
	SubPath   string `json:"subPath,omitempty"` // set = single-file mount
}

// ParseMountPaths parses the kubetrust.io/mount-paths JSON annotation.
// Errors on invalid JSON, empty array entries, or missing mountPath.
func ParseMountPaths(raw string) ([]MountPath, error)

type Settings struct {
	Enabled    bool
	Exclusions []Exclusion
	MountPaths []MountPath // nil = use default mounts
	Warnings   []string    // fail-open parse problems (logged by caller)
}

// SettingsFrom builds Settings from a namespace object. Invalid annotation
// values produce Warnings and are otherwise ignored (fail-open).
func SettingsFrom(meta metav1.Object) Settings
```

(`metav1.Object` keeps this testable without corev1 in unit fixtures — namespaces and fake types both satisfy it.)

- [ ] **Step 1: Write the failing tests**

Append to `config_test.go`:

```go
func TestParseMountPaths(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []MountPath
		wantErr bool
	}{
		{name: "empty", raw: "", want: nil},
		{
			name: "dir + file",
			raw:  `[{"mountPath":"/etc/ssl/certs/"},{"mountPath":"/opt/app/ca.pem","subPath":"ca-certificates.crt"}]`,
			want: []MountPath{
				{MountPath: "/etc/ssl/certs/"},
				{MountPath: "/opt/app/ca.pem", SubPath: "ca-certificates.crt"},
			},
		},
		{name: "invalid json", raw: "{nope", wantErr: true},
		{name: "missing mountPath", raw: `[{"subPath":"x"}]`, wantErr: true},
		{name: "empty array", raw: `[]`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMountPaths(tc.raw)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSettingsFrom(t *testing.T) {
	t.Run("enabled with valid annotations", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: "prod",
			Labels: map[string]string{LabelEnabled: LabelValueEnabled},
			Annotations: map[string]string{
				AnnotExclusions: "Deployment/payments,Job/bad entry missing slash",
				AnnotMountPaths: "[{\"mountPath\":\"/ca/\"}]",
			},
		}}
		s := SettingsFrom(ns)
		assert.True(t, s.Enabled)
		assert.Equal(t, []Exclusion{{Kind: "Deployment", Pattern: "payments"}}, s.Exclusions) // invalid entry dropped
		assert.Equal(t, []MountPath{{MountPath: "/ca/"}}, s.MountPaths)
		assert.NotEmpty(t, s.Warnings) // the invalid exclusion entry warned
	})

	t.Run("disabled namespace", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}}
		s := SettingsFrom(ns)
		assert.False(t, s.Enabled)
		assert.Empty(t, s.Exclusions)
	})

	t.Run("malformed mount json is fail-open", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:        "prod",
			Labels:      map[string]string{LabelEnabled: LabelValueEnabled},
			Annotations: map[string]string{AnnotMountPaths: "{nope"},
		}}
		s := SettingsFrom(ns)
		assert.True(t, s.Enabled)
		assert.Nil(t, s.MountPaths) // defaults will be used
		assert.NotEmpty(t, s.Warnings)
	})
}
```

Add imports `corev1 "k8s.io/api/core/v1"`, `metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd build && go test ./pkg/nsconfig/ -v`
Expected: FAIL — `ParseMountPaths`, `SettingsFrom` undefined.

- [ ] **Step 3: Implement**

Append to `config.go`:

```go
import (
	"encoding/json"
	// ...existing imports
)

type MountPath struct {
	MountPath string `json:"mountPath"`
	SubPath   string `json:"subPath,omitempty"`
}

// ParseMountPaths parses the kubetrust.io/mount-paths JSON annotation. An
// empty array is an error: an explicit empty override would mean "no mounts",
// which is exclusion's job, not this annotation's.
func ParseMountPaths(raw string) ([]MountPath, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []MountPath
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("invalid mount paths annotation: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("mount paths annotation must not be empty")
	}
	for i, m := range out {
		if m.MountPath == "" {
			return nil, fmt.Errorf("mount path entry %d: mountPath is required", i)
		}
	}
	return out, nil
}

type Settings struct {
	Enabled    bool
	Exclusions []Exclusion
	MountPaths []MountPath
	Warnings   []string
}

// SettingsFrom builds Settings from namespace metadata. Invalid annotation
// values become Warnings and are ignored (fail-open, spec §6.3).
func SettingsFrom(meta metav1.Object) Settings {
	labels := meta.GetLabels()
	annotations := meta.GetAnnotations()
	s := Settings{Enabled: labels[LabelEnabled] == LabelValueEnabled}
	if excl, ok := annotations[AnnotExclusions]; ok {
		parsed, err := ParseExclusions(excl)
		if err != nil {
			s.Warnings = append(s.Warnings, fmt.Sprintf("%s: %v", AnnotExclusions, err))
		} else {
			s.Exclusions = parsed
		}
	}
	if mp, ok := annotations[AnnotMountPaths]; ok {
		parsed, err := ParseMountPaths(mp)
		if err != nil {
			s.Warnings = append(s.Warnings, fmt.Sprintf("%s: %v", AnnotMountPaths, err))
		} else {
			s.MountPaths = parsed
		}
	}
	return s
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd build && go test ./pkg/nsconfig/ -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add build/pkg/nsconfig/
git commit -m "feat: add mount path parsing and namespace Settings"
```

---

### Task 5: mutate — Target resolution across kinds

Normalizes every intercepted kind to a pod spec + JSON path prefix so patch building is kind-agnostic.

**Files:**
- Create: `build/pkg/mutate/target.go`
- Test: `build/pkg/mutate/target_test.go`

**Interfaces:**
- Consumes: nothing (uses `k8s.io/api` types).
- Produces:

```go
// Target is the normalized mutation target: one pod spec and the JSON path
// prefix where it lives in the admitted object.
type Target struct {
	Kind     string          // canonical kind (Pod, Deployment, ...)
	PodSpec  *corev1.PodSpec
	SpecPath string          // "", "/spec/template/spec", "/spec/jobTemplate/spec/template/spec"
}

// ResolveTarget unmarshals the admitted object for kind into a Target.
// Returns an error for unknown kinds or unmarshal failures.
func ResolveTarget(kind string, raw []byte) (*Target, error)
```

- [ ] **Step 1: Write the failing tests**

`build/pkg/mutate/target_test.go`:

```go
package mutate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
)

func TestResolveTarget(t *testing.T) {
	cases := []struct {
		kind     string
		obj      string
		wantPath string
	}{
		{
			kind: "Pod",
			obj:  `{"metadata":{"name":"p"},"spec":{"containers":[{"name":"a","image":"nginx"}]}}`,
			wantPath: "/spec",
		},
		{
			kind: "Deployment",
			obj:  `{"metadata":{"name":"d"},"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}`,
			wantPath: "/spec/template/spec",
		},
		{
			kind: "StatefulSet",
			obj:  `{"metadata":{"name":"s"},"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}`,
			wantPath: "/spec/template/spec",
		},
		{
			kind: "DaemonSet",
			obj:  `{"metadata":{"name":"ds"},"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}`,
			wantPath: "/spec/template/spec",
		},
		{
			kind: "Job",
			obj:  `{"metadata":{"name":"j"},"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}`,
			wantPath: "/spec/template/spec",
		},
		{
			kind: "CronJob",
			obj:  `{"metadata":{"name":"c"},"spec":{"jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx"}]}}}}}}`,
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
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd build && go test ./pkg/mutate/ -run TestResolveTarget -v`
Expected: FAIL — `ResolveTarget` undefined.

- [ ] **Step 3: Implement**

`build/pkg/mutate/target.go`:

```go
package mutate

import (
	"encoding/json"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	batchv1 "k8s.io/api/batch/v1"
)

// Target is the normalized mutation target: the pod spec to patch and the
// JSON path prefix where it lives inside the admitted object (spec §7).
type Target struct {
	Kind     string
	PodSpec  *corev1.PodSpec
	SpecPath string
}

// ResolveTarget unmarshals the admitted object for kind into a Target.
func ResolveTarget(kind string, raw []byte) (*Target, error) {
	switch kind {
	case "Pod":
		var pod corev1.Pod
		if err := json.Unmarshal(raw, &pod); err != nil {
			return nil, fmt.Errorf("unable to unmarshal pod: %w", err)
		}
		return &Target{Kind: "Pod", PodSpec: &pod.Spec, SpecPath: "/spec"}, nil
	case "Deployment":
		var d appsv1.Deployment
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, fmt.Errorf("unable to unmarshal deployment: %w", err)
		}
		return &Target{Kind: "Deployment", PodSpec: &d.Spec.Template.Spec, SpecPath: "/spec/template/spec"}, nil
	case "StatefulSet":
		var s appsv1.StatefulSet
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("unable to unmarshal statefulset: %w", err)
		}
		return &Target{Kind: "StatefulSet", PodSpec: &s.Spec.Template.Spec, SpecPath: "/spec/template/spec"}, nil
	case "DaemonSet":
		var d appsv1.DaemonSet
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, fmt.Errorf("unable to unmarshal daemonset: %w", err)
		}
		return &Target{Kind: "DaemonSet", PodSpec: &d.Spec.Template.Spec, SpecPath: "/spec/template/spec"}, nil
	case "Job":
		var j batchv1.Job
		if err := json.Unmarshal(raw, &j); err != nil {
			return nil, fmt.Errorf("unable to unmarshal job: %w", err)
		}
		return &Target{Kind: "Job", PodSpec: &j.Spec.Template.Spec, SpecPath: "/spec/template/spec"}, nil
	case "CronJob":
		var c batchv1.CronJob
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("unable to unmarshal cronjob: %w", err)
		}
		return &Target{Kind: "CronJob", PodSpec: &c.Spec.JobTemplate.Spec.Template.Spec, SpecPath: "/spec/jobTemplate/spec/template/spec"}, nil
	default:
		return nil, fmt.Errorf("unsupported kind %q", kind)
	}
}
```

- [ ] **Step 4: Run tests to verify they pass**

Run: `cd build && go test ./pkg/mutate/ -run TestResolveTarget -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add build/pkg/mutate/
git commit -m "feat: add kind-agnostic Target resolution for workload interception"
```

---

### Task 6: mutate — generalized patch building with mount overrides

Refactors `mutateInternal`'s inline patching into `buildPatches(t *Target, cfg Config, mounts []nsconfig.MountPath)`, covering all kinds, idempotency, init containers, and mount overrides.

**Files:**
- Modify: `build/pkg/mutate/mutate.go`
- Test: `build/pkg/mutate/mutate_test.go`

**Interfaces:**
- Consumes: `Target`/`ResolveTarget` (Task 5), `nsconfig.MountPath` (Task 4), `Config` (existing).
- Produces:

```go
// buildPatches returns JSON-Patch ops adding the ca-certificates volume and
// per-container volumeMounts to t's pod spec, honoring mounts (nil = defaults).
// Returns nil if the volume is already present (idempotent no-op).
func buildPatches(t *Target, cfg Config, mounts []nsconfig.MountPath) []map[string]interface{}

// DefaultMountPaths mirrors today's two mounts (spec §6.2).
func DefaultMountPaths() []nsconfig.MountPath
```

- [ ] **Step 1: Write the failing tests**

Append to `mutate_test.go`:

```go
func TestBuildPatchesAllKinds(t *testing.T) {
	cases := []struct {
		kind     string
		obj      string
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
			// container mount ops present
			foundMnt := false
			for _, p := range patches {
				if p["path"] == tc.wantMntPath+"/-" {
					foundMnt = true
					m := p["value"].(map[string]interface{})
					assert.Equal(t, "ca-certificates", m["name"])
					assert.Equal(t, "/etc/ssl/certs/", m["mountPath"])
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

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd build && go test ./pkg/mutate/ -run TestBuildPatches -v`
Expected: FAIL — `buildPatches` undefined.

- [ ] **Step 3: Implement**

In `build/pkg/mutate/mutate.go`, add imports `appsv1` (only if needed), `nsconfig "github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"`, `"strings"`, `"time"` (not needed), and:

```go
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
	base := t.SpecPath // "" for Pod, "/spec/template/spec", etc.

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
	addMounts := func(containers []corev1.Container) {
		for i := range containers {
			cp := fmt.Sprintf("%s/containers/%d", base, i)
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
	addMounts(t.PodSpec.InitContainers)
	addMounts(t.PodSpec.Containers)
	return p
}
```

Then rewrite `mutateInternal` to use it:

```go
func mutateInternal(body []byte, verbose bool, config Config) ([]byte, error) {
	if verbose {
		log.Printf("recv: %s\n", string(body))
	}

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

	resp.Allowed = true
	resp.UID = ar.UID
	pT := admissionv1.PatchTypeJSONPatch
	resp.PatchType = &pT

	if ar.Kind.Kind == "Pod" || ar.Kind.Kind == "Deployment" || ar.Kind.Kind == "StatefulSet" ||
		ar.Kind.Kind == "DaemonSet" || ar.Kind.Kind == "Job" || ar.Kind.Kind == "CronJob" {
		tgt, err := ResolveTarget(ar.Kind.Kind, ar.Object.Raw)
		if err != nil {
			return nil, err
		}
		if patches := buildPatches(tgt, config, nil); patches != nil {
			resp.Patch, _ = json.Marshal(patches)
			resp.AuditAnnotations = []admissionv1.AuditAnnotation{
				{Key: "kubetrust.io/decision", Value: "injected"},
			}
		} else {
			resp.AuditAnnotations = []admissionv1.AuditAnnotation{
				{Key: "kubetrust.io/decision", Value: "noop"},
			}
		}
	}

	resp.Result = &metav1.Status{Status: "Success"}
	admReview.Response = &resp
	responseBody, err := json.Marshal(admReview)
	if err != nil {
		return nil, err
	}
	if verbose {
		log.Printf("resp: %s\n", string(responseBody))
	}
	return responseBody, nil
}
```

Note: non-intercepted kinds get `Allowed=true` with no patch (correct — webhook should only be configured for our kinds, but must not break if rules drift).

- [ ] **Step 4: Run all mutate tests**

Run: `cd build && go test ./pkg/mutate/ -v`
Expected: PASS — old endpoint-level tests still pass through the refactored path.

- [ ] **Step 5: Commit**

```bash
git add build/pkg/mutate/
git commit -m "feat: kind-agnostic patch building with mount overrides"
```

---

### Task 7: mutate — MutateWithSettings with exclusions and decision reporting

**Files:**
- Modify: `build/pkg/mutate/mutate.go`
- Test: `build/pkg/mutate/mutate_test.go`

**Interfaces:**
- Consumes: `nsconfig.Settings`, `Exclusion.Matches` (Tasks 3–4), `buildPatches` (Task 6).
- Produces (phase 2 dashboard and main.go wiring rely on exactly this):

```go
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
func MutateWithSettings(body []byte, settings nsconfig.Settings, cfg Config) (resp []byte, meta RequestMeta, decision Decision, err error)

// Mutate keeps the legacy signature (defaults, no exclusions) for compat.
func Mutate(body []byte, verbose bool) ([]byte, error)
```

- [ ] **Step 1: Write the failing tests**

Append to `mutate_test.go`:

```go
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
	_, _, decision, err := MutateWithSettings(body, nsconfig.Settings{Enabled: true}, Config{})
	require.NoError(t, err)
	assert.Equal(t, DecisionNoop, decision)
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd build && go test ./pkg/mutate/ -run TestMutateWithSettings -v`
Expected: FAIL — `MutateWithSettings`, `Decision*` undefined.

- [ ] **Step 3: Implement**

In `mutate.go`:

```go
type Decision string

const (
	DecisionInjected Decision = "injected"
	DecisionExcluded Decision = "excluded"
	DecisionNoop     Decision = "noop"
)

type RequestMeta struct {
	Kind      string
	Name      string
	Namespace string
}

func Mutate(body []byte, verbose bool) ([]byte, error) {
	resp, _, _, err := MutateWithSettings(body, nsconfig.Settings{}, GetConfig())
	return resp, err
}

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
		if patches == nil {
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
	if patches != nil {
		resp.Patch, _ = json.Marshal(patches)
	}
	resp.AuditAnnotations = []admissionv1.AuditAnnotation{
		{Key: "kubetrust.io/decision", Value: string(d)},
	}
	resp.Result = &metav1.Status{Status: "Success"}
	admReview.Response = &resp
	return json.Marshal(admReview)
}
```

Replace the old `mutateInternal` (Task 6's version) — its logic now lives in `MutateWithSettings`. Keep `Mutate`'s old signature delegating (main.go switches to `MutateWithSettings` in Task 10; `Mutate` stays for backward-compatible tests).

Note `ar.Name` may be empty for generateName requests — that's fine: exclusion matching on empty name rarely matches, and stats still record the create. (generateName exclusion limitation is documented in the spec §6.1 exact/glob model — glob `prefix-*` still works for generateName names because the API server materializes the final name before admission.)

- [ ] **Step 4: Run all tests**

Run: `cd build && go test ./... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add build/pkg/mutate/
git commit -m "feat: settings-aware mutation with exclusion checks and decision reporting"
```

---

### Task 8: stats — counters and event ring buffer

**Files:**
- Create: `build/pkg/stats/stats.go`
- Test: `build/pkg/stats/stats_test.go`

**Interfaces:**
- Consumes: nothing (phase 2 dashboard API and phase 5 MAP inventory events also write this shape).
- Produces:

```go
type Event struct {
	Seq        uint64    `json:"seq"`
	Time       time.Time `json:"time"`
	Kind       string    `json:"kind"`
	Name       string    `json:"name"`
	Namespace  string    `json:"namespace"`
	Decision   string    `json:"decision"`             // injected | excluded | noop | error
	Reason     string    `json:"reason,omitempty"`
	Engine     string    `json:"engine"`               // "webhook"
	DurationMS int64     `json:"durationMs"`
}

type Engine struct{ ... }

func NewEngine(history int) *Engine
func (e *Engine) Record(ev Event)                      // assigns Seq, Time if zero, Engine="webhook"
func (e *Engine) Counters() map[string]uint64          // key: "Kind/decision"
func (e *Engine) Recent(sinceSeq uint64, n int) []Event // events with Seq > sinceSeq, oldest first, max n
func (e *Engine) Total() uint64                        // events ever recorded (for cursors)
```

- [ ] **Step 1: Write the failing tests**

`build/pkg/stats/stats_test.go`:

```go
package stats

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordAndCounters(t *testing.T) {
	e := NewEngine(10)
	e.Record(Event{Kind: "Pod", Namespace: "prod", Decision: "injected"})
	e.Record(Event{Kind: "Pod", Namespace: "prod", Decision: "injected"})
	e.Record(Event{Kind: "Job", Namespace: "prod", Decision: "excluded", Reason: "Job/nightly-*"})

	c := e.Counters()
	assert.Equal(t, uint64(2), c["Pod/injected"])
	assert.Equal(t, uint64(1), c["Job/excluded"])
	assert.Equal(t, uint64(3), e.Total())
}

func TestRingBufferEviction(t *testing.T) {
	e := NewEngine(3)
	for i := 0; i < 5; i++ {
		e.Record(Event{Kind: "Pod", Decision: "injected"})
	}
	evs := e.Recent(0, 100)
	require.Len(t, evs, 3, "only newest 3 events retained")
	// Seqs are monotonic even after eviction
	assert.Equal(t, []uint64{3, 4, 5}, []uint64{evs[0].Seq, evs[1].Seq, evs[2].Seq})
}

func TestRecentSinceCursor(t *testing.T) {
	e := NewEngine(10)
	for i := 0; i < 4; i++ {
		e.Record(Event{Kind: "Pod", Decision: "injected"})
	}
	evs := e.Recent(2, 100)
	assert.Equal(t, []uint64{3, 4}, []uint64{evs[0].Seq, evs[1].Seq})

	limited := e.Recent(0, 2)
	assert.Len(t, limited, 2)
	assert.Equal(t, uint64(1), limited[0].Seq, "oldest-first ordering")
}

func TestRecordAssignsDefaults(t *testing.T) {
	e := NewEngine(5)
	e.Record(Event{Kind: "Pod", Decision: "injected"})
	ev := e.Recent(0, 1)[0]
	assert.False(t, ev.Time.IsZero())
	assert.Equal(t, "webhook", ev.Engine)
	assert.Equal(t, uint64(1), ev.Seq)
}

func TestConcurrentRecorders(t *testing.T) {
	e := NewEngine(1000)
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 250; i++ {
				e.Record(Event{Kind: "Pod", Decision: "injected"})
			}
		}()
	}
	wg.Wait()
	c := e.Counters()
	assert.Equal(t, uint64(2000), c["Pod/injected"])
	assert.Equal(t, uint64(2000), e.Total())
}
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd build && go test ./pkg/stats/ -v`
Expected: FAIL — package doesn't exist.

- [ ] **Step 3: Implement**

`build/pkg/stats/stats.go`:

```go
// Package stats holds in-process admission statistics: monotonic counters and
// a bounded ring of recent events. Data is per-replica by design (spec §15.2).
package stats

import (
	"sync"
	"time"
)

type Event struct {
	Seq        uint64    `json:"seq"`
	Time       time.Time `json:"time"`
	Kind       string    `json:"kind"`
	Name       string    `json:"name"`
	Namespace  string    `json:"namespace"`
	Decision   string    `json:"decision"`
	Reason     string    `json:"reason,omitempty"`
	Engine     string    `json:"engine"`
	DurationMS int64     `json:"durationMs"`
}

// Engine is safe for concurrent use.
type Engine struct {
	mu       sync.Mutex
	counters map[string]uint64
	events   []Event // ring buffer
	head     int     // next write position
	size     int
	nextSeq  uint64
}

func NewEngine(history int) *Engine {
	if history < 1 {
		history = 1
	}
	return &Engine{
		counters: make(map[string]uint64),
		events:   make([]Event, history),
		size:     history,
	}
}

// Record stores an event and bumps counters. It assigns Seq, Time (if zero)
// and Engine (if empty).
func (e *Engine) Record(ev Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.nextSeq++
	ev.Seq = e.nextSeq
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	if ev.Engine == "" {
		ev.Engine = "webhook"
	}
	e.counters[key(ev)]++
	e.events[e.head] = ev
	e.head = (e.head + 1) % e.size
}

func key(ev Event) string { return ev.Kind + "/" + ev.Decision }

// Counters returns a snapshot keyed "Kind/decision".
func (e *Engine) Counters() map[string]uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]uint64, len(e.counters))
	for k, v := range e.counters {
		out[k] = v
	}
	return out
}

// Recent returns up to n events with Seq > sinceSeq, oldest first.
func (e *Engine) Recent(sinceSeq uint64, n int) []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	// Collect live (non-zero-Seq) events in ring order, then sort by Seq.
	live := make([]Event, 0, e.size)
	for i := 0; i < e.size; i++ {
		if ev := e.events[i]; ev.Seq > sinceSeq {
			live = append(live, ev)
		}
	}
	sort.Slice(live, func(i, j int) bool { return live[i].Seq < live[j].Seq })
	if len(live) > n {
		live = live[len(live)-n:]
	}
	return live
}

// Total returns the number of events ever recorded (cursor high-water mark).
func (e *Engine) Total() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.nextSeq
}
```

Add `"sort"` to imports.

- [ ] **Step 4: Run tests with race detector**

Run: `cd build && go test ./pkg/stats/ -race -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add build/pkg/stats/
git commit -m "feat: add admission stats engine with event ring buffer"
```

---

### Task 9: nsconfig — resolver with client-go and TTL cache

**Files:**
- Modify: `build/go.mod` (adds `k8s.io/client-go`), `build/go.sum`
- Create: `build/pkg/nsconfig/resolver.go`
- Test: `build/pkg/nsconfig/resolver_test.go`

**Interfaces:**
- Consumes: `Settings`, `SettingsFrom` (Task 4).
- Produces (phase 2's informer-backed resolver implements the same interface):

```go
type Resolver interface {
	// Settings resolves namespace settings. Implementations must be safe for
	// concurrent use. Error means "could not determine" — callers fail open.
	Settings(ctx context.Context, namespace string) (Settings, error)
}

// NewClientResolver returns a Resolver backed by the Kubernetes API with a
// per-namespace TTL cache. ttl <= 0 disables caching.
func NewClientResolver(client kubernetes.Interface, ttl time.Duration) *ClientResolver
```

- [ ] **Step 1: Add client-go dependency**

```bash
cd build && go get k8s.io/client-go@v0.31.0 && go mod tidy
```

Expected: `go.mod` includes `k8s.io/client-go v0.31.0` (matching `k8s.io/api v0.31.0`).

- [ ] **Step 2: Write the failing tests**

`build/pkg/nsconfig/resolver_test.go`:

```go
package nsconfig

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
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
	cl.PrependReactor("get", "namespaces", func(action k8stesting.Action) (bool, runtime.Object, error) {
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
```

Test-file imports: add `k8stesting "k8s.io/client-go/testing"`, `k8sruntime "k8s.io/apimachinery/pkg/runtime"`, `fmt`. (The reactor's `runtime.Object` is the `k8s.io/apimachinery/pkg/runtime` type — alias it `k8sruntime` to avoid colliding with anything else.)

- [ ] **Step 3: Run tests to verify they fail**

Run: `cd build && go test ./pkg/nsconfig/ -run TestClientResolver -v`
Expected: FAIL — `Resolver`/`NewClientResolver` undefined.

- [ ] **Step 4: Implement**

`build/pkg/nsconfig/resolver.go`:

```go
package nsconfig

import (
	"context"
	"fmt"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Resolver resolves namespace settings. Implementations must be safe for
// concurrent use. An error means "could not determine" — callers fail open.
type Resolver interface {
	Settings(ctx context.Context, namespace string) (Settings, error)
}

type cacheEntry struct {
	settings Settings
	expires  time.Time
}

// ClientResolver reads namespaces from the API server with a per-namespace
// TTL cache. Phase 2 replaces this with an informer-backed Resolver sharing
// this interface; the webhook's behavior is identical.
type ClientResolver struct {
	client kubernetes.Interface
	ttl    time.Duration

	mu    sync.Mutex
	cache map[string]cacheEntry
}

func NewClientResolver(client kubernetes.Interface, ttl time.Duration) *ClientResolver {
	return &ClientResolver{client: client, ttl: ttl, cache: map[string]cacheEntry{}}
}

func (r *ClientResolver) Settings(ctx context.Context, namespace string) (Settings, error) {
	if r.ttl > 0 {
		r.mu.Lock()
		if c, ok := r.cache[namespace]; ok && time.Now().Before(c.expires) {
			r.mu.Unlock()
			return c.settings, nil
		}
		r.mu.Unlock()
	}

	ns, err := r.client.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err != nil {
		// Fail-open (spec §6.3): the namespaceSelector already filtered this
		// request to an enabled namespace, so assume defaults apply.
		return Settings{Enabled: true,
			Warnings: []string{fmt.Sprintf("namespace lookup failed, failing open: %v", err)},
		}, nil
	}

	s := SettingsFrom(ns)
	if r.ttl > 0 {
		r.mu.Lock()
		r.cache[namespace] = cacheEntry{settings: s, expires: time.Now().Add(r.ttl)}
		r.mu.Unlock()
	}
	return s, nil
}

// compile-time interface check
var _ Resolver = (*ClientResolver)(nil)
```

- [ ] **Step 5: Run tests to verify they pass**

Run: `cd build && go test ./pkg/nsconfig/ -v`
Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add build/go.mod build/go.sum build/pkg/nsconfig/
git commit -m "feat: add namespace settings resolver with TTL cache"
```

---

### Task 10: main.go — wire resolver, settings-aware mutation, stats

**Files:**
- Modify: `build/cmd/main.go`
- Modify: `build/pkg/nsconfig/config.go` (adds `ResolverFunc`)
- Test: `build/cmd/main_test.go`

**Interfaces:**
- Consumes: `mutate.MutateWithSettings` (Task 7), `nsconfig.NewClientResolver` (Task 9), `stats.NewEngine` (Task 8).
- Produces: `handleMutate` behavior — response shape unchanged (AdmissionReview with patch), plus stats recording. Also `GET /healthz` returning 200 `ok` (dashboard-independent probe used by phase 2 chart work).

- [ ] **Step 1: Write the failing test**

Append to `build/cmd/main_test.go`:

```go
func TestHandleMutateRecordsStats(t *testing.T) {
	eng := stats.NewEngine(10)
	srv := &server{stats: eng, resolver: nsconfig.ResolverFunc(func(ctx context.Context, ns string) (nsconfig.Settings, error) {
		return nsconfig.Settings{Enabled: true}, nil
	})}

	pod := map[string]interface{}{
		"request": map[string]interface{}{
			"uid": "u1", "name": "web", "namespace": "prod",
			"kind":  map[string]string{"kind": "Pod"},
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
```

- [ ] **Step 2: Run tests to verify they fail**

Run: `cd build && go test ./cmd/ -v`
Expected: FAIL — `server` type undefined.

- [ ] **Step 3: Implement**

Rewrite `build/cmd/main.go`:

```go
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"time"

	m "github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/mutate"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/stats"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// server carries the shared dependencies for HTTP handlers.
type server struct {
	stats    *stats.Engine
	resolver nsconfig.Resolver
}

func handleRoot(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "hello %q", html.EscapeString(r.URL.Path))
}

func (s *server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "ok")
}

// envelope extracts just the request metadata needed before mutation.
type envelope struct {
	Request struct {
		Kind struct {
			Kind string `json:"kind"`
		} `json:"kind"`
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"request"`
}

func (s *server) handleMutate(w http.ResponseWriter, r *http.Request) {
	start := time.Now()

	body, err := io.ReadAll(r.Body)
	defer r.Body.Close()
	if err != nil {
		sendError(err, w)
		return
	}

	// Resolve namespace settings. On resolver failure we fail open with
	// defaults — pod creation must never block on configuration lookup.
	var env envelope
	_ = json.Unmarshal(body, &env)
	settings, err := s.resolver.Settings(r.Context(), env.Request.Namespace)
	if err != nil {
		log.Printf("resolver error for namespace %q: %v", env.Request.Namespace, err)
		settings = nsconfig.Settings{Enabled: true}
	}
	for _, warn := range settings.Warnings {
		log.Printf("namespace %q config warning: %s", env.Request.Namespace, warn)
	}

	resp, meta, decision, err := m.MutateWithSettings(body, settings, m.GetConfig())
	if err != nil {
		// meta may be partially empty on early failure — fall back to the envelope.
		kind := meta.Kind
		if kind == "" {
			kind = env.Request.Kind.Kind
		}
		s.stats.Record(stats.Event{Kind: kind, Name: meta.Name,
			Namespace: meta.Namespace, Decision: "error", Reason: err.Error(),
			DurationMS: time.Since(start).Milliseconds()})
		sendError(err, w)
		return
	}

	s.stats.Record(stats.Event{
		Kind: meta.Kind, Name: meta.Name, Namespace: meta.Namespace,
		Decision: string(decision), DurationMS: time.Since(start).Milliseconds(),
	})

	w.WriteHeader(http.StatusOK)
	w.Write(resp)
}

func sendError(err error, w http.ResponseWriter) {
	log.Println(err)
	w.WriteHeader(http.StatusInternalServerError)
	fmt.Fprintf(w, "%s", err)
}

func newKubeClient() (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfig(cfg)
}

func main() {
	log.Println("Starting server ...")

	certFile := os.Getenv("TLS_CERT_FILE")
	if certFile == "" {
		certFile = "./ssl/kubetrust.pem"
	}
	keyFile := os.Getenv("TLS_KEY_FILE")
	if keyFile == "" {
		keyFile = "./ssl/kubetrust.key"
	}
	log.Printf("Using TLS cert: %s, key: %s", certFile, keyFile)

	srv := &server{stats: stats.NewEngine(1000)}

	// Namespace settings resolver. Outside a cluster (tests, local runs) the
	// webhook still serves /mutate with default settings.
	if client, err := newKubeClient(); err != nil {
		log.Printf("no in-cluster config, using default settings: %v", err)
		srv.resolver = nsconfig.ResolverFunc(func(ctx context.Context, ns string) (nsconfig.Settings, error) {
			return nsconfig.Settings{Enabled: true}, nil
		})
	} else {
		srv.resolver = nsconfig.NewClientResolver(client, 30*time.Second)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", handleRoot)
	mux.HandleFunc("/mutate", srv.handleMutate)
	mux.HandleFunc("/healthz", srv.handleHealthz)

	s := &http.Server{
		Addr:           ":8443",
		Handler:        mux,
		ReadTimeout:    10 * time.Second,
		WriteTimeout:   10 * time.Second,
		MaxHeaderBytes: 1 << 20,
	}

	log.Fatal(s.ListenAndServeTLS(certFile, keyFile))
}
```

Add to `build/pkg/nsconfig/config.go` (test + main convenience):

```go
// ResolverFunc adapts a function to the Resolver interface.
type ResolverFunc func(ctx context.Context, namespace string) (Settings, error)

func (f ResolverFunc) Settings(ctx context.Context, namespace string) (Settings, error) {
	return f(ctx, namespace)
}
```

- [ ] **Step 4: Run all tests**

Run: `cd build && go build ./... && go test ./... -v`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add build/cmd/ build/pkg/nsconfig/
git commit -m "feat: wire settings resolver and stats engine into admission handler"
```

---

### Task 11: Chart — workload rules, ServiceAccount, namespace-read RBAC

Phase 1's new code paths only fire if the MutatingWebhookConfiguration matches workload kinds and the webhook SA can read namespaces. (Remaining chart work — dashboard values, ports, ingress — is phase 4.)

**Files:**
- Modify: `chart/templates/webhook-configuration.yaml:24-32`
- Create: `chart/templates/rbac.yaml`
- Modify: `chart/templates/deployment.yaml` (serviceAccountName)
- Modify: `chart/values.yaml` (rbac block)

**Interfaces:**
- Produces: webhook receives CREATE for pods + all five workload kinds; pod's ServiceAccount can `get/list/watch` namespaces.

- [ ] **Step 1: Extend webhook rules**

Replace the `rules:` block in `chart/templates/webhook-configuration.yaml`:

```yaml
  rules:
  - operations: ["CREATE"]
    apiGroups: [""]
    apiVersions: ["v1"]
    resources: ["pods"]
  - operations: ["CREATE"]
    apiGroups: ["apps"]
    apiVersions: ["v1"]
    resources: ["deployments", "statefulsets", "daemonsets"]
  - operations: ["CREATE"]
    apiGroups: ["batch"]
    apiVersions: ["v1"]
    resources: ["jobs", "cronjobs"]
```

- [ ] **Step 2: Add ServiceAccount + Role + RoleBinding**

Create `chart/templates/rbac.yaml`:

```yaml
{{- if .Values.webhook.rbac.create }}
apiVersion: v1
kind: ServiceAccount
metadata:
  name: {{ include "kubetrust.fullname" . }}
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "kubetrust.labels" . | nindent 4 }}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: {{ include "kubetrust.fullname" . }}
  labels:
    {{- include "kubetrust.labels" . | nindent 4 }}
rules:
- apiGroups: [""]
  resources: ["namespaces"]
  verbs: ["get", "list", "watch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: {{ include "kubetrust.fullname" . }}
  labels:
    {{- include "kubetrust.labels" . | nindent 4 }}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: {{ include "kubetrust.fullname" . }}
subjects:
- kind: ServiceAccount
  name: {{ include "kubetrust.fullname" . }}
  namespace: {{ .Release.Namespace }}
{{- end }}
```

- [ ] **Step 3: Wire SA into deployment**

In `chart/templates/deployment.yaml`, inside `spec.template.spec` (before `containers:`):

```yaml
      serviceAccountName: {{ if .Values.webhook.rbac.create }}{{ include "kubetrust.fullname" . }}{{ else }}default{{ end }}
```

- [ ] **Step 4: Add values**

In `chart/values.yaml` under `webhook:`:

```yaml
  ## RBAC for the webhook's service account (namespace settings reads)
  rbac:
    create: true
```

- [ ] **Step 5: Verify chart renders**

```bash
cd chart && helm template kubetrust . > /tmp/rendered.yaml \
  && grep -q "kind: ClusterRole" /tmp/rendered.yaml && echo "RBAC OK" \
  && grep -q "resources: \"deployments\"" /tmp/rendered.yaml && echo "RULES OK"
```

Expected: `RBAC OK`, `RULES OK` (and the whole render exits 0 — no template errors).

- [ ] **Step 6: Commit**

```bash
git add chart/
git commit -m "feat(chart): workload interception rules and namespace-read RBAC"
```

---

### Task 12: End-to-end smoke on a local cluster

**Files:**
- Modify: `build/test/k3ddeploy.sh` (append smoke checks) — adjust to the script's actual structure after reading it

**Interfaces:**
- Consumes: chart from Task 11, image built from `build/`.

- [ ] **Step 1: Read the existing deploy script**

Read `build/test/k3ddeploy.sh` and `build/test/buildimage.sh`. Adapt the commands below to how the script names the cluster/registry; if the script already ends with a deploy, append the smoke section.

- [ ] **Step 2: Build image and deploy chart**

```bash
cd build && docker build -t kubetrust/webhook:dashboard-phase1 . 
# load into the existing kind/k3d cluster per build/test scripts, then:
helm upgrade --install kubetrust ../chart -n kubetrust-system --create-namespace \
  --set webhook.image.repository=kubetrust/webhook --set webhook.image.tag=dashboard-phase1 \
  --set webhook.image.pullPolicy=IfNotPresent
kubectl label namespace default kubetrust=enabled --overwrite
```

- [ ] **Step 3: Verify workload injection**

```bash
kubectl create deployment smoke --image=nginx -n default
kubectl wait --for=condition=available deployment/smoke -n default --timeout=60s
kubectl get deployment smoke -n default -o jsonpath='{.spec.template.spec.volumes[*].name}' | grep -q ca-certificates && echo "VOLUME OK"
kubectl get deployment smoke -n default -o jsonpath='{.spec.template.spec.containers[0].volumeMounts[*].name}' | grep -q ca-certificates && echo "MOUNT OK"
```

Expected: `VOLUME OK`, `MOUNT OK`.

- [ ] **Step 4: Verify exclusion**

```bash
kubectl annotate namespace default kubetrust.io/exclude-workloads="Deployment/excluded-app" --overwrite
kubectl create deployment excluded-app --image=nginx -n default
sleep 5
! kubectl get deployment excluded-app -n default -o jsonpath='{.spec.template.spec.volumes[*].name}' | grep -q ca-certificates && echo "EXCLUSION OK"
# cleanup
kubectl annotate namespace default kubetrust.io/exclude-workloads-
kubectl delete deployment smoke excluded-app -n default
```

Expected: `EXCLUSION OK` (no ca-certificates volume on the excluded deployment — the `!` negates grep's failure to find it).

- [ ] **Step 5: Commit**

```bash
git add build/test/
git commit -m "test: e2e smoke for workload injection and exclusions"
```

---

## Completion Criteria

- `go build ./...` and `go test ./... -race` pass under `build/`.
- All workload kinds inject via unit tests; exclusions (exact + glob) verified; mount overrides replace defaults; malformed annotations fail open.
- E2E smoke passes on a local cluster (Task 12).
- Stats engine records every decision (injected/excluded/noop/error) with kind/name/namespace/duration.
- Phase 2 plan can consume: `stats.Engine` (`Counters`, `Recent`, `Total`), `nsconfig.Resolver` (informer-backed implementation slot), `mutate.RequestMeta`/`Decision`.
