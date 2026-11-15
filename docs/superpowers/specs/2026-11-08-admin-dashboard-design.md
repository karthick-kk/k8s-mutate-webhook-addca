# kubetrust Admin Dashboard — Design

**Date:** 2026-11-08
**Status:** Approved design, pending implementation plan
**Scope:** Full (all features below)

## 1. Overview & Goals

kubetrust ships a Kubernetes mutating admission webhook that injects a trust-bundle
ConfigMap (system CAs + custom CAs, consolidated by trust-manager) into pods in
labeled namespaces. Today it is operated entirely via kubectl: label namespaces,
guess which workloads got the mount, read webhook logs to see what happened.

This design adds an embedded admin dashboard to the webhook binary:

- **Observe** — which namespaces are enabled, which workloads (Deployments,
  StatefulSets, Jobs, CronJobs, DaemonSets, bare Pods) carry the CA mounts, trust
  bundle contents and expiry health, live admission/injection event feed.
- **Configure** — enable/disable namespaces, manage per-workload exclusions,
  per-namespace mount-path overrides — all from the browser.
- **Operate** — live stats widgets, webhook health, one-click rollout restart after
  bundle changes, audit trail of UI actions.
- **Evaluate** — a dual-engine architecture in which CA injection runs through the
  classic webhook (all cluster versions) *or* through CEL-based
  MutatingAdmissionPolicy (k8s >= 1.36, GA), so the product can evaluate the new
  in-process admission model.

## 2. Non-Goals

- No built-in authentication/SSO in v1 (network-secured; see §12). OIDC is a
  future addition.
- No multi-cluster aggregation.
- No history retention beyond the in-memory ring buffer (log aggregation covers
  persistence; the dashboard also exports JSON to stdout).
- No Grafana replacement — Prometheus `/metrics` is exposed for users who want
  long-term dashboards.

## 3. Decisions Summary

| Decision | Choice | Rationale |
|---|---|---|
| Dashboard topology | Embedded in webhook binary (go:embed UI, second HTTP server) | Single image, no extra deployment, webhook already has cluster access |
| Workload visibility | Intercept Pod **and** Deployment/StatefulSet/Job/CronJob/DaemonSet CREATE | Name-based exclusion becomes trivial; inventory is API-driven; mutation stays idempotent |
| Config store | Namespace label (`kubetrust=enabled`) + annotations | K8s-native, visible in kubectl, no CRD to maintain, same shape readable by both engines |
| Live stats source | In-process counters + event ring buffer, served via API/SSE; Prometheus `/metrics` also exposed | Zero external deps; caveat: per-replica view (see §15.2) |
| UI stack | Server-rendered Go templates + htmx + SSE + uPlot, hand-rolled CSS | Pure Go toolchain, tiny image, no node in CI |
| Design language | Mimic Portainer (portainer.io): dark navy sidebar + light content, dense operator tables, stat cards, status chips | Familiar mental model for the target user (platform/k8s admins); proven admin-console layout |
| Auth (v1) | Network-secured: dashboard on separate HTTP port, ClusterIP by default, optional Ingress/Contour HTTPProxy exposure via chart values; writes executed with the webhook ServiceAccount under scoped RBAC | Ship now; SSO later |
| Engine modes | `engine.mode: webhook \| map` | `map` = MutatingAdmissionPolicy (GA k8s 1.36); same label/annotation config model |
| v1 API review version | Migrate webhook from `admission/v1beta1` to `admission/v1` | v1beta1 stopped being sent by the API server in k8s 1.22; exclusion logic needs reliable Kind/name |

## 4. Architecture

One binary, two HTTP servers, shared in-process state:

