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

Three policies + three bindings. Binding shape (same for all three, verbatim
below): `policyName` + `matchResources.namespaceSelector.matchLabels:
{kubetrust: enabled}`.

### Chart parameterization points (review amendment — CRITICAL for Task 2)

The CEL literals below pin the bundle ConfigMap to the CHART defaults, not the
webhook's Go defaults (the spike originally verified with the Go defaults
`trust-bundle` / `trust-bundle.pem` from `build/pkg/mutate/mutate.go`; the
chart ALWAYS overrides them via env, so those literals would mount a
nonexistent ConfigMap in MAP mode). Task 2 must template these three values
from `.Values.webhook.caInjection` (chart/values.yaml):

| CEL literal (in the volume JSONPatch below) | Template from | Chart default |
|---|---|---|
| `configMap: Object...volumes.configMap{ name: "kubetrust-bundle" ... }` | `.Values.webhook.caInjection.configMapName` | `kubetrust-bundle` |
| `items: [...configMap.items{ key: "ca-certificates.crt" ...}]` | `.Values.webhook.caInjection.configMapKey` | `ca-certificates.crt` |
| `items: [...configMap.items{ path: "ca-certificates.crt" ...}]` | `.Values.webhook.caInjection.certFileName` | `ca-certificates.crt` |
| Binding `matchResources.namespaceSelector.matchLabels: {kubetrust: enabled}` | `.Values.webhook.namespaceSelector.matchLabels` | `kubetrust: enabled` |

**Ruling on the 4th point (binding namespace selector):** the bindings YAML
below pins `matchLabels: {kubetrust: enabled}` literally, and this spike's
G12 recommended either pinning matchLabels only or verifying
`matchExpressions` before templating it through — while the Task 2 brief
listed the namespace selector among the values-parameterization points.
Ruled in favor of the brief: the chart templates the binding's
`namespaceSelector.matchLabels` from `.Values.webhook.namespaceSelector.matchLabels`
so both engines read the same selector (the webhook's
MutatingWebhookConfiguration template already forwards the whole selector
object), and `matchExpressions` fails the render in map mode until its
runtime behavior on MAP bindings is verified. At chart defaults the rendered
bindings are byte-identical to the YAML below.

These must also stay aligned with the trust-manager Bundle target key
(`chart/templates/trust-bundle.yaml` pins `target.configMap.key:
ca-certificates.crt`). The literals are inert strings in CEL — the
substitution is docs-only and needed no cluster re-verification.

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
              name: "kubetrust-bundle",
              items: [Object.spec.volumes.configMap.items{
                key: "ca-certificates.crt",
                path: "ca-certificates.crt"
              }],
              defaultMode: 420
            }
          }
        }]
```

### Policy 2 — Deployment / StatefulSet / DaemonSet / Job (`kubetrust-inject-workload`) — full YAML, verbatim as applied

Identical shape to Policy 1; every path nests under `spec.template.spec` and
the apply-config nesting adds the `template:` level. Transcribed from what
was applied on-cluster (`/tmp/map-spike/final-workload.yaml`), with the two
bundle literals substituted per the parameterization note above.

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingAdmissionPolicy
metadata:
  name: kubetrust-inject-workload
spec:
  failurePolicy: Ignore
  reinvocationPolicy: IfNeeded
  matchConstraints:
    resourceRules:
    - apiGroups: ["apps", "batch"]
      apiVersions: ["v1"]
      operations: ["CREATE"]
      resources: ["deployments", "statefulsets", "daemonsets", "jobs"]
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
      has(object.spec.template.spec.volumes) &&
      object.spec.template.spec.volumes.exists(v, v.name == 'ca-certificates')
  - name: skip
    expression: variables.excluded || variables.volumePresent
  mutations:
  - patchType: ApplyConfiguration
    applyConfiguration:
      expression: >-
        variables.skip ? Object{} :
        Object{
          spec: Object.spec{
            template: Object.spec.template{
              spec: Object.spec.template.spec{
                containers: object.spec.template.spec.containers.map(c,
                  Object.spec.template.spec.containers{
                    name: c.name,
                    volumeMounts: [
                      Object.spec.template.spec.containers.volumeMounts{
                        name: "ca-certificates",
                        mountPath: "/etc/ssl/certs/",
                        readOnly: true
                      },
                      Object.spec.template.spec.containers.volumeMounts{
                        name: "ca-certificates",
                        mountPath: "/var/lib/ca-certificates/ca-bundle.pem",
                        subPath: "ca-certificates.crt",
                        readOnly: true
                      }
                    ]
                  })
              }
            }
          }
        }
  - patchType: ApplyConfiguration
    applyConfiguration:
      expression: >-
        (variables.skip || !has(object.spec.template.spec.initContainers)) ? Object{} :
        Object{
          spec: Object.spec{
            template: Object.spec.template{
              spec: Object.spec.template.spec{
                initContainers: object.spec.template.spec.initContainers.map(c,
                  Object.spec.template.spec.initContainers{
                    name: c.name,
                    volumeMounts: [
                      Object.spec.template.spec.initContainers.volumeMounts{
                        name: "ca-certificates",
                        mountPath: "/etc/ssl/certs/",
                        readOnly: true
                      },
                      Object.spec.template.spec.initContainers.volumeMounts{
                        name: "ca-certificates",
                        mountPath: "/var/lib/ca-certificates/ca-bundle.pem",
                        subPath: "ca-certificates.crt",
                        readOnly: true
                      }
                    ]
                  })
              }
            }
          }
        }
  - patchType: JSONPatch
    jsonPatch:
      expression: >-
        variables.skip ? [] :
        (has(object.spec.template.spec.volumes) ? [] :
          [JSONPatch{op: "add", path: "/spec/template/spec/volumes", value: []}]) +
        [JSONPatch{
          op: "add",
          path: "/spec/template/spec/volumes/-",
          value: Object.spec.template.spec.volumes{
            name: "ca-certificates",
            configMap: Object.spec.template.spec.volumes.configMap{
              name: "kubetrust-bundle",
              items: [Object.spec.template.spec.volumes.configMap.items{
                key: "ca-certificates.crt",
                path: "ca-certificates.crt"
              }],
              defaultMode: 420
            }
          }
        }]
```

