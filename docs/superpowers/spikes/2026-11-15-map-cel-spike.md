# MAP CEL Spike — kubetrust Phase 5 (2026-11-15)

Status: **DONE — feasibility confirmed with a pinned, empirically verified
architecture.** Everything below was executed on a real k8s 1.36 cluster.

## Cluster

- kind v0.31.0, node image `kindest/node:v1.36.4` (the `v1.36.0` tag does NOT
  exist on Docker Hub; `v1.36.4` and `v1.36.1` are the pullable tags).
- Cluster name: `kubetrust-map36`, context `kind-kubetrust-map36`.
- `kubectl api-resources`: `mutatingadmissionpolicies` and
  `mutatingadmissionpolicybindings` served at **`admissionregistration.k8s.io/v1`** (GA).
- Plugin confirmed loaded: `Loaded 15 mutating admission controller(s) ...
  MutatingAdmissionPolicy, MutatingAdmissionWebhook` (MAP runs **before**
  webhooks; ServiceAccount admission runs **before** MAP, so the projected SA
  volume/mounts are already present in `object` when MAP evaluates).

## Answers to the six empirical questions

### Q1 — One policy vs several?

**One policy matching pods+workloads compiles leniently and dispatches
correctly at runtime, but per-kind (per kind-group) policies are the pinned
choice because:**

- A policy whose `matchConstraints` covers pods AND deployments is accepted at
  creation even when an expression uses a Deployment-only path
  (`object.spec.template.spec...`) — the type-checker is **lenient/dyn** for
  multi-kind policies; path mistakes are NOT caught at apply time.
- At runtime the unguarded wrong path fails per request: `no such key:
  template` → with `failurePolicy: Fail` the pod is **rejected**; with
  `Ignore` the policy silently skips.
- `object.kind` ternary dispatch DOES work at runtime (verified: pod got the
  pod-branch patch, deployment the workload-branch patch), but typed
  `Object.*` constructor names are **root-path-dependent** (see gotcha G2),
  which makes typed values impossible in a mixed-kind policy.
- Pinned: **3 policies by kind-group** — Pod (`/spec`), Deploy+STS+DS+Job
  (`/spec/template/spec` — identical field paths and identical typed
  constructor names for all four kinds), CronJob
  (`/spec/jobTemplate/spec/template.spec`). Single-kind-group policies get
  strict type-checking and schema-validated typed values.

### Q2 — API version

`admissionregistration.k8s.io/v1` on 1.36.4. The v1 schema differs from the
old v1alpha1 docs: **no `admissionReviewVersions` field**, **no variable
`type` field** (inferred), and **`spec.reinvocationPolicy` is REQUIRED**
(apply fails with `spec.reinvocationPolicy: Required value` without it).
Mutations are a list of `{patchType: ApplyConfiguration|JSONPatch, ...}`.

### Q3 — namespaceObject

- **Available in `variables` and `mutations` expressions** — annotations and
  labels are readable (`namespaceObject.metadata.annotations['...']`, `'k' in
  ...`).
- **NOT available in `matchConditions`** — it always evaluates to null there
  (documented restriction, verified implicitly: exclusion logic therefore
  lives in variables + the mutation gate, NOT in matchConditions).
- Map key access on a possibly-absent map errors at runtime (`no such key:
  labels`) — always guard with `has(...)` / `'key' in ...` first.

### Q4 — variables + jsonPatch / empty lists

- `JSONPatch{...}` construction is **only declared in
  `mutations.jsonPatch` expressions**. In `variables` it is an undeclared
  reference; a variable that would hold JSONPatch objects compiles as `dyn`
  and the jsonPatch expression then rejects it (`must evaluate to
  list(JSONPatch) but got dyn`).
- Typed `Object.*` constructors are likewise **mutation-expression-only**.
- Therefore: variables carry **gate scalars only** (`excluded`,
  `volumePresent`, `skip`); the patch/config construction lives inline in the
  mutation expressions.
- An expression returning `[]` (empty list) or `Object{}` (empty apply config)
  applies **zero changes** — verified: excluded pods and pods with a
  pre-existing `ca-certificates` volume are created untouched. Multiple
  mutations apply **cumulatively and in order** (verified: two JSONPatch
  mutations each contributed; two policies both contributed; op order within
  one patch array is RFC-6902 sequential).

### Q5 — flattening / reduce

- Two-variable comprehensions (`list.map(x, i, expr)`) are **NOT available**
  in MAP on 1.36.4 (`undeclared reference to 'i'`, both in variables and
  mutations) — despite the CEL docs claiming TwoVarComprehensions for 1.33+.
- `reduce` is **not available** at all.
- Available instead: single-variable `map/filter/exists`, **`indexOf`**
  (k8s list library), `split/join/substring/trim/size` (strings ext v2),
  `dyn()`, `jsonpatch.escapeKey()`.
