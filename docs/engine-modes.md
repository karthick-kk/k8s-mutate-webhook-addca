# Engine Modes: Webhook vs MutatingAdmissionPolicy

kubetrust performs its mutation (mounting the trust bundle into pods) through a pluggable admission **engine**. This page is the operator's decision guide for the two modes and their status.

> **Status (Phase 4):** Only the **webhook mode ships today** — the chart renders a `MutatingWebhookConfiguration` and the Go webhook performs every mutation. The MAP mode and its `engine.mode` value are **planned for Phase 5** (the policy templates do not exist in `chart/templates/` yet, and `values.yaml` has no `engine` key yet). Everything below about MAP mode describes the design from the [admin dashboard spec](superpowers/specs/2026-11-08-admin-dashboard-design.md#5-engine-modes), not shipped behavior.

## At a glance

| | webhook mode (ships today) | map mode (planned, Phase 5) |
|---|---|---|
| Mechanism | Go admission webhook over a TLS round trip | In-process CEL in the API server via `MutatingAdmissionPolicy` + `MutatingAdmissionPolicyBinding` |
| Cluster requirement | Any supported Kubernetes version | Kubernetes >= 1.36 (`admissionregistration.k8s.io/v1` GA) |
| Admission latency stats | Available (p50/p95/p99) | N/A — dashboard widgets show an "engine: MAP" state instead |
| Admission event stream | Per-decision events (injected/excluded/noop) | Fed by inventory watch events ("workload gained CA mount") |
| Inventory, drift, bundle, config UI | Full | Full (engine-agnostic) |
| Bare pods | Injected | Injected (policy matches Pods) |
| TLS cert management for admission | Required (certgen hook, as today) | Not required |
| Chart artifacts | `MutatingWebhookConfiguration` (with extended rules) | `MutatingAdmissionPolicy` + `MutatingAdmissionPolicyBinding`, capabilities-guarded |

## How to choose

**Choose webhook mode (the default) when:**

- Your cluster is older than 1.36, or you cannot guarantee every cluster the chart targets is 1.36+.
- You rely on admission latency percentiles in the dashboard Overview — webhook mode is the only mode that produces them.
- You want per-decision admission events (injected/excluded/noop) in the Events page rather than inventory-derived events.

**Choose MAP mode when (once Phase 5 ships):**

- Every target cluster runs Kubernetes >= 1.36 and you want the mutation evaluated in-process by the API server — no TLS round trip, no admission webhook certificates to generate and rotate (the certgen hook disappears in this mode).
- You prefer policy-as-configuration: the same label/annotation configuration model is expressed in CEL, with the binding matching `namespaceObject.metadata.labels['kubetrust'] == 'enabled'`, `matchConditions` evaluating the exclusion annotation, and CEL variables + patch operations building the JSON Patch (volume + per-container volumeMounts).

The two modes share the entire configuration model — namespaces, exclusions, mount-path overrides — and the dashboard's inventory, drift, bundle, and configuration pages behave identically. Switching modes changes *how* the mutation is enforced, not *what* is configured.

## Version requirements and safety rails (planned behavior)

- The MAP templates are guarded by `.Capabilities.APIVersions.Has "admissionregistration.k8s.io/v1/MutatingAdmissionPolicy"`. If `engine.mode: map` is set on an older cluster, Helm renders nothing for the policy — the API server keeps admitting pods unmutated rather than failing the install.
- The dashboard performs a discovery check at startup and shows a persistent red compatibility banner when MAP mode is selected on a cluster that does not serve the API.
- `NOTES.txt` warns at install time when the selected mode does not match the cluster.
- In MAP mode the chart does not create the `MutatingWebhookConfiguration`; the webhook's admission server can still run alongside harmlessly.

## Stats degradation in MAP mode

The Overview page's webhook health card (replica view, p50/p95/p99, error %) is derived from the webhook's own admission handling. In MAP mode the mutation never passes through kubetrust's process, so:

- Admission latency widgets are replaced by an "engine: MAP" state.
- The Events page is driven by inventory watch events (e.g. "workload gained CA mount") instead of per-decision admission events, which are less immediate and have no decision reason.
- `/metrics` remains available for Prometheus users. The only HA-sensitive numbers in either mode are the **inventory stats** (pod/workload counts each replica observes), which stay per-replica in both modes (default install is 1 replica); MAP mode has no admission stats at all — no latency percentiles, error rate, or per-decision events.

If admission latency visibility matters to you, stay on webhook mode.

## Switching modes (once Phase 5 ships)

Mode selection will be a single Helm value, so switching is an upgrade:

```bash
# webhook mode (default today)
helm upgrade kubetrust chart/ -n kubetrust-system --reuse-values

# map mode (planned Phase 5)
helm upgrade kubetrust chart/ -n kubetrust-system --reuse-values \
  --set engine.mode=map
```

Switching to `webhook` reverses it: the `MutatingWebhookConfiguration` is recreated and the MAP policy/binding removed with the release. Because both modes read the same namespace labels and annotations, no per-namespace reconfiguration is needed on either switch.
