# kubetrust Helm Chart

Kubernetes mutating webhook for automatic CA certificate injection into pods, with a built-in admin dashboard.

## Introduction

This chart deploys a mutating admission webhook that automatically injects CA certificate trust bundle into pods running in labeled namespaces. It uses trust-manager's Bundle CRD to combine custom CA certificates with system CA certificates into a unified trust bundle ConfigMap, which is then mounted into pods.

The webhook binary also serves an **admin dashboard** (Overview, Namespaces, Workloads, Trust Bundle, Events, Audit, Settings) on the same pod — see [Dashboard](#dashboard) below.

**trust-manager is included as a subchart** and will be automatically installed with kubetrust unless disabled.

## Prerequisites

- Kubernetes 1.19+
- Helm 3.0+
- cert-manager is **NOT required** - trust-manager can run standalone

## Installing the Chart

```bash
# First, update chart dependencies to download trust-manager
cd chart
helm dependency update

# Install with default values
helm install kubetrust . -n kubetrust-system --create-namespace

# Or install with custom values
helm install kubetrust . -n kubetrust-system --create-namespace -f custom-values.yaml
```

**Note**: The `helm dependency update` command downloads the trust-manager chart from the Jetstack repository. This is required before the first installation.

The install is self-converging on a fresh cluster: the Bundle CRD ships in `chart/crds/`, the Bundle CR is applied as a weighted post-install hook (after the trust-manager webhook patch job), and namespace templates skip resources that already exist — no manual patching is required.

## Upgrading

```bash
helm repo update   # if installed from a repo
helm upgrade kubetrust <chart> -n kubetrust-system --reuse-values
```

Upgrading from **v1.x** to **v2.0** (the trust-manager 0.26.0 / CVE-fix release):

1. **Delete any leftover `trust-manager-tls` Secret** from a previous release before upgrading. Older releases created it as an `Opaque` Secret; 0.26.0 renders it as `kubernetes.io/tls` and the type is immutable, so a stale Secret blocks the upgrade:

   ```bash
   kubectl delete secret trust-manager-tls -n kubetrust-system --ignore-not-found
   ```

2. **Webhook TLS is now self-contained by default.** `trust-manager.app.webhook.tls.helmCert.enabled` defaults to `true`: the subchart generates its webhook cert at template time (genCA) and inlines the caBundle into its ValidatingWebhookConfiguration — no cert-manager required. If you run cert-manager and want the Issuer/Certificate path instead, set it to `false`:

   ```bash
   helm upgrade kubetrust <chart> -n kubetrust-system --reuse-values \
     --set trust-manager.app.webhook.tls.helmCert.enabled=false
   ```

3. The chart's own certgen hook jobs (auto-generated webhook TLS) are now gated off when `helmCert.enabled=true` — they only render for the cert-manager path. No action needed; this is automatic.

The default image tag moved from `latest` to `v2.0.0`. If you pin `webhook.image.tag` yourself, set it to `v2.0.0` (or later) to pick up the CVE fixes (golang.org/x/net, trust-manager 0.26.0, pinned kubectl/trust-pkg images).

## Dashboard

The chart ships an admin dashboard served by the webhook binary (disabled with `dashboard.enabled=false`):

- **7 pages**: Overview (stat cards + live sparkline), Namespaces (enable/disable, exclusions, mount-path overrides), Workloads (protected/missing/excluded status, restart rollout for controller workloads), Trust Bundle (per-cert expiry inspector), Events (live SSE admission stream), Audit (UI action log), Settings.
- **Dark-default grey palette** with teal accent; theme toggle included.
- **Live updates** via Server-Sent Events — no page reload needed.
- **Write actions** (enable/disable namespace, exclusions, restarts) are gated by `dashboard.readOnly` and rejected when cross-site (`Sec-Fetch-Site`/`Origin` guards). With `readOnly: true` the write affordances are not rendered at all and the API answers `403`.

Quick access with port-forward (the dashboard rides on the main service as the `dashboard` port, `dashboard.service.port: 80`):

```bash
kubectl --context <ctx> port-forward -n kubetrust-system svc/kubetrust 18080:80
# open http://localhost:18080
```

For cluster-external access see [Exposing the Dashboard](#exposing-the-dashboard). For how the admission engine itself is selected (webhook or MutatingAdmissionPolicy), see [docs/engine-modes.md](../docs/engine-modes.md).

## Configuration

The following tables list every configurable parameter and its default. All values also live in [values.yaml](values.yaml).

### Webhook Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `webhook.image.repository` | Webhook container image repository | `karthickk/kubetrust` |
| `webhook.image.tag` | Webhook container image tag | `v2.0.0` |
| `webhook.image.pullPolicy` | Image pull policy | `Always` |
| `webhook.replicas` | Number of webhook replicas | `1` |
| `webhook.resources.limits.cpu` | CPU limit | `500m` |
| `webhook.resources.limits.memory` | Memory limit | `128Mi` |
| `webhook.resources.requests.cpu` | CPU request | `250m` |
| `webhook.resources.requests.memory` | Memory request | `64Mi` |

### Webhook Service

The webhook admission endpoint (:8443) and the dashboard share one Service.

| Parameter | Description | Default |
|-----------|-------------|---------|
| `webhook.service.name` | Service name | `kubetrust` |
| `webhook.service.type` | Service type | `ClusterIP` |
| `webhook.service.port` | Admission service port (TLS) | `443` |
| `webhook.service.targetPort` | Admission container port | `8443` |

### Webhook RBAC and Namespace Selector

| Parameter | Description | Default |
|-----------|-------------|---------|
| `webhook.rbac.create` | Create RBAC for the webhook's service account (namespace reads) | `true` |
| `webhook.namespaceSelector.matchLabels` | Only pods in namespaces matching this selector are mutated | `{kubetrust: enabled}` |

### TLS Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `webhook.tls.certPEM` | TLS certificate (PEM). If empty, certificates are auto-generated using Helm hooks | `""` |
| `webhook.tls.keyPEM` | TLS key (PEM) | `""` |
| `webhook.tls.caPEM` | CA certificate for the webhook `caBundle` | `""` |
| `webhook.tls.existingSecret` | Name of existing secret containing TLS cert/key (ignores `certPEM`/`keyPEM`/`caPEM`) | `""` |
| `webhook.tls.certKey` | Key in the secret holding the certificate | `tls.crt` |
| `webhook.tls.keyKey` | Key in the secret holding the key | `tls.key` |
| `webhook.tls.caKey` | Key in the secret holding the CA | `ca.crt` |

### CA Injection Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `webhook.caInjection.configMapName` | ConfigMap containing the trust bundle to mount | `kubetrust-bundle` |
| `webhook.caInjection.configMapKey` | Key in the ConfigMap | `ca-certificates.crt` |
| `webhook.caInjection.certFileName` | Filename when mounted in pods | `ca-certificates.crt` |

### Dashboard

| Parameter | Description | Default |
|-----------|-------------|---------|
| `dashboard.enabled` | Serve the dashboard UI/API on the webhook pod | `true` |
| `dashboard.readOnly` | Disable all write actions (UI hides them server-side, API returns `403`) | `false` |
| `dashboard.port` | Dashboard container port (HTTP, in-cluster only) | `8680` |
| `dashboard.service.port` | Service port fronting the dashboard | `80` |

### Dashboard Exposure

Expose the dashboard externally. **`dashboard.ingress` and `dashboard.contour` are mutually exclusive** — enabling both fails the Helm render (even when `dashboard.enabled=false`; the misconfiguration stays loud). Exposure requires `dashboard.enabled=true` (the default): with it `false`, no Ingress or HTTPProxy is rendered at all — there is no dashboard backend to route to. The admission endpoint (:8443) is never exposed; only the dashboard service port is routed. The TLS secret must be provided by you.

| Parameter | Description | Default |
|-----------|-------------|---------|
| `dashboard.ingress.enabled` | Expose via a standard Kubernetes `Ingress` | `false` |
| `dashboard.ingress.className` | Ingress class | `nginx` |
| `dashboard.ingress.host` | Ingress host | `kubetrust.example.com` |
| `dashboard.ingress.tls.enabled` | Add a TLS block to the Ingress | `true` |
| `dashboard.ingress.tls.secretName` | Secret with the TLS cert/key (user-supplied) | `kubetrust-ui-tls` |
| `dashboard.contour.enabled` | Expose via a Contour `HTTPProxy` | `false` |
| `dashboard.contour.fqdn` | HTTPProxy virtual-host FQDN | `kubetrust.example.com` |
| `dashboard.contour.tls.secretName` | Secret with the TLS cert/key; empty renders no TLS block (user-supplied) | `kubetrust-ui-tls` |

### Custom CA Configuration

| Parameter | Description | Default |
|-----------|-------------|---------|
| `customCA.pem` | Custom CA certificate content (PEM format); written to the chart-managed `custom-ca-certificates` ConfigMap in the release namespace and added as a Bundle source | `""` |
| `customCA.existingSecret` | Name of an existing **ConfigMap** holding the CA; used as the Bundle source directly. Must already exist in the trust namespace — `trust-manager.app.trust.namespace`, which defaults to `kubetrust-system` (the chart's documented install location); set that value to your release namespace when installing elsewhere. The chart neither creates nor copies it. Mutually exclusive with `customCA.pem` (setting both fails the render) | `""` |
| `customCA.existingSecretKey` | Key in the existing ConfigMap holding the CA | `ca.crt` |
| `customCA.existingSecretKind` | Kind of the object named by `existingSecret`. Only `"ConfigMap"` is supported — trust-manager bundle sources accept only ConfigMaps; `"Secret"` (or any other kind) fails the render | `ConfigMap` |

**Note**: Bundle sources resolve relative to the trust namespace — `trust-manager.app.trust.namespace`, which the chart defaults to `kubetrust-system` (the documented install location). Install the release into `kubetrust-system` or set that value to your release namespace; otherwise the sources of BOTH paths (`pem` and `existingSecret`) surface as `SourceNotFound` and the trust bundle never syncs. The `existingSecret` source points at the user's object itself, so a missing or misnamed ConfigMap has the same effect — verify it exists in the trust namespace before installing.

### Certificate Generator

Helm-hook job that generates the webhook TLS certificates when none are provided.

| Parameter | Description | Default |
|-----------|-------------|---------|
| `certGenerator.enabled` | Enable automatic certificate generation | `true` |
| `certGenerator.image.repository` | Certificate generator image | `registry.k8s.io/ingress-nginx/kube-webhook-certgen` |
| `certGenerator.image.tag` | Certificate generator image tag | `v1.4.0` |
| `certGenerator.image.pullPolicy` | Image pull policy | `IfNotPresent` |
| `certGenerator.serviceAccount.create` | Create a service account for the certgen jobs | `true` |
| `certGenerator.serviceAccount.name` | Service account name (empty → `<fullname>-certgen`) | `""` |
| `certGenerator.rbac.create` | Create the secrets Role/Binding shared by the certgen jobs and the trust-manager hook jobs (both create/get secrets under the same ServiceAccount); `false` breaks both job sets' secret operations. The webhook-configuration patch ClusterRole/Binding is **not** gated on this flag — it renders whenever either webhook patch job renders | `true` |
| `certGenerator.resources` | Resource requests/limits for the hook job containers (consumed by the trust-manager cert/patch jobs; certgen job containers carry the same values inline) | small (10m/32Mi requests, 100m/64Mi limits) |
| `certGenerator.certValidityDays` | Certificate validity in days | `365` |

**Note on shared hook resources**: the certgen ServiceAccount, the secrets Role/Binding and the webhook-configuration patch ClusterRole/Binding are shared with the trust-manager hook jobs (which run under the same ServiceAccount). They render whenever **either** the certgen jobs need them (`certGenerator.enabled` with no user-provided TLS) **or** `trustManager.enabled` is set — so `certGenerator.enabled=false` or `webhook.tls.existingSecret` still yields a working trust-manager install path.

### Trust Manager

| Parameter | Description | Default |
|-----------|-------------|---------|
| `trustManager.enabled` | Install trust-manager as a subchart | `true` |
| `trustManager.patchJob.kubectlImage` | Shell-less kubectl image used by the post-install patch job (waits for trust-manager readiness and replaces its validating webhook `failurePolicy` with `Ignore` so the Bundle hook is not denied) | `registry.k8s.io/kubectl:v1.37.4` |

**Note on `trust-manager.crds.enabled`**: the chart sets `trust-manager.crds.enabled=false` on purpose. The Bundle CRD is installed from the parent chart's `crds/` directory instead of the subchart templates — Helm applies `crds/` before every template and hook on install and upgrade, which removes the fresh-cluster race where the Bundle CR is validated against a CRD that does not exist yet. Leave this at the default; flipping it on would define the CRD twice. Also note that Helm never upgrades or deletes `crds/` content on upgrade or uninstall — if a future chart version bumps the CRD schema, apply the updated file manually (`kubectl apply -f chart/crds/`).

**Note on `trust-manager.*` (subchart) defaults**: `trust-manager.app.trust.namespace` pins the trust source namespace to `kubetrust-system`; `trust-manager.app.webhook.tls.approverPolicy.enabled` is `false` (approver-policy CRD is not required); `trust-manager.crds.enabled` is `false` (see above). You can configure trust-manager further by adding values under the `trust-manager` key — see the [trust-manager documentation](https://github.com/cert-manager/trust-manager) for available options.

### Namespaces and Labels

| Parameter | Description | Default |
|-----------|-------------|---------|
| `namespace.skipCreation` | Skip creating the release namespace template (set `true` when using `helm install --create-namespace`) | `false` |
| `targetNamespaces` | Namespaces to create and label for mutation. Namespaces that ALREADY EXIST are **not** labeled — label them manually: `kubectl label ns <name> kubetrust=enabled trust=enabled` | `[]` |
| `commonLabels` | Labels applied to all chart resources | `{}` |
| `commonAnnotations` | Annotations applied to all chart resources | `{}` |

### Release Name Overrides

Standard Helm helpers consumed by the chart templates (not present in `values.yaml`; set them explicitly to override naming):

| Parameter | Description | Default |
|-----------|-------------|---------|
| `nameOverride` | Replaces the chart name in generated resource names | unset |
| `fullnameOverride` | Replaces the fully qualified release name | unset |

### Engine Mode

| Parameter | Description | Default |
|-----------|-------------|---------|
| `engine.mode` | Admission engine: `webhook` renders a `MutatingWebhookConfiguration` and the Go webhook performs every mutation; `map` renders `MutatingAdmissionPolicy` + `MutatingAdmissionPolicyBinding` (CEL evaluated in-process by the API server) and no webhook configuration | `webhook` |

`engine.mode: map` requires Kubernetes >= 1.36 (`admissionregistration.k8s.io/v1` MutatingAdmissionPolicy, GA). On a cluster that does not serve the API, the capabilities guard renders **no admission resources at all** — pods are admitted unmutated and `NOTES.txt` prints a warning. The MAP binding's namespace selector forwards `webhook.namespaceSelector.matchLabels` only; `matchExpressions` fails the render in map mode (unverified on MAP bindings — spike gotcha G12). The dashboard reports the active engine (`ENGINE_MODE` env) and shows MAP banners when `map` is selected. See [docs/engine-modes.md](../docs/engine-modes.md) for the decision guide and mode comparison.

Both engines read the same configuration model: the `kubetrust=enabled` namespace label and the `kubetrust.io/exclude-workloads` annotation. Switching modes is a `helm upgrade --set engine.mode=...` away.

## Usage Examples

### Example 1: Basic Installation with Auto-Generated Certificates

```bash
helm install kubetrust chart/ -n kubetrust-system --create-namespace
```

### Example 2: Installing with Custom CA Certificate

Create a `values.yaml` file:

```yaml
customCA:
  pem: |
    -----BEGIN CERTIFICATE-----
    MIIDXTCCAkWgAwIBAgIJAKL0UG+mRkmLMA0GCSqGSIb3DQEBCwUAMEUxCzAJBgNV
    ...
    -----END CERTIFICATE-----

targetNamespaces:
  - default
  - production
```

Install:

```bash
helm install kubetrust chart/ -n kubetrust-system --create-namespace -f values.yaml
```

### Example 3: Using Custom Image Registry

```yaml
webhook:
  image:
    repository: my-registry.com/kubetrust/webhook
    tag: v2.0.0
    pullPolicy: IfNotPresent
```

### Example 4: Providing Your Own TLS Certificates

```yaml
webhook:
  tls:
    certPEM: |
      -----BEGIN CERTIFICATE-----
      ...
      -----END CERTIFICATE-----
    keyPEM: |
      -----BEGIN PRIVATE KEY-----
      ...
      -----END PRIVATE KEY-----
    caPEM: |
      -----BEGIN CERTIFICATE-----
      ...
      -----END CERTIFICATE-----

certGenerator:
  enabled: false
```

### Example 5: Using Different ConfigMap for CA Injection

```yaml
webhook:
  caInjection:
    configMapName: my-custom-ca-bundle
    configMapKey: ca-bundle.crt
    certFileName: trusted-ca.crt
```

### Example 6: Read-Only Dashboard

```yaml
dashboard:
  readOnly: true
```

## Exposing the Dashboard

The examples below render exactly what the chart's `ingress.yaml` / `httpproxy.yaml` templates produce. Enable **one** of them — both together fail the render.

### Option A: Kubernetes Ingress (nginx class)

```yaml
dashboard:
  ingress:
    enabled: true
    className: nginx
    host: kubetrust.example.com
    tls:
      enabled: true
      secretName: kubetrust-ui-tls
```

Rendered shape: `Ingress` with `ingressClassName: nginx`, a TLS section (`hosts: [kubetrust.example.com]`, `secretName: kubetrust-ui-tls`), and a single rule routing `/` (Prefix) to service `kubetrust`, port name `dashboard`. Create the TLS secret yourself in the release namespace before installing:

```bash
kubectl create secret tls kubetrust-ui-tls \
  --cert=tls.crt --key=tls.key -n kubetrust-system
```

### Option B: Contour HTTPProxy

```yaml
dashboard:
  contour:
    enabled: true
    fqdn: kubetrust.example.com
    tls:
      secretName: kubetrust-ui-tls
```

Rendered shape: `HTTPProxy` with `virtualhost.fqdn: kubetrust.example.com` (plus `virtualhost.tls.secretName` when set — omit `tls.secretName` to render a plain-HTTP virtual host) and one route on `/` to service `kubetrust`, port name `dashboard`. `permitInsecure: false` means plaintext HTTP to the FQDN is redirected/refused by Contour when TLS is configured. Create the TLS secret yourself in the release namespace.

## Labeling Namespaces for Mutation

For the webhook to mutate pods in a namespace, the namespace must be labeled:

```bash
kubectl label namespace default kubetrust=enabled
kubectl label namespace production kubetrust=enabled
```

Or use the `targetNamespaces` value to automatically create and label namespaces during installation. Note the limitation: **only newly created namespaces get labeled**. A namespace that already exists (e.g. `default`) is left untouched by the chart — label it manually:

```bash
kubectl label ns <name> kubetrust=enabled trust=enabled
```

## Verifying the Installation

1. Check that the webhook pod is running:
```bash
kubectl get pods -n kubetrust-system
```

2. Check the webhook configuration:
```bash
kubectl get mutatingwebhookconfiguration
```

3. Deploy a test pod in a labeled namespace:
```bash
kubectl label namespace default kubetrust=enabled
kubectl run test-pod --image=nginx -n default
kubectl get pod test-pod -n default -o yaml | grep -A 5 volumeMounts
```

You should see the CA certificate volume mounted at `/etc/ssl/certs/`.

4. Check the dashboard answers:
```bash
kubectl --context <ctx> port-forward -n kubetrust-system svc/kubetrust 18080:80
curl -sf http://localhost:18080/healthz
```

## Uninstalling the Chart

```bash
helm uninstall kubetrust -n kubetrust-system
```

**Bundle is not removed by uninstall.** The Bundle CR (`<fullname>-bundle`, e.g. `kubetrust-bundle` for the default release name) is a Helm *hook* (`post-install,post-upgrade`), not part of the release manifest — `helm get manifest` does not list it, so `helm uninstall` leaves it behind. The Bundle is cluster-scoped; delete it explicitly:

```bash
kubectl delete bundle kubetrust-bundle
```

The synced trust bundle ConfigMap (`kubetrust-bundle`) stays in each enabled workload namespace and can be removed separately if desired.

## Troubleshooting

### Webhook Pod Not Starting

Check the pod logs:
```bash
kubectl logs -n kubetrust-system -l app=kubetrust
```

### Certificates Not Auto-Generated

Check the cert generation job:
```bash
kubectl get jobs -n kubetrust-system
kubectl logs -n kubetrust-system job/kubetrust-certgen-create
```

### Pods Not Being Mutated

1. Verify namespace is labeled: `kubectl get namespace <name> --show-labels`
2. Check webhook configuration: `kubectl get mutatingwebhookconfiguration -o yaml`
3. Check webhook service: `kubectl get svc -n kubetrust-system`
4. Verify trust bundle ConfigMap exists: `kubectl get configmap kubetrust-bundle`
5. Check Bundle CR status: `kubectl get bundle kubetrust-bundle -o yaml`

### Bundle Not Created After Install

The Bundle hook runs only after trust-manager is ready and its validating webhook can serve (the patch job replaces `failurePolicy` with `Ignore`). If the hook fails, inspect the patch and Bundle jobs:

```bash
kubectl get jobs -n kubetrust-system
kubectl logs -n kubetrust-system job/kubetrust-trust-manager-patch
```

### Dashboard Unreachable or Write Actions Rejected

- No response via port-forward: confirm `dashboard.enabled=true` and hit `/healthz`.
- `403` on writes: `dashboard.readOnly` is set, or the request was flagged as cross-site — operate the dashboard from its same origin (port-forward or the configured Ingress/HTTPProxy host).

## Parameters Reference

For a complete list of parameters, see the [values.yaml](values.yaml) file.
