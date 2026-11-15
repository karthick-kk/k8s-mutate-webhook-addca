# Engine Modes: Webhook vs MutatingAdmissionPolicy

kubetrust performs its mutation (mounting the trust bundle into pods) through a pluggable admission **engine**. This page is the operator's decision guide for the two modes and their status.

> **Status (Phase 5 — shipped):** Both modes ship. The chart renders a `MutatingWebhookConfiguration` in `engine.mode: webhook` (default) and `MutatingAdmissionPolicy` + `MutatingAdmissionPolicyBinding` resources in `engine.mode: map`. The MAP policies transcribe the CEL pinned and verified on a real Kubernetes 1.36 cluster in the [MAP CEL spike](superpowers/spikes/2026-11-15-map-cel-spike.md) — that spike is the source of truth for MAP-mode behavior on this page.

## At a glance

| | webhook mode (default) | map mode |
|---|---|---|
| Mechanism | Go admission webhook over a TLS round trip | In-process CEL in the API server via `MutatingAdmissionPolicy` + `MutatingAdmissionPolicyBinding` (`admissionregistration.k8s.io/v1`) |
| Cluster requirement | Any supported Kubernetes version | Kubernetes >= 1.36 (MAP API GA) |
| Admission latency stats | Available (p50/p95/p99) | N/A — dashboard widgets show a "map engine — admission stats unavailable" banner instead |
| Admission event stream | Per-decision events (injected/excluded/noop) | Fed by inventory watch events ("workload gained CA mount"); per-decision audit annotations do not exist in the CEL path |
| Inventory, drift, bundle, config UI | Full | Full (engine-agnostic) |
| Bare pods | Injected | Injected (pod policy) |
| Deployments / StatefulSets / DaemonSets / Jobs / CronJobs | Injected | Injected (workload + cronjob policies) |
| Custom mount-path override (`kubetrust.io/mount-paths`) | Supported | **Ignored** — standard mounts only (documented fallback ruling, see below) |
| TLS cert management for the admission plane | Required (certgen hook patches the `MutatingWebhookConfiguration` caBundle) | Not required for admission — the webhook pod's own TLS listener still starts, so the certgen create hook still provisions its secret; only the MWC-patch hook is skipped |
| Chart artifacts | `MutatingWebhookConfiguration` | `MutatingAdmissionPolicy` x3 + `MutatingAdmissionPolicyBinding` x3, capabilities-guarded |

## How to choose

**Choose webhook mode (the default) when:**

- Your cluster is older than 1.36, or you cannot guarantee every cluster the chart targets is 1.36+.
- You rely on admission latency percentiles in the dashboard Overview — webhook mode is the only mode that produces them.
- You want per-decision admission events (injected/excluded/noop) in the Events page rather than inventory-derived events.
- You use the `kubetrust.io/mount-paths` namespace annotation to override mount locations.

**Choose map mode when:**

- Every target cluster runs Kubernetes >= 1.36 and you want the mutation evaluated in-process by the API server — no TLS round trip, no admission webhook on the request path.
- You prefer policy-as-configuration: the same label/annotation configuration model is expressed in pinned CEL — three per-kind-group policies (pods; Deploy/StatefulSet/DaemonSet/Job; CronJob), each with an `excluded` variable parsing the `kubetrust.io/exclude-workloads` annotation (exact `Kind/name` matches and trailing-`*` prefix globs, same semantics as the webhook), a `volumePresent` idempotency gate, and mutations that attach mounts via ApplyConfiguration (SSA granular merge) and the volume via JSONPatch. Bindings select namespaces by label through `matchResources.namespaceSelector.matchLabels` (the chart forwards `webhook.namespaceSelector.matchLabels`; `matchExpressions` fails the render in map mode because its behavior on MAP bindings is unverified — spike gotcha G12).

The two modes share the entire configuration model — the `kubetrust=enabled` namespace label, exclusions, and the standard two mounts — and the dashboard's inventory, drift, bundle, and configuration pages behave identically. Switching modes changes *how* the mutation is enforced, not *what* is configured.

## Version requirements and safety rails

- The MAP templates are guarded by `.Capabilities.APIVersions.Has "admissionregistration.k8s.io/v1/MutatingAdmissionPolicy"`. If `engine.mode: map` is set on a cluster that does not serve the API, Helm renders nothing for the policies — the API server keeps admitting pods unmutated rather than failing the install, and `NOTES.txt` prints a loud warning with the downgrade command.
- Template-time behavior (helm 3.19.x): the guard evaluates against the cluster helm talks to. Without a cluster connection — plain `helm template`, `helm lint` — the MAP API is never discovered, so map mode renders no admission resources. To exercise the positive path without a cluster, pass `helm template --api-versions admissionregistration.k8s.io/v1/MutatingAdmissionPolicy`; the authoritative proof is the live 1.36 e2e (`build/test/e2e-map.sh`).
- The dashboard reports the engine the release was installed with (`ENGINE_MODE` env set by the chart): the header badge, /api/summary `engine` field, and the Settings page show `webhook` or `map`, and the Overview page swaps the webhook health card for the MAP banner in map mode.
- In MAP mode the chart does not create the `MutatingWebhookConfiguration`; the webhook pod still runs (dashboard + inventory + an idle admission listener).

## Stats degradation in MAP mode

The Overview page's webhook health card (replica view, p50/p95/p99, error %) is derived from the webhook's own admission handling. In MAP mode the mutation never passes through kubetrust's process, so:

- Admission latency widgets are replaced by a "map engine — admission stats unavailable" banner.
- The Events page is driven by inventory watch events (e.g. "workload gained CA mount") instead of per-decision admission events, which are less immediate and have no decision reason. Per-decision audit annotations (`kubetrust.io/decision`) do not exist in the CEL path (spike gotcha G13).
- `/metrics` remains available for Prometheus users. The only HA-sensitive numbers in either mode are the **inventory stats** (pod/workload counts each replica observes), which stay per-replica in both modes (default install is 1 replica); MAP mode has no admission stats at all — no latency percentiles, error rate, or per-decision events.
- `failurePolicy: Ignore` (spec §6.3 fail-open): a runtime expression error or CEL cost-budget overflow skips the policy for that request — the workload is admitted unmodified, never denied.

If admission latency visibility matters to you, stay on webhook mode.

## Custom mount-path overrides (fallback ruling)

The webhook mode supports the `kubetrust.io/mount-paths` namespace annotation. MAP v1 ships **standard mounts only**; the annotation is ignored in map mode (the dashboard UI notes this). Rationale, per the spike's fallback ruling (spec §15.1 / §6.2): admission CEL has no JSON parsing (spike gotcha G10), and conditional optional fields would require the panic-prone dynamic-construction path. Webhook mode keeps full mount-override support.

## Switching modes

Mode selection is a single Helm value, so switching is an upgrade:

```bash
# webhook mode (default)
helm upgrade kubetrust chart/ -n kubetrust-system --reuse-values

# map mode
helm upgrade kubetrust chart/ -n kubetrust-system --reuse-values \
  --set engine.mode=map
```

Switching to `webhook` reverses it: the `MutatingWebhookConfiguration` is recreated and the MAP policy/binding removed with the release. Because both modes read the same namespace labels and annotations, no per-namespace reconfiguration is needed on either switch. Note the ~30s API-server policy refresh when (re)entering map mode — workloads created immediately after the upgrade may be admitted unmutated (spike gotcha G6).