```
                    ┌────────────────────────────────────────────┐
 API server ──────▶ │  Admission server :8443 (TLS)              │
 (CREATE events     │   /mutate → nsconfig resolve → exclusion   │
  pods+workloads)   │   check → inject → record event + counters │
                    ├────────────────────────────────────────────┤
 Browser ─────────▶ │  Dashboard server :8680 (HTTP)             │
                    │   UI (go:embed templates + htmx + uPlot)   │
                    │   REST API (htmx fragments + JSON)         │
                    │   SSE /api/events                          │
                    │   /metrics (Prometheus)                    │
                    ├────────────────────────────────────────────┤
                    │  Shared internals                          │
                    │   • namespace informer (labels/annotations)│
                    │   • workload informers (deploy/sts/job/    │
                    │     cronjob/ds + pods) → inventory index   │
                    │   • stats engine (counters + ring buffer)  │
                    │   • bundle reader (ConfigMap → x509 parse) │
                    └────────────────────────────────────────────┘
```

**Decoupling rule:** the admission path never depends on the dashboard server
being healthy. A dashboard outage must never affect pod creation.

### Package layout (under `build/`)

| Package | Purpose |
|---|---|
| `pkg/mutate` | Existing; extended: workload kinds, exclusion matching, mount-path overrides, admission/v1 |
| `pkg/nsconfig` | Namespace settings derived from label + annotations; informer-backed cache with API fallback |
| `pkg/stats` | Atomic counters, recent-events ring buffer, SSE hub, Prometheus collectors |
| `pkg/inventory` | Informers for workloads + pods; classification (Protected/Missing/Excluded); watch-event stream |
| `pkg/bundle` | Trust-bundle ConfigMap fetch + x509 parsing (subject, issuer, notBefore/notAfter, fingerprint) |
| `pkg/dashboard` | HTTP handlers, htmx fragment renderers, templates, static assets, audit recorder |
| `cmd/main.go` | Wiring, two servers, graceful shutdown, engine-mode flag |

### New dependencies

- `k8s.io/client-go` (informers, dynamic patching) — not currently a dependency
- `github.com/prometheus/client_golang` (metrics exposition incl. histograms)
- Static assets vendored into the repo: htmx (~14 KB), uPlot (~40 KB), sse.js — no CDN, no node toolchain

### Ports & services

| Port | Purpose | Security |
|---|---|---|
| 8443 (TLS) | Admission `/mutate`, existing probes on `/` | TLS, certificate as today |
| 8680 (HTTP) | Dashboard UI + API + SSE + `/metrics` + `/healthz` | Plain HTTP inside cluster; TLS terminates at Ingress/Contour when exposed |

## 5. Engine Modes

### 5.1 `engine.mode: webhook` (default — all cluster versions)

Chart renders the existing MutatingWebhookConfiguration, extended with rules:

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

The `namespaceSelector` (`kubetrust: enabled`) continues to pre-filter at the API
server, so the webhook only receives requests from enabled namespaces.

### 5.2 `engine.mode: map` (k8s >= 1.36)

Chart renders `MutatingAdmissionPolicy` + `MutatingAdmissionPolicyBinding`
(GA API: `admissionregistration.k8s.io/v1`). The policy expresses the same
mutation in CEL.

> Amended 2026-11-15, phase 5: see
> docs/superpowers/spikes/2026-11-15-map-cel-spike.md. On 1.36.4,
> `namespaceObject` is **null inside matchConditions**, so exclusions cannot
> live there. The pinned, live-cluster-verified mechanism:
> - Per-kind-group **policies** (Pod / Deploy+STS+DS+Job / CronJob) — single
>   mixed-kind policies get lenient type-checking, so path errors only surface
>   as per-request failures.
> - **Exclusions are evaluated in policy VARIABLES** via `namespaceObject`
>   (annotations), producing an `excluded` gate scalar; a `skip` variable
>   (`excluded || volumePresent`) gates every mutation (idempotency).
> - **Mutations are ApplyConfiguration mounts (containers + initContainers)
>   plus a single JSONPatch adding the volume** — NOT `patchOperations`
>   list-comprehension loops. ApplyConfiguration mutations must precede
>   JSONPatch in each policy.
> - **Binding** matches enabled namespaces via `matchResources.namespaceSelector.matchLabels`
>   (`kubetrust: enabled`) — not a CEL matchCondition.

