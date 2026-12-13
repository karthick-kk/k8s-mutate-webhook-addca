# kubetrust — test & live-verification suite

Everything needed to build the webhook image, stand up a cluster, install the
chart, and verify CA-trust injection end to end with both admission engines.

All commands run from the repository root unless stated otherwise.

---

## Layout

| File | What it does | Needs a cluster |
|------|--------------|-----------------|
| `values-test.yaml` | Dev/test values: mkcert CA, trust-manager in `kubetrust-system`, approver-policy off. Consumed by every e2e script. | — |
| `map-fidelity.sh` | Offline guard: deep-compares the chart's rendered MAP policies/bindings against the pinned spike YAML. Run after any CEL/template edit. | no |
| `dev-k3d.sh` | Full dev validation on **k3d** (k3s): builds image, installs chart, deploys samples, verifies injection, port-forwards the dashboard on `:18080`. | creates one |
| `e2e-kind.sh` | Webhook-mode smoke on **kind**: build → cluster → load → helm → assert injection + exclusion annotation. | creates one |
| `e2e-dashboard.sh` | Dashboard API smoke on **kind**: `/healthz`, `/api/summary`, namespaces, exclusions, workload restart, SSE events, `/metrics`, plus live RBAC checks. | creates one |
| `e2e-map.sh` | **MAP mode** proof on **k8s 1.36 kind** (gated): asserts no MutatingWebhookConfiguration, 3 policies + 3 bindings, API-server injection for Deployment/Job/CronJob, exclusion, MAP banners, 50-container CEL budget. | creates one |

```
tests/
├── README.md            ← this file
├── values-test.yaml
├── map-fidelity.sh
├── dev-k3d.sh
├── e2e-kind.sh
├── e2e-dashboard.sh
└── e2e-map.sh
```

---

## Prerequisites

| Tool | Purpose | Notes |
|------|---------|-------|
| `docker` | build/load the image | |
| `kubectl` | cluster access | scripts add `~/.arkade/bin` to `PATH` |
| `helm` | chart install | v3.19+ verified; v4 untested |
| `python3` | JSON assertions | PyYAML required by `map-fidelity.sh` |
| `k3d` | `dev-k3d.sh` only | |
| `kind` | `e2e-*.sh` only | v0.31+ |
| `openssl`, `curl` | trust/API checks | |

**Engine support by cluster flavour**

| Engine (`engine.mode`) | Requires | Works on |
|------------------------|----------|----------|
| `webhook` (default) | any cluster with `admissionregistration.k8s.io/v1` | k3s/k3d, kind, managed |
| `map` | **Kubernetes ≥ 1.36** (MutatingAdmissionPolicy GA) | kind with `kindest/node:v1.36.x` only |

> **MAP mode cannot run on the k3d dev cluster.** k3s v1.31.5 does not serve the
> MutatingAdmissionPolicy API; the chart's capabilities guard renders no
> admission resources at all (pods admitted unmutated). `e2e-map.sh` is the
> only live MAP proof path.

---

## 1. Offline checks (no cluster)

```bash
# Chart lints and renders
helm lint chart -f tests/values-test.yaml
helm template kubetrust chart -f tests/values-test.yaml | head -40

# MAP render matrix: negative (no API) and positive (simulated 1.36)
helm template kubetrust chart -f tests/values-test.yaml --set engine.mode=map | grep -c MutatingAdmissionPolicy   # 0
helm template kubetrust chart -f tests/values-test.yaml --set engine.mode=map \
  --api-versions admissionregistration.k8s.io/v1/MutatingAdmissionPolicy | grep -c 'kind: MutatingAdmissionPolicy'   # 3

# CEL fidelity guard (after any CEL/template edit)
bash tests/map-fidelity.sh
```

---

## 2. Webhook mode live verification — k3d (`dev-k3d.sh`)

```bash
bash tests/dev-k3d.sh              # build, install, verify, port-forward; cluster stays up
bash tests/dev-k3d.sh --teardown   # same, then delete the cluster
```

The script builds `kubetrust/webhook:dev`, ensures the `kubetrust-dev` k3d
cluster, imports the image, installs the chart (webhook mode is the default),
labels `default`, deploys `sample-web`/`sample-api`, asserts the
`ca-certificates` volume landed, and port-forwards the dashboard.

**Dashboard:** <http://localhost:18080>

### Verify by hand