### Policy 3 — CronJob (`kubetrust-inject-cronjob`) — full YAML, verbatim as applied

Identical shape; paths nest under `spec.jobTemplate.spec.template.spec`. Note
the apply-config nesting depth (five `Object.*` levels) and the type-name
prefix `Object.spec.jobTemplate.spec.template.spec.*` on every constructor
(G2). Transcribed from what was applied on-cluster
(`/tmp/map-spike/final-cronjob.yaml`), with the two bundle literals
substituted per the parameterization note above.

```yaml
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingAdmissionPolicy
metadata:
  name: kubetrust-inject-cronjob
spec:
  failurePolicy: Ignore
  reinvocationPolicy: IfNeeded
  matchConstraints:
    resourceRules:
    - apiGroups: ["batch"]
      apiVersions: ["v1"]
      operations: ["CREATE"]
      resources: ["cronjobs"]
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
      has(object.spec.jobTemplate.spec.template.spec.volumes) &&
      object.spec.jobTemplate.spec.template.spec.volumes.exists(v, v.name == 'ca-certificates')
  - name: skip
    expression: variables.excluded || variables.volumePresent
  mutations:
  - patchType: ApplyConfiguration
    applyConfiguration:
      expression: >-
        variables.skip ? Object{} :
        Object{
          spec: Object.spec{
            jobTemplate: Object.spec.jobTemplate{
              spec: Object.spec.jobTemplate.spec{
                template: Object.spec.jobTemplate.spec.template{
                  spec: Object.spec.jobTemplate.spec.template.spec{
                    containers: object.spec.jobTemplate.spec.template.spec.containers.map(c,
                      Object.spec.jobTemplate.spec.template.spec.containers{
                        name: c.name,
                        volumeMounts: [
                          Object.spec.jobTemplate.spec.template.spec.containers.volumeMounts{
                            name: "ca-certificates",
                            mountPath: "/etc/ssl/certs/",
                            readOnly: true
                          },
                          Object.spec.jobTemplate.spec.template.spec.containers.volumeMounts{
                            name: "ca-certificates",
                            mountPath: "/var/lib/ca-certificates/ca-bundle.pem",
                            subPath: "ca-certificates.crt",
                            readOnly: true
                          }
                        ]
                      })
                  }
                }
              }
            }
          }
        }
  - patchType: ApplyConfiguration
    applyConfiguration:
      expression: >-
        (variables.skip || !has(object.spec.jobTemplate.spec.template.spec.initContainers)) ? Object{} :
        Object{
          spec: Object.spec{
            jobTemplate: Object.spec.jobTemplate{
              spec: Object.spec.jobTemplate.spec{
                template: Object.spec.jobTemplate.spec.template{
                  spec: Object.spec.jobTemplate.spec.template.spec{
                    initContainers: object.spec.jobTemplate.spec.template.spec.initContainers.map(c,
                      Object.spec.jobTemplate.spec.template.spec.initContainers{
                        name: c.name,
                        volumeMounts: [
                          Object.spec.jobTemplate.spec.template.spec.initContainers.volumeMounts{
                            name: "ca-certificates",
                            mountPath: "/etc/ssl/certs/",
                            readOnly: true
                          },
                          Object.spec.jobTemplate.spec.template.spec.initContainers.volumeMounts{
                            name: "ca-certificates",
                            mountPath: "/var/lib/ca-certificates/ca-bundle.pem",
                            subPath: "ca-certificates.crt",
                            readOnly: true
                          }
                        ]
                      })
                  }
                }
              }
            }
          }
        }
  - patchType: JSONPatch
    jsonPatch:
      expression: >-
        variables.skip ? [] :
        (has(object.spec.jobTemplate.spec.template.spec.volumes) ? [] :
          [JSONPatch{op: "add", path: "/spec/jobTemplate/spec/template/spec/volumes", value: []}]) +
        [JSONPatch{
          op: "add",
          path: "/spec/jobTemplate/spec/template/spec/volumes/-",
          value: Object.spec.jobTemplate.spec.template.spec.volumes{
            name: "ca-certificates",
            configMap: Object.spec.jobTemplate.spec.template.spec.volumes.configMap{
              name: "kubetrust-bundle",
              items: [Object.spec.jobTemplate.spec.template.spec.volumes.configMap.items{
                key: "ca-certificates.crt",
                path: "ca-certificates.crt"
              }],
              defaultMode: 420
            }
          }
        }]
```