The webhook's admission server can still run alongside (harmless), but the chart
does not create the MutatingWebhookConfiguration in map mode.

**Version guard:** template guarded by
`.Capabilities.APIVersions.Has "admissionregistration.k8s.io/v1/MutatingAdmissionPolicy"`;
if `engine.mode: map` is set on an older cluster, Helm renders nothing for the
policy and the dashboard shows a persistent red compatibility banner. NOTES.txt
warns at install time.
Amended 2026-11-15, phase 5: see docs/superpowers/spikes/2026-11-15-map-cel-spike.md —
the banner is now **implemented**: a one-shot startup discovery check
(`client.Discovery().ServerResourcesForGroupVersion("admissionregistration.k8s.io/v1")`
in cmd/main.go, run only when `ENGINE_MODE=map`) threads a warning through
`Deps.EngineWarning` → `/api/summary` `engineWarning` (omitempty) → persistent
red banner (`role="alert"`) on the Overview and Settings pages.

### 5.3 Mode comparison

| | webhook mode | map mode |
|---|---|---|
| Mutation | Go webhook (TLS round trip) | In-process CEL in API server |
| Admission latency stats | Available (p50/p95/p99) | N/A — widgets show "engine: MAP" state |
| Admission event stream | Per-decision (injected/excluded/noop) | Fed by inventory watch events ("workload gained CA mount") |
| Inventory, drift, bundle, config UI | Full | Full (engine-agnostic) |
| Bare pods | Injected | Injected (policy matches Pods) |
| TLS cert management for admission | Required (certgen hook, as today) | Not required |

## 6. Configuration Model

All configuration is namespace-scoped and identical for both engines.

| Mechanism | Key | Value | Set via |
|---|---|---|---|
| Enable injection | namespace label | `kubetrust=enabled` | UI toggle, kubectl, Helm `targetNamespaces` |
| Exclude workloads | namespace annotation | `kubetrust.io/exclude-workloads` = `Deployment/payments,Job/nightly-*,Pod/debug-shell` | UI exclusions editor, kubectl |
| Custom mount paths | namespace annotation | `kubetrust.io/mount-paths` = JSON array (§6.2) | UI mount editor, kubectl |

### 6.1 Exclusion semantics

- Entry format: `Kind/name`, comma-separated. Kinds: `Pod`, `Job`, `CronJob`,
  `Deployment`, `StatefulSet`, `DaemonSet`.
- Trailing `*` = prefix glob (`Job/nightly-*` matches `nightly-2026-11-08`).
- Webhook mode: prefix match in Go.
  Amended 2026-11-15, phase 5: see docs/superpowers/spikes/2026-11-15-map-cel-spike.md —
  the planned `matches()` regex translation was replaced with the pinned
  exact-equality + `startsWith` prefix approach in MAP mode (split on the
  `Kind/` prefix, `endsWith('*')` selects `object.metadata.name.startsWith(...)`
  vs `==`). Equivalent-or-safer: CEL `matches()` is RE2 (leftmost-first, no
  anchoring surprises avoided) but the equality/prefix form type-checks
  strictly and was verified per-request on the live 1.36 cluster.
- Injection happens at the workload level, but **excluding a workload does NOT
  exclude its derived pods** (amended 2026-11-15, phase 5 — the original
  "excluded automatically" claim is false for both engines): the exclusion
  matches the admitted object's Kind/name only, and each derived pod is a
  separate admission. The pod-level policy (or webhook) still injects derived
  pods unless `Pod/name-*` entries are added too. The CronJob caveat below is
  the UI's answer for the Job case.
- **CronJob caveat:** CronJob-derived Jobs get generated names (`<cronjob>-<suffix>`).
  The UI "exclude" action on a CronJob writes both `CronJob/name` and
  `Job/name-*` entries so derived Jobs are covered without owner-reference lookups.
- Exact match and globs only in v1; full regex is a future extension.

### 6.2 Mount-path override format

Annotation value is a JSON array; each entry replaces the default mounts:

```json
[
  {"mountPath": "/etc/ssl/certs/"},
  {"mountPath": "/opt/app/ca.pem", "subPath": "ca-certificates.crt"}
]
```