```bash
CTX=k3d-kubetrust-dev

# a) Injection: a fresh workload gets the bundle
kubectl --context $CTX create deployment verify2 --image=nginx -n default
kubectl --context $CTX get deploy verify2 -n default \
  -o jsonpath='{.spec.template.spec.volumes[*].name}'    # → ca-certificates

# b) Trust: the mkcert dev CA is inside the bundle
#    (grep the PEM body directly fails — PEM bodies are base64; decode instead)
kubectl --context $CTX get cm kubetrust-bundle -n default \
  -o jsonpath='{.data.ca-certificates\.crt}' > /tmp/bundle.pem
openssl crl2pkcs7 -nocrl -certfile /tmp/bundle.pem \
  | openssl pkcs7 -print_certs -noout | grep mkcert

# c) Trust works inside an injected pod
kubectl --context $CTX exec -n default deploy/sample-web -- \
  curl -sf -o /dev/null -w '%{http_code}\n' https://example.com    # → 200

# d) Exclusion: annotation keeps a workload out
kubectl --context $CTX annotate ns default \
  kubetrust.io/exclude-workloads=Deployment/verify2 --overwrite
kubectl --context $CTX delete deploy verify2 -n default
kubectl --context $CTX create deploy verify2 --image=nginx -n default
kubectl --context $CTX get deploy verify2 -n default \
  -o jsonpath='{.spec.template.spec.volumes[*].name}'    # → empty
curl -sf 'http://127.0.0.1:18080/api/workloads?status=Excluded'   # lists verify2
```

### Expected dashboard state

```bash
curl -sf http://127.0.0.1:18080/api/summary
# {"engine":"webhook", ... ,"version":"dev", ...}
```

---

## 3. Webhook + dashboard smoke on kind

```bash
bash tests/e2e-kind.sh              # injection + exclusion assertions
bash tests/e2e-dashboard.sh         # dashboard API + RBAC assertions
# add --teardown to either to delete the cluster afterwards
```

Both create their own kind cluster (`kubetrust-e2e`), build and load the image
locally (no registry push), and leave the cluster running unless
`--teardown` is passed.

> `e2e-dashboard.sh` and `e2e-map.sh` both port-forward on `:18080` by
> default. Run them one at a time, or set `PF_PORT=18081` for the second.

---

## 4. MAP mode live proof — kind + k8s 1.36 (`e2e-map.sh`)

```bash
bash tests/e2e-map.sh                       # full 6-assertion run, cluster stays up
bash tests/e2e-map.sh --teardown            # run, then delete the cluster
PF_PORT=18081 bash tests/e2e-map.sh         # when :18080 is busy
NODE_TAG=v1.99.0 bash tests/e2e-map.sh      # exercise the "image unavailable" skip path
```

The script gates on `kindest/node:v1.36.x` being pullable (probes newest-first
and prints `SKIPPED (k8s 1.36 node image unavailable)` otherwise), creates
`kubetrust-map36`, loads the image via in-node `ctr` (kind's loader can't parse
the v1.36.4 containerd config), installs with `engine.mode=map`, waits 40 s for
policy propagation, then asserts:

1. No MutatingWebhookConfiguration (chart's or cluster-wide); 3 MAP + 3 bindings exist
2. `/api/summary` reports `engine: "map"`
3. Deployment / Job / CronJob are injected **by the API server** (volume on the stored spec)
4. Exclusion annotation honored; dashboard lists it `Excluded`, never `Protected`
5. Overview page carries the MAP banner + `map` engine badge
6. 50-container deployment: CEL budget holds (or reports a documented FINDING)

Clean up the cluster later with:

```bash
kind delete cluster --name kubetrust-map36
```

---

## 5. Switching engines on an existing install

```bash
# webhook → map (requires k8s ≥ 1.36)
helm upgrade kubetrust chart -n kubetrust-system -f tests/values-test.yaml \
  --set engine.mode=map

# map → webhook
helm upgrade kubetrust chart -n kubetrust-system -f tests/values-test.yaml \
  --set engine.mode=webhook
```

Both engines share the same configuration model — the `kubetrust=enabled`
namespace label and the `kubetrust.io/exclude-workloads` annotation. See
[`docs/engine-modes.md`](../docs/engine-modes.md) for the decision guide.

---

## 6. Troubleshooting

| Symptom | Cause / fix |
|---------|-------------|
| Bundle ConfigMap never appears | The custom-CA source resolves in the trust namespace: install into `kubetrust-system` (or set `trust-manager.app.trust.namespace` to your release namespace). |
| `trust-manager-tls` upgrade error: "cannot be imported into the current release" | A Secret from an older release is left over. `kubectl delete secret trust-manager-tls -n kubetrust-system` and re-run. |
| MAP mode: pods admitted unmutated, no policies | Cluster is < 1.36, or policies haven't propagated yet (`~30 s`). Check `kubectl get mutatingadmissionpolicies`. |
| `grep mkcert` finds nothing in the bundle | Expected — PEM bodies are base64. Use the `openssl crl2pkcs7` pipeline in §2(b). |
| `e2e-map.sh` prints `SKIPPED` | No `kindest/node:v1.36.x` image is reachable. Pull one or set `NODE_TAG`. |
| Local port 18080 in use | `PF_PORT=18081 bash tests/e2e-map.sh`. |

---

## Current versions

| Artifact | Version |
|----------|---------|
| Current image | `karthickk/kubetrust:v2.0.0` |
| Chart `version` / `appVersion` | `2.0.0` / `2.0.0` |
| trust-manager subchart | `0.26.0` |
| Go / toolchain | `go 1.26` module, built with `golang:1.27-alpine` |