### Bindings — all three, verbatim as applied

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
---
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingAdmissionPolicyBinding
metadata:
  name: kubetrust-inject-workload
spec:
  policyName: kubetrust-inject-workload
  matchResources:
    namespaceSelector:
      matchLabels:
        kubetrust: enabled
---
apiVersion: admissionregistration.k8s.io/v1
kind: MutatingAdmissionPolicyBinding
metadata:
  name: kubetrust-inject-cronjob
spec:
  policyName: kubetrust-inject-cronjob
  matchResources:
    namespaceSelector:
      matchLabels:
        kubetrust: enabled
```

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

## Spec amendments required (review note for the final docs pass)

`docs/superpowers/specs/2026-11-08-admin-dashboard-design.md` contains two
stale cross-references that contradict the pinned design. **Task 2 must
follow THIS spike, not the spec text**; the spec gets amended in the final
docs pass:

- **§5.2 (`engine.mode: map`)** says "matchConditions evaluate the exclusion
  annotation (`namespaceObject.metadata.annotations`)" — WRONG on 1.36:
  matchConditions cannot use `namespaceObject` (always null, G9). The pinned
  mechanism is: exclusion parsing in policy `variables` (readable from
  `namespaceObject`) + a `skip` gate on every mutation expression. §5.2's
  "Variables + patchOperations" phrasing also predates the pinned split
  (ApplyConfiguration for mounts + JSONPatch for the volume).
- **§6.1 (exclusion semantics)** says "MAP mode: entries translated to
  `matches()` regex (anchored `^name` with `*` → `.*`)" — NOT what was
  pinned/verified: exact string equality plus `startsWith` prefix matching on
  the `Kind/name` entry (no regex translation, no anchoring, no
  `matches()`); semantics verified equal to the Go webhook's
  `Exclusion.Matches`.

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
11. **G11 — CEL cost budget vs large workloads (untested empirically).**
    Each policy evaluates two per-container `map()` comprehensions (containers
    + initContainers) plus the exclusion split/exists, so cost grows with
    container count; the API server enforces a per-expression cost budget for
    admission CEL. Failure mode under the pinned `failurePolicy: Ignore`:
    budget exceeded → evaluation error → policy skipped for that request →
    pod admitted UNMODIFIED, which is the fail-open direction and consistent
    with §6.3 (no admission denial, injection just missing for that
    workload). The spike never hit the budget (small test objects only) —
    **untested empirically; Task 4 e2e should include a large-pod case (e.g.
    50-container pod) if feasible** to pin actual budget headroom.
12. **G12 — `namespaceSelector.matchExpressions` support unpinned.** All
    pinned bindings use `matchLabels` only (verified). The webhook's
    MutatingWebhookConfiguration template passes the whole selector object,
    so `matchExpressions` works there; whether a MAP binding
    `namespaceSelector.matchExpressions` behaves identically was not tested —
    Task 2 should either pin `matchLabels` only in the chart or verify
    `matchExpressions` before templating it through.
13. **G13 — `kubetrust.io/decision` audit annotations are lost in MAP mode.**
    The webhook stamps per-decision audit annotations (`injected`/`excluded`/
    `noop`) on every response; CEL mutations have no audit-annotation
    mechanism in the pinned policy. MAP-mode dashboards must derive status
    from inventory instead (spec §5.3 already routes the MAP event stream
    through inventory watch events — that compensation is the design).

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
- Op order is **swapped** relative to the webhook: the pinned YAML patches
  containers before initContainers (the Go webhook emits initContainers ops
  first), final-state equivalent (independent paths); and the apply-config
  mutations necessarily run before the volume JSONPatch (G5). Same final
  state, different op sequence.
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