- Entry without `subPath`: directory-style mount of the bundle file
  (`ca-certificates.crt` lands inside the directory).
- Entry with `subPath`: single-file mount.
- All mounts are read-only.
- Absent annotation = default behavior exactly as today (the two default mounts:
  `/etc/ssl/certs/` and `/var/lib/ca-certificates/ca-bundle.pem` subPath mount).
- Present annotation **replaces** the defaults entirely.
- Parsed by the webhook (Go) and by the UI editor (validated before write).
- **MAP mode limitation:** building per-container JSONPatch from a JSON
  annotation in CEL is the hardest part of the policy (see §15 Risks). If the
  spike fails, MAP v1 ships standard mounts only and ignores the annotation
  (documented in the UI with a banner).

### 6.3 Fail-open principle

A malformed exclusion or mount annotation never blocks pod creation: the webhook
logs a warning event and proceeds with normal injection. The UI editor validates
syntax before anything is written, so in practice typos don't reach the cluster.

## 7. Admission Flow (webhook mode)

```
CREATE pod | deployment | sts | job | cronjob | ds
  → API server dispatches (namespaceSelector pre-filters disabled namespaces)
  → parse admission/v1 review; extract Kind, namespace, name, object
  → resolve nsconfig from informer cache (direct GET fallback if cache cold)
  → excluded? (Kind/name, glob)  → allow unmodified, record "excluded" event
  → CA volume already present in (pod spec | pod template)? (idempotency)
       → allow unmodified, record "noop" event
  → build JSON patch:
       pod:       /spec/volumes/-, /spec/containers/i/volumeMounts/-, initContainers
       workload:  /spec/template/spec/...
       cronjob:   /spec/jobTemplate/spec/template/spec/...
       honoring mount-paths annotation (default mounts if absent)
  → respond with patch
  → record event + counters (per kind, per namespace, decision, duration)
```

- Idempotency: presence of a volume named `ca-certificates` in the relevant pod
  spec/template means no-op (protects against double-injection now that both
  Pods and their owning workloads are intercepted).
- Per-request `recover()`: a panic returns allow-unmodified and records an error
  event — our bug must never fail a pod creation.
- `failurePolicy: Ignore` (current chart default, `webhook-configuration.yaml:37`)
  is preserved: a webhook outage allows pods through unmodified rather than
  blocking creation.

## 8. Inventory & Drift (engine-agnostic)

`pkg/inventory` runs informers for Deployments, StatefulSets, Jobs, CronJobs,
DaemonSets and Pods (cluster-wide list, in-memory index by namespace). For each
workload in an enabled namespace it classifies:

| Status | Meaning |
|---|---|
| Protected | Pod template contains the `ca-certificates` volume referencing the configured bundle ConfigMap |
| Missing | Enabled namespace, workload exists, template lacks the volume (created pre-labeling, or engine gap) |
| Excluded | Matches an exclusion entry in the namespace annotation |
| Pending | Workload just created; first sync not yet observed |