- The flattening problem disappears entirely with the pinned architecture:
  mounts use **ApplyConfiguration** (SSA granular merge — index-free, no
  per-container JSONPatch paths), so no list-of-lists is ever built.

### Q6 — failurePolicy / reinvocationPolicy

- `reinvocationPolicy` is **required** (v1). Pinned: `IfNeeded`.
- `failurePolicy`: pinned **`Ignore`** (spec §6.3 fail-open). With `Fail`, a
  runtime expression error rejects workload creation; with `Ignore` the policy
  is skipped for that request. Verified: the full behavior matrix is identical
  under both (our expressions are guarded, so garbage annotations never error —
  they simply don't match, and injection proceeds).
- Reinvocation composition: a second mutating policy modifying the object
  afterwards did NOT produce duplicates — exactly one `ca-certificates`
  volume, exactly the two mounts (SSA merge by name/mountPath is idempotent;
  `volumePresent` sees the updated object on re-invocation and gates the
  JSONPatch).

## The pinned architecture (final YAML, verbatim)

Three policies + three bindings. Binding shape (same for all three):

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingAdmissionPolicyBinding
metadata:
  name: kubetrust-inject-pod
spec:
  policyName: kubetrust-inject-pod
  matchResources:
    namespaceSelector:
      matchLabels:
        kubetrust: enabled
```

### Policy 1 — Pods (`kubetrust-inject-pod`)

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingAdmissionPolicy
metadata:
  name: kubetrust-inject-pod
spec:
  failurePolicy: Ignore
  reinvocationPolicy: IfNeeded
  matchConstraints:
    resourceRules:
    - apiGroups: [""]
      apiVersions: ["v1"]
      operations: ["CREATE"]
      resources: ["pods"]
  variables:
  - name: excluded
    expression: >-
      has(namespaceObject.metadata.annotations) &&
      'kubetrust.io/exclude-workloads' in namespaceObject.metadata.annotations ?
      namespaceObject.metadata.annotations['kubetrust.io/exclude-workloads']
        .split(',')
        .map(e, e.trim())
        .exists(e,
          e.startsWith(object.kind + '/') &&
          (e.substring(object.kind.size() + 1).endsWith('*') ?
            object.metadata.name.startsWith(e.substring(object.kind.size() + 1, e.size() - 1)) :
            object.metadata.name == e.substring(object.kind.size() + 1))) :
      false
  - name: volumePresent
    expression: >-
      has(object.spec.volumes) &&
      object.spec.volumes.exists(v, v.name == 'ca-certificates')
  - name: skip
    expression: variables.excluded || variables.volumePresent
  mutations:
  # ORDER RULE (gotcha G5): ApplyConfiguration mutations MUST come before
  # JSONPatch mutations in the same policy, or the apply-config is silently dropped.
  - patchType: ApplyConfiguration
    applyConfiguration:
      expression: >-
        variables.skip ? Object{} :
        Object{
          spec: Object.spec{
            containers: object.spec.containers.map(c,
              Object.spec.containers{
                name: c.name,
                volumeMounts: [
                  Object.spec.containers.volumeMounts{
                    name: "ca-certificates",
                    mountPath: "/etc/ssl/certs/",
                    readOnly: true
                  },
                  Object.spec.containers.volumeMounts{
                    name: "ca-certificates",
                    mountPath: "/var/lib/ca-certificates/ca-bundle.pem",
                    subPath: "ca-certificates.crt",
                    readOnly: true
                  }
                ]
              })
          }
        }
  - patchType: ApplyConfiguration
    applyConfiguration:
      expression: >-
        (variables.skip || !has(object.spec.initContainers)) ? Object{} :
        Object{
          spec: Object.spec{
            initContainers: object.spec.initContainers.map(c,
              Object.spec.initContainers{
                name: c.name,
                volumeMounts: [
                  Object.spec.initContainers.volumeMounts{
                    name: "ca-certificates",
                    mountPath: "/etc/ssl/certs/",
                    readOnly: true
                  },
                  Object.spec.initContainers.volumeMounts{
                    name: "ca-certificates",
                    mountPath: "/var/lib/ca-certificates/ca-bundle.pem",
                    subPath: "ca-certificates.crt",
                    readOnly: true
                  }
                ]
              })
          }
        }
  - patchType: JSONPatch
    jsonPatch:
      expression: >-
        variables.skip ? [] :
        (has(object.spec.volumes) ? [] :
          [JSONPatch{op: "add", path: "/spec/volumes", value: []}]) +
        [JSONPatch{
          op: "add",
          path: "/spec/volumes/-",
          value: Object.spec.volumes{
            name: "ca-certificates",
            configMap: Object.spec.volumes.configMap{
              name: "trust-bundle",
              items: [Object.spec.volumes.configMap.items{
                key: "trust-bundle.pem",
                path: "ca-certificates.crt"
              }],
              defaultMode: 420
            }
          }
        }]
```

### Policy 2 — Deployment / StatefulSet / DaemonSet / Job (`kubetrust-inject-workload`)

Identical to Policy 1 except:

- `matchConstraints`: `apiGroups: ["apps", "batch"]`, `resources:
  ["deployments", "statefulsets", "daemonsets", "jobs"]`
- name: `kubetrust-inject-workload`
- Every `/spec/` JSON-Patch path becomes `/spec/template/spec/...`
- Every `object.spec.X` becomes `object.spec.template.spec.X`
- Apply-config type names nest accordingly:
  `Object.spec{template: Object.spec.template{spec:
  Object.spec.template.spec{...}}}` with constructors named
  `Object.spec.template.spec.containers`,
  `Object.spec.template.spec.containers.volumeMounts`,
  `Object.spec.template.spec.initContainers`,
  `Object.spec.template.spec.initContainers.volumeMounts`,
  `Object.spec.template.spec.volumes`,
  `Object.spec.template.spec.volumes.configMap`,
  `Object.spec.template.spec.volumes.configMap.items`.
- volumeMounts are constructed as
  `Object.spec.template.spec.containers.volumeMounts{...}` etc.

### Policy 3 — CronJob (`kubetrust-inject-cronjob`)

Identical to Policy 1 except:

- `matchConstraints`: `apiGroups: ["batch"]`, `resources: ["cronjobs"]`
- name: `kubetrust-inject-cronjob`
- JSON-Patch paths: `/spec/jobTemplate/spec/template/spec/...`
- CEL object paths: `object.spec.jobTemplate.spec.template.spec.X`
- Apply-config nesting:
  `Object.spec{jobTemplate: Object.spec.jobTemplate{spec:
  Object.spec.jobTemplate.spec{template:
  Object.spec.jobTemplate.spec.template{spec:
  Object.spec.jobTemplate.spec.template.spec{...}}}}}` with constructors named
  `Object.spec.jobTemplate.spec.template.spec.containers`,
  `...containers.volumeMounts`, `...initContainers`,
  `...initContainers.volumeMounts`, `...volumes`,
  `...volumes.configMap`, `...volumes.configMap.items`.

## Verified behavior matrix (all GREEN)

| Test | Result |
|---|---|
| Bare pod, no volumes/mounts, automount off | volume created (`add /spec/volumes []` ensure + append); container volumeMounts created with both default mounts |
| Normal pod (SA volume/mount present) | SA entries preserved; volume appended; mounts merged after existing |
| Pod with initContainers, one with pre-existing mounts | init mounts created / preserved+appended respectively; container mounts too |
| Multi-container pod | both containers patched (index-free) |
| Deployment / StatefulSet / DaemonSet / Job | injected at `spec.template.spec`, initContainers included |
| CronJob | injected at `spec.jobTemplate.spec.template.spec` |
| Idempotency (user-owned `ca-certificates` volume + own mount) | NOTHING injected (gate), user's volume/mount untouched — webhook-identical |
| Exclusion exact (`Pod/t5-excluded`, `Deployment/dep-gone`) | untouched |
| Exclusion glob (`Pod/glob-*` matches `glob-123`, not `globother`; `CronJob/nightly-*` + `Job/nightly-*` cover CronJob-derived jobs) | untouched / injected correctly |
| Garbage annotation (`notvalid,,  , Pod/,  ///x`) under Fail AND Ignore | injected (fail-open, §6.3) |
| Off-namespace pod (no `kubetrust=enabled` label) | untouched |
| Reinvocation composition (late label-mutating policy) | no duplicate volume, no duplicate mounts |

## Gotchas (pinned empirically)

1. **G1 — apiserver PANIC on certain JSONPatch values (1.36.4 bug).**
   `JSONPatch` `value` being (a) a **list containing typed `Object.*`
   elements** (e.g. full-list volume add), or (b) any **object-valued patch
   produced inside `.map()`**, crashes the request with
   `reflect.Set: value of type *structpb.Struct is not assignable to type
   *structpb.Value` (cel-go `baseList.ConvertToNative`,
   `evaluatePatchExpression`) and the apiserver logs `Observed a panic`
   (recovered; request lost). Safe shapes, verified: single typed object as
   value (not inside a list), empty-list `value: []`, scalar values,
   map-produced JSONPatch with scalar values. The pinned policy avoids every
   panic shape: volume value = single typed object; mounts go through
   ApplyConfiguration.
2. **G2 — typed constructor names are root-field-path-dependent.**
   `Object.spec.configMap` compiles but fails at runtime; the runtime requires
   the full path from the object root: `Object.spec.volumes.configMap`,
   `Object.spec.volumes.configMap.items`. Same for
   `Object.spec.containers.volumeMounts` vs
   `Object.spec.initContainers.volumeMounts` — structurally identical types
   MUST use the field path of the field being constructed. This makes typed
   constructors unusable in multi-kind policies (names differ per kind) — a
   second reason for per-kind-group policies.
3. **G3 — ApplyConfiguration may not set atomic fields.** The volume
   could not be injected via apply-config: `configMap.items` is an atomic
   array (`invalid ApplyConfiguration: may not mutate atomic arrays ...:
   .spec.volumes[0].configMap.items`). Volumes therefore go through JSONPatch;
   `containers`/`initContainers`/`volumeMounts` are granular lists (merge keys
   `name`/`mountPath`) and merge fine.
4. **G4 — JSON Patch `add` on an existing path REPLACES** (RFC 6902). An
   unguarded `add /spec/volumes []` wipes existing volumes (observed: SA
   projected volume destroyed → dangling mounts). The ensure op is guarded by
   `has(object.spec.volumes)` exactly like the Go webhook's nil check.
5. **G5 — mutation ORDER inside one policy matters.** With
   `[JSONPatch, ApplyConfiguration, ...]` the apply-config mutations were
   **silently dropped** (volume landed, mounts never did — no error). With
   `[ApplyConfiguration..., JSONPatch]` everything lands. Pinned order:
   apply-config mutations first, JSONPatch last.
6. **G6 — policy/binding propagation is not instant.** Policies/bindings are
   picked up on a refresh cycle (~30s observed: `policy_source.go:248]
   refreshing policies`). Sub-second apply→create sequences race the sync and
   the policy silently doesn't fire. E2E tests must wait (>=30-40s) after
   applying policies before creating objects.
7. **G7 — unguarded map key access errors.** `object.metadata.labels['run']`
   on a label-less pod → `no such key: labels` → with Fail, request rejected;
   with Ignore, policy skipped. Always guard with `has()`/`in`.
8. **G8 — strict map-literal type unification.** A CEL map literal with
   mixed value types (`{"a": "s", "b": true}`) fails to compile (`expected
   type 'string' but found 'bool'`); once one value is `dyn(...)`, ALL values
   must be `dyn(...)`. Mixed-type JSON is only cleanly built via typed
   `Object.*` constructors (mutation expressions only).
9. **G9 — `matchConditions` cannot use `namespaceObject`** (always null) —
   exclusions live in variables + the mutation gate, not matchConditions.
10. **G10 — no JSON parsing in admission CEL.** No `json()`, `jsonparse()`,
    `parseJson()`, `base64.decode()` (probed; all undeclared).

## Fallback ruling (spec §15.1 / §6.2) — INVOKED for mount-path overrides

**Ruling: MAP v1 ships standard mounts only; the `kubetrust.io/mount-paths`
namespace annotation is IGNORED in MAP mode (documented in the UI with a
banner).** Rationale:

- Admission CEL has no JSON parsing (G10); parsing the annotation would
  require hand-rolled splitting of a JSON array (quote/escape/whitespace
  handling) — far beyond the ~2-variables-of-ugly threshold.
- Optional `subPath` fields require conditional object construction; typed
  constructors can't omit fields, and dyn-map mixing is the panic-prone path
  (G8/G1).
- Webhook mode keeps full mount-override support (fail-open §6.3); MAP mode
  behaves as if the annotation is absent (the two default mounts). This
  matches the documented fallback in spec §6.2.

## Deviations from the webhook's op-level shape (final-state equivalent)

- Per-container mounts: the webhook emits ensure-array + per-mount `/-`
  appends with literal container indices; MAP uses one SSA-merged
  ApplyConfiguration for all containers (granular mergeKey `mountPath`
  appends without touching existing mounts — verified). Same final state.
- Volume: webhook emits ensure + `/-` append; MAP emits the same two ops
  (guarded ensure `[]` + append) — op-for-op equivalent.
- Op ORDER (initContainers-before-containers) is preserved inside the
  apply-config; the apply-config mutations run before the volume JSONPatch
  (G5), which does not affect the final state.
- Edge case: a container that ALREADY has a mount at exactly
  `/etc/ssl/certs/` gets that mount's fields overwritten by SSA (merge key)
  where the Go webhook would append a duplicate. Harmless divergence; noted
  for the dashboard's drift view.

## Cluster lifecycle

- Created: `kind create cluster --name kubetrust-map36 --image
  kindest/node:v1.36.4` (v1.36.0 tag missing; v1.36.4 = newest pullable).
- Prior kubectl context (`k3d-kubetrust-dev`) recorded; restored after
  teardown. Cluster deleted after the spike.
- Scratch manifests live under `/tmp/map-spike/` (NOT committed).