- Drift detection: pods in enabled namespaces whose spec lacks the mount (and
  whose owning workload isn't excluded) surface on the Workloads page filter and
  the Overview drift widget, with a suggested "Restart rollout" action.
- Coverage widget: protected pods / total pods in enabled namespaces.
- Informer watch events feed the MAP-mode event stream: when a workload gains or
  loses the CA mount, an event is emitted ("payments-api protected by map engine").
- Memory note: cluster-wide workload caching is standard for tools of this kind;
  namespace-filtered retention is a documented optimization path if large clusters
  need it (not built in v1).

## 9. Trust Bundle Page

`pkg/bundle` fetches the bundle ConfigMap (name/key from existing env config),
splits the PEM, parses each certificate with `crypto/x509`:

- Cert cards: subject, issuer, fingerprint (SHA-256, truncated display), notBefore/notAfter with countdown bar
- Expiry warnings: amber < 30 days, red < 7 days; Overview chip shows nearest expiry
- Source breakdown is informational (system CAs vs the custom CA Secret is
  inferred from issuer/subject heuristics; trust-manager does not tag origins)
- Raw PEM collapsible viewer; ConfigMap metadata (resourceVersion as
  last-changed proxy, bundle name/key)
- Self-signed/expired/parse-error certs surface as warning cards, not crashes

## 10. Dashboard UI

Server-rendered Go templates; htmx partial swaps; SSE live regions; uPlot charts.
Hand-rolled CSS, all assets embedded. **Design language mimics
[Portainer](https://www.portainer.io/)** — the admin-console layout k8s operators
already know (§10.1) — under the design guardrails in §10.3. Read-only mode
(`dashboard.readOnly: true`) hides write affordances server-side and returns 403
from write endpoints.

### 10.1 Layout (Portainer-style shell)

```
┌────────────┬──────────────────────────────────────────────────┐
│  SIDEBAR   │  header: page title · breadcrumb · theme toggle  │
│  (dark     ├──────────────────────────────────────────────────┤
│   navy,    │  content column (max-width, 8px-grid spacing)    │
│   fixed)   │                                                  │
│            │  ┌ stat card ┐ ┌ stat card ┐ ┌ stat card ┐ ...   │
│  logo      │  └───────────┘ └───────────┘ └───────────┘      │
│  Overview  │                                                  │
│  Namespaces│  ┌ panel: toolbar (search · filters · actions) ┐ │
│  Workloads │  │ dense data table (chips, row actions)       │ │
│  Trust     │  └─────────────────────────────────────────────┘ │
│  Bundle    │                                                  │
│  Events    │  drawers slide from right (YAML, editors)        │
│  Audit     │                                                  │
│  Settings  │                                                  │
│  ────────  │                                                  │
│  engine    │                                                  │
│  badge     │                                                  │
└────────────┴──────────────────────────────────────────────────┘
```

- Sidebar: grouped nav with SVG icons, active-item highlight, engine-mode badge
  and webhook version pinned at the bottom; collapses to icons on narrow viewports.
- Stat cards: icon + big tabular number + delta/trend line, Portainer style.
- Tables: compact operator density (~36–40 px rows), toolbar with search +
  filter chips + bulk-safe actions, status chips (Protected = green,
  Missing/Expired = red, Warning = amber, Excluded = gray), row action icons,
  checkbox column reserved for future bulk actions.
- Editors (exclusions, mount paths) and YAML/PEM viewers open as right-side
  drawers with a sticky footer (Cancel / Save), Portainer inspect-view pattern.
- Theme: light content + dark sidebar by default (Portainer's scheme), theme
  toggle provides full dark mode; both via CSS custom properties.

### 10.2 Pages

1. **Overview** — stat cards (namespaces enabled, workloads protected, pods
   protected, exclusions, injection rate 24 h, error rate); uPlot sparkline
   (mutations/min in webhook mode, workloads-protected-over-time in map mode);
   webhook health card (replica view, p50/p95/p99, error %) or engine banner
   (MAP); bundle health chip; drift count; live mini event feed (SSE, last 10).
2. **Namespaces** — table (name, status chip, protected count, exclusions count,
   mount-override indicator); enable/disable toggle (htmx POST → label patch →
   row fragment swap); per-namespace drawer: exclusions editor (kind dropdown +
   name + optional trailing `*`, validated client- and server-side), mount-path
   editor, disable confirmation listing affected protected workloads.
3. **Workloads** — unified table across the five workload kinds in enabled
   namespaces: kind, name, namespace, status, age; filters (kind, namespace,
   status, text); row actions: Restart rollout (Deployment/StatefulSet/DaemonSet
   only — Jobs/CronJobs show a disabled action with tooltip; confirm dialog;
   PATCH adding the `kubectl.kubernetes.io/restartedAt` timestamp annotation to
   `spec.template.metadata.annotations`), Exclude (writes
   namespace annotation), YAML drawer.
4. **Trust Bundle** — as §9.
5. **Events** — SSE live stream (timestamp, kind, name, namespace, decision,
   reason, engine); filter chips (decision, kind, namespace); pause with buffer;
   reconnect replays from ring buffer via `?since=` cursor.
6. **Audit** — UI action log (action, target, timestamp, source IP) recorded by
   the dashboard API to memory + stdout JSON (for log aggregation); admission
   decision summary counts. Honest limitation: network-secured auth means no user
   identity — source IP only.
7. **Settings** — engine mode + cluster-version compatibility result, read-only
   indicator, webhook version, bundle ConfigMap name/key/filename, HA stats
   scope note, docs links.

### 10.3 Design guardrails

Design mode: **Operate** — the visitor completes tasks; scanability,
consistency, and operator expectations outrank expression. Brand lives in
precise details. These guardrails are checkable rules for the UI phase; the
implementation starts by capturing them in a `DESIGN.md` (impeccable
`init`/`document`), and UI QA runs the impeccable mechanical detector plus a
single batched screenshot pass (desktop + narrow viewport together), one fix
batch, at most one confirm round.

**Tokens & system**

- All colors, spacing, radii, shadows, and font sizes are CSS custom properties
  (single token file); no raw hex outside the token file.
- 8 px spacing grid; content column max-width ~1280 px.
- Type scale: UI sans (system stack: Inter → system-ui), tabular numerals for
  all counters/timestamps, monospace only for YAML/PEM/glob entries.
- One vendored stroke-icon SVG set (Material-symbols subset); no emoji as UI
  icons, no icon mixing.

**Color & status semantics**

- Palette: dark navy sidebar, single primary blue for actions, neutral grays
  for structure; semantic colors reserved: green = protected/ok, amber =
  warning/expiry < 30 d, red = error/missing/expiry < 7 d, gray = excluded/
  disabled. Nothing else may use semantic colors.
- WCAG AA contrast for all text and status chips in both themes; chips pair
  color with text labels (never color-only status).

**Components & states**

- Component inventory built once, reused everywhere: table, stat card, chip,
  drawer, confirm dialog, toast, toggle, filter bar, empty state. No one-off
  styling of these patterns.
- Every table implements four states: loading (skeleton), empty (with the
  action that fixes it, e.g. "no enabled namespaces — enable one"), error
  (retry), and populated.
- Every async action gives feedback within 100 ms (button spinner/optimistic
  row state) and a terminal toast (success/error with actionable message).
- Destructive or state-changing actions (disable namespace, exclude workload,
  restart rollout) always confirm, naming the affected objects and their count.
- Focus states: visible focus ring on all interactive elements; tables,
  drawers, and dialogs keyboard-navigable (Esc closes drawer, focus trap in
  dialogs); icon buttons carry aria-labels.

**Motion & data integrity**

- Motion is subtle and purposeful: 150–200 ms ease-out transitions on drawers,
  chips, and htmx swaps; SSE updates swap content in place (no full-page flash,
  no layout shift from late-arriving data — reserve row height).
- Live regions (event feed, stat deltas) use aria-live="polite".
- No text in images; no charts without axis labels/units and a data table
  fallback (uPlot legend + values on hover).
- uPlot for all time series; no second charting lib.

**Bans**

- No alert()/confirm() — native dialogs are the toast/dialog components.
- No CSS frameworks (Tailwind, Bootstrap) — tokens + hand-rolled components
  only; vendored htmx/uPlot/SSE assets are the entire third-party surface.
- No gradients/glow on functional controls; no animation longer than 250 ms;
  no auto-playing carousels or decorative motion.
- No CDN requests — every asset embedded in the binary (offline clusters are a
  real deployment target).

## 11. API Surface (dashboard server :8680)

```
GET  /                                    UI shell + pages (server-rendered)
GET  /api/summary                         Overview widget data (single call)
GET  /api/namespaces                      list + settings + counts
POST /api/namespaces/{name}/enable
POST /api/namespaces/{name}/disable
PUT  /api/namespaces/{name}/exclusions    {"entries": ["Deployment/payments", ...]}
PUT  /api/namespaces/{name}/mount-paths   {"paths": [{mountPath, subPath?}, ...]}
GET  /api/workloads?kind=&namespace=&status=&q=
POST /api/workloads/{kind}/{ns}/{name}/restart
GET  /api/bundle                          parsed certs + metadata
GET  /api/events                          SSE; `?since=` replay cursor
GET  /api/audit
GET  /metrics                             Prometheus
GET  /healthz                             dashboard probe target
```

- htmx flows use fragment responses (row/drawer/card partials). The same handlers
  negotiate JSON with `?format=json` (or `Accept`), giving scripting/CI access free.
- Write endpoints are rejected with 403 in read-only mode.
- Validation errors return 400 with field-level messages (used by the editors).

## 12. Security Model

- Dashboard defaults to ClusterIP on plain HTTP — access via `kubectl port-forward`
  or `kubectl proxy`. Exposure over Ingress/Contour is opt-in via values and the
  user supplies TLS + any ingress-level auth.
- Writes execute with the webhook's ServiceAccount under the scoped RBAC in §14.
  Read-only mode (`dashboard.readOnly: true`) removes all write permissions from
  the RBAC as well — defense in depth.
- No secrets are rendered in the UI (the custom-CA Secret is never displayed;
  only the bundle ConfigMap contents, which are public-by-design trust material).
- SSE and API same-origin; no cross-site writes (JSON content-type + same-origin
  check on write endpoints).
- Admission path is untouched by dashboard security (separate port, separate
  failure domain).

## 13. Error Handling

| Failure | Behavior |
|---|---|
| Namespace cache miss (cold start / API blip) | Webhook falls back to direct GET; admission never blocks on dashboard health |
| K8s API unreachable from dashboard | UI banner "Cluster connection lost"; widgets show last-known values with stale indicator; writes fail with actionable message |
| Malformed exclusion/mount annotation | Warning event logged; injection proceeds (fail-open, §6.3) |
| Write conflict (concurrent annotation edit) | Retry once on optimistic-concurrency error; then "configuration changed, reload" toast |
| Invalid glob entry from UI | Rejected at validation; never persisted |
| SSE disconnect | htmx auto-reconnect + `?since=` replay |
| MAP mode on cluster < 1.36 | Nothing rendered by Helm (capabilities guard); red compatibility banner in UI; NOTES.txt warning |
| Webhook panic | recover → allow-unmodified + error event (never fail pod creation) |

## 14. Chart Changes

New values (additive, defaults preserve current behavior):

```yaml
engine:
  mode: webhook            # webhook | map
dashboard:
  enabled: true
  readOnly: false
  port: 8680
  service:                 # exposed on the main webhook service as second port
    port: 80
  ingress:
    enabled: false
    className: nginx
    host: kubetrust.example.com
    tls:
      enabled: true
      secretName: kubetrust-ui-tls
  contour:
    enabled: false         # mutually exclusive with ingress
    fqdn: kubetrust.example.com
    tls:
      secretName: kubetrust-ui-tls
```

Templates:

- `deployment.yaml`: add http container port, dashboard env (`ENGINE_MODE`,
  `DASHBOARD_READ_ONLY`), liveness `/healthz` on http port
- `service.yaml`: second port `dashboard`
- `ingress.yaml` / `httpproxy.yaml`: values-guarded, mutually exclusive
  (template-level conflict check)
- `mutatingadmissionpolicy.yaml` + binding: map mode only, capabilities-guarded
- `webhook-configuration.yaml`: extended rules (webhook mode only)
- `rbac.yaml` (new/extended for webhook SA):
  - namespaces: get/list/watch/patch
  - deployments/statefulsets/daemonsets: get/list/watch/patch (patch = restart)
  - jobs/cronjobs: get/list/watch
  - configmaps: get/list/watch (bundle)
  - events: create (audit/notification events)
  - map mode: mutatingadmissionpolicies/bindings get/list/watch
- `values-production.yaml` / `values-dev.yaml` updated with example UI exposure
- Docs: values reference, ingress examples (nginx + Contour), engine-mode
  decision guide

## 15. Risks & Open Items

1. **MAP CEL complexity (spike first).** Building per-container volumeMount
   JSONPatch ops via CEL list comprehensions is provable but hairy; reading the
   mount-paths JSON annotation in CEL is harder still. **Phase 5 begins with a
   spike**; fallback (documented): MAP v1 = exclusions + standard mounts, custom
   paths deferred.
   Amended 2026-11-15, phase 5: see docs/superpowers/spikes/2026-11-15-map-cel-spike.md —
   the spike ran on a live 1.36 cluster and pinned the architecture; "CEL
   expressions unit-tested with cel-go parser/type-checker against golden
   policy YAML" is **superseded**: expressions were validated empirically on
   the live cluster, and regression protection is the automated structural
   fidelity guard (`build/test/map-fidelity.sh`, spike YAML ↔ helm render
   deep-compare) plus the MAP-mode e2e (`build/test/e2e-map.sh`, gated).
2. **HA stats are per-replica.** Widgets show the serving replica's view
   (default install is 1 replica). Fan-out aggregation across peer pods via
   endpoints is a v1.5 enhancement; `/metrics` exists for Prometheus users.
3. **Cluster-wide informer memory.** Standard for this tool class; namespace
   filtering documented as the optimization path.
4. **Audit has no user identity** under network-secured auth (source IP only) —
   resolved when OIDC lands.
5. **admission/v1 migration** touches the existing hot path — covered by the
   existing + new table-driven tests before any dashboard work depends on it.

## 16. Testing Strategy

TDD throughout (project workflow).

- `pkg/mutate`: table-driven — every workload kind (pod template paths incl.
  cronjob nesting), idempotency, exclusion exact/glob/no-match, mount-path
  override shapes, admission/v1 round-trip, panic recovery.
- `pkg/nsconfig`: annotation parse/format round-trips, glob→regex translation
  (Go prefix ↔ CEL), fail-open on garbage input.
- `pkg/stats`: counter concurrency (`-race`), ring-buffer eviction, SSE fan-out,
  cursor replay.
- `pkg/inventory`: fake informers — status classification, drift detection,
  watch-event generation.
- `pkg/bundle`: PEM split/parse, expiry classification, malformed-cert handling.
- `pkg/dashboard`: httptest per endpoint — read-only 403s, validation rejects,
  fragment rendering, JSON negotiation; template render smoke test per page.
- MAP artifacts: Amended 2026-11-15, phase 5: see
  docs/superpowers/spikes/2026-11-15-map-cel-spike.md — cel-go
  parser/type-checker validation and golden-file tests are **superseded**:
  expressions were validated empirically on a live 1.36 cluster, and the
  automated guards are the structural fidelity script
  (`build/test/map-fidelity.sh`: spike-pinned YAML ↔ helm render deep-compare)
  plus the gated MAP-mode e2e (`build/test/e2e-map.sh`).
- E2E (extend existing k3d/kind scripts): deploy chart → label ns → create
  deployment/job/pod → dashboard API reports Protected → toggle exclusion →
  Excluded → restart rollout. MAP-mode e2e as a separate make target gated on a
  1.36+ kind node image (skipped when unavailable).

## 17. Implementation Phases

Each phase is independently shippable.

1. **Core webhook** — admission/v1 migration, workload-kind interception,
   exclusions, mount-path overrides, stats engine (pure Go, TDD).
2. **Dashboard backend** — API endpoints, informers/inventory, bundle parser,
   SSE hub, Prometheus metrics.
3. **UI** — seven pages, htmx/SSE wiring, editors; starts by capturing
   PRODUCT.md + DESIGN.md (impeccable init) encoding the Portainer-style
   language and §10.3 guardrails; ends with the impeccable detector + one
   batched screenshot QA pass (desktop + narrow viewport).
4. **Chart + docs** — ports/RBAC, ingress + HTTPProxy templates, values
   reference, exposure guide.
5. **MAP engine** — CEL spike → policy + binding templates → validation →
   MAP-mode e2e.
