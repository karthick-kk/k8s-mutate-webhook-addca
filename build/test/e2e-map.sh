#!/usr/bin/env bash
# Gated end-to-end for the kubetrust MAP admission engine (engine.mode=map) on
# a real k8s 1.36 kind cluster.
#
# In MAP mode admission is CEL evaluated in-process by the API server
# (MutatingAdmissionPolicy/Binding, GA at admissionregistration.k8s.io/v1 on
# 1.36) — nothing in the chart's admission path is a webhook, so this script
# is the LIVE proof that:
#   - the chart renders 3 MutatingAdmissionPolicies + 3 bindings and NO
#     MutatingWebhookConfiguration (helm talks to the 1.36 cluster, so the
#     capabilities guard takes the positive branch — no --api-versions),
#   - the API server itself injects the trust bundle into created workloads
#     (inventory sees the volumes and the dashboard reports them Protected),
#   - the exclusion annotation keeps MAP from injecting (workload stays
#     volume-less AND the dashboard lists it as Excluded),
#   - the dashboard reports engine "map" (/api/summary via ENGINE_MODE env)
#     and the overview page lights the MAP banner and badge.
#
# Gate (task contract): the whole run is skipped with
#   SKIPPED (k8s 1.36 node image unavailable)
# unless a pullable kindest/node:v1.36.x image exists (docker manifest
# inspect, newest-first probe). The spike
# (docs/superpowers/spikes/2026-11-15-map-cel-spike.md) pinned v1.36.4 — the
# v1.36.0 tag does not exist on Docker Hub. Set NODE_TAG=<tag> to probe a
# specific tag (an unavailable tag exercises the skip path).
#
# Spike gotchas honored:
#   G6  — policies/bindings propagate on a ~30s apiserver refresh cycle; the
#         script sleeps PROPAGATION_WAIT seconds (default 40) after the helm
#         install and recreates a workload (fresh admission = fresh policy
#         evaluation) before declaring a Protected miss a failure.
#   G11 — CEL cost budget vs huge pods: a 50-container deployment is created
#         at the end. If the budget is exceeded the policy is skipped for that
#         request (failurePolicy=Ignore → fail-open, workload admitted
#         unmodified) — that is REPORTED as a FINDING, not failed: it is the
#         pinned fail-open direction, and pinning the actual headroom is the
#         point of the check.
#   LOAD — `kind load docker-image` (the proven phase-1 pattern) REFUSES the
#         v1.36.4 node image: its containerd v2.3.4 `config dump` emits config
#         version 4 and kind v0.31.0 only understands 2 and 3
#         ("ERROR: unknown containerd config version: 4 (supported versions:
#         2 and 3)"; kind main already says "2, 3 and 4"). The script
#         therefore streams the image into the node's k8s.io containerd
#         namespace itself — the exact command kind's loader runs after its
#         (broken) snapshotter detection, with the node's dumped snapshotter
#         (overlayfs). Still docker build → in-node import: no registry push.
#
# Prerequisites: docker, kind, helm, kubectl (via `arkade get kubectl` lands
# in ~/.arkade/bin, added to PATH if absent), curl, python3 (JSON assertions,
# same precedent as build/test/dev-k3d.sh).
#
# Usage:
#   bash build/test/e2e-map.sh              # full run, cluster left running
#   bash build/test/e2e-map.sh --teardown   # full run, cluster deleted after
#   NODE_TAG=v1.99.0 bash build/test/e2e-map.sh   # force the skip path
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CLUSTER_NAME="kubetrust-map36"
NODE_IMAGE_BASE="kindest/node"
IMAGE="kubetrust/webhook:e2e-map"
RELEASE="kubetrust"
NS="kubetrust-system"
KCTX="kind-$CLUSTER_NAME"
PF_PORT="${PF_PORT:-18080}"
BASE="http://127.0.0.1:$PF_PORT"
PROPAGATION_WAIT="${PROPAGATION_WAIT:-40}"

if ! command -v kubectl >/dev/null 2>&1 && [ -x "$HOME/.arkade/bin/kubectl" ]; then
  export PATH="$HOME/.arkade/bin:$PATH"
fi
for tool in docker kind helm kubectl curl python3; do
  command -v "$tool" >/dev/null 2>&1 || { echo "missing tool: $tool" >&2; exit 1; }
done

TEARDOWN=false
if [ "${1:-}" = "--teardown" ]; then
  TEARDOWN=true
fi

fail() { echo "FAIL: $1" >&2; exit 1; }

# ---------------------------------------------------------------------------
# Gate: only run on a cluster whose node image actually exists. This MUST run
# before the context pin/restore trap is installed — the skip path exits
# without touching anything, so there is nothing to restore.
# ---------------------------------------------------------------------------
echo "==> Gating on k8s 1.36 node image availability (docker manifest inspect)"
if [ -n "${NODE_TAG:-}" ]; then
  CANDIDATES=("$NODE_TAG")
else
  # Newest-first probe (v1.36.0 does not exist on Docker Hub — spike, Cluster).
  CANDIDATES=(v1.36.4 v1.36.3 v1.36.2 v1.36.1)
fi
NODE_TAG_RESOLVED=""
for tag in "${CANDIDATES[@]}"; do
  if docker manifest inspect "$NODE_IMAGE_BASE:$tag" >/dev/null 2>&1; then
    NODE_TAG_RESOLVED="$tag"
    break
  fi
  echo "    $NODE_IMAGE_BASE:$tag not pullable"
done
if [ -z "$NODE_TAG_RESOLVED" ]; then
  echo "SKIPPED (k8s 1.36 node image unavailable)"
  exit 0
fi
echo "    node image: $NODE_IMAGE_BASE:$NODE_TAG_RESOLVED"

# ---------------------------------------------------------------------------
# The context pin below (and `kind create cluster` itself) repoints the user's
# global kubeconfig, so capture the prior context before touching the cluster
# and restore it when the script exits — normally or on INT/TERM. (Mandatory:
# phase-1 final review flagged this; do not regress.)
# ---------------------------------------------------------------------------
PRIOR_CONTEXT="$(kubectl config current-context 2>/dev/null || true)"
PF_PID=""
PF_LOG="$(mktemp)"
BIG50_YAML="$(mktemp)"
restore_context() {
  if [ -n "${PF_PID:-}" ]; then
    kill "$PF_PID" >/dev/null 2>&1 || true
  fi
  # rm -f is a no-op on missing files (no [ -f ] && guard — a false test
  # status must not leak into the trap's exit status)
  rm -f "$PF_LOG" "$BIG50_YAML" 2>/dev/null || true
  if [ -n "$PRIOR_CONTEXT" ]; then
    echo "==> Restoring kubectl context to $PRIOR_CONTEXT"
    kubectl config use-context "$PRIOR_CONTEXT" >/dev/null
    echo "    context now: $(kubectl config current-context)"
  else
    echo "==> No prior kubectl context; clearing current-context"
    kubectl config unset current-context >/dev/null
  fi
}
trap restore_context EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

# workload_has <status|-> <name>: query /api/workloads (optionally filtered by
# ?status=) and exit 0 when <name> is listed. The dashboard serves an informer
# snapshot, so a just-created workload needs a watch round-trip to appear —
# callers poll this. Empty/invalid responses are a miss (curl -f exits 22).
workload_has() {
  local status_q="$1" name="$2" url="$BASE/api/workloads"
  # if (not `&&`) so a dash query short-circuit can't trip set -e
  if [ "$status_q" != "-" ]; then
    url="$url?status=$status_q"
  fi
  curl -fsS --max-time 5 "$url" 2>/dev/null | python3 -c '
import json, sys
try:
    data = json.load(sys.stdin)
except Exception:
    sys.exit(1)
sys.exit(0 if any(w.get("name") == sys.argv[1] for w in data.get("workloads", [])) else 1)
' "$name"
}

# poll <tries> <interval> <cmd...>: run cmd until it succeeds (its output is
# discarded; use the functions above directly for readable one-shots).
poll() {
  local tries="$1" interval="$2" i
  shift 2
  for i in $(seq 1 "$tries"); do
    if "$@" >/dev/null 2>&1; then
      return 0
    fi
    sleep "$interval"
  done
  return 1
}

# create_map_smoke / create_map_job / create_map_cron: the sample workload
# creators, one function each so ensure_protected can recreate them (a fresh
# create is a fresh admission request = fresh policy evaluation after a G6
# propagation race).
create_map_smoke() {
  kubectl create deployment map-smoke --image=nginx -n default
}
create_map_job() {
  kubectl create job map-job --image=busybox:1.36 -n default -- echo hi
}
create_map_cron() {
  kubectl create cronjob map-cron --image=busybox:1.36 --schedule='*/10 * * * *' -n default -- sleep 5
  # Keep the schedule from spawning throwaway pods mid-run.
  kubectl patch cronjob map-cron -n default -p '{"spec":{"suspend":true}}' >/dev/null
}

# ensure_protected <kind> <name> <create-fn>: create the workload and poll the
# dashboard inventory until it is listed Protected (i.e. the object on cluster
# carries the MAP-injected ca-certificates volume). Up to 3 attempts with a
# delete+recreate between them — the only expected miss is the G6 propagation
# race right after the policies are applied.
ensure_protected() {
  local kind="$1" name="$2" create_fn="$3" attempt
  for attempt in 1 2 3; do
    "$create_fn" >/dev/null
    if poll 30 4 workload_has Protected "$name"; then
      echo "    $kind/$name is Protected (inventory sees the MAP-injected volume)"
      return 0
    fi
    echo "    $kind/$name not Protected yet (attempt $attempt/3) — recreating (G6 propagation race)"
    kubectl delete "$kind" "$name" -n default --ignore-not-found --wait=true >/dev/null 2>&1 || true
  done
  return 1
}

# assert_injected_onspec <kind> <name>: kubectl-side proof that MAP did the
# injecting — the STORED object carries the ca-certificates volume. (The
# dashboard could not have invented it and no webhook runs in this mode.)
assert_injected_onspec() {
  local kind="$1" name="$2" path vols
  case "$kind" in
    CronJob) path='{.spec.jobTemplate.spec.template.spec.volumes[*].name}' ;;
    *)       path='{.spec.template.spec.volumes[*].name}' ;;
  esac
  vols="$(kubectl get "$kind" "$name" -n default -o jsonpath="$path")"
  case ",$vols," in
    *ca-certificates*) echo "    $kind/$name on-cluster volume: $vols" ;;
    *) fail "$kind/$name pod spec has no ca-certificates volume (got: '$vols') — MAP did not inject" ;;
  esac
}

# ---------------------------------------------------------------------------
# Cluster + release
# ---------------------------------------------------------------------------

echo "==> Building webhook image $IMAGE"
docker build -t "$IMAGE" "$REPO_ROOT/build"

echo "==> Ensuring kind cluster $CLUSTER_NAME ($NODE_IMAGE_BASE:$NODE_TAG_RESOLVED)"
if ! kind get clusters | grep -qx "$CLUSTER_NAME"; then
  kind create cluster --name "$CLUSTER_NAME" --image "$NODE_IMAGE_BASE:$NODE_TAG_RESOLVED"
fi
echo "==> Pinning kubectl/helm context to $CLUSTER_NAME"
# The exists-guard above skips creation on re-runs, and only `kind create
# cluster` switches the kubeconfig context — without an explicit pin every
# kubectl/helm call would run against whatever context the kubeconfig
# currently points at, possibly a foreign cluster. Export refreshes the
# context entry; use-context pins it.
kind export kubeconfig --name "$CLUSTER_NAME"
kubectl config use-context "$KCTX" >/dev/null

echo "==> Loading image into cluster"
# kind v0.31.0's `kind load docker-image` cannot parse the v1.36.4 node's
# containerd config (version 4 vs supported 2 and 3 — see header LOAD note),
# so stream the docker image into the control-plane node's k8s.io containerd
# namespace directly: the same `ctr images import` kind's loader runs, with
# the snapshotter read from the node's own config dump.
NODE_CONTAINER="kubetrust-map36-control-plane"
if ! docker save "$IMAGE" | docker exec -i "$NODE_CONTAINER" \
    ctr --namespace=k8s.io images import --all-platforms --digests --snapshotter=overlayfs - >/dev/null 2>&1; then
  fail "in-node ctr images import failed (node container: $NODE_CONTAINER)"
fi
if ! docker exec "$NODE_CONTAINER" ctr --namespace=k8s.io images ls -q | grep -qx "docker.io/${IMAGE}"; then
  fail "image $IMAGE not present in node containerd after import"
fi
echo "    image imported into node containerd: $IMAGE"

echo "==> Deploying chart with engine.mode=map (single install)"
# values-test.yaml supplies customCA.pem, which the Bundle's conditional
# configMap source includes (otherwise trust-manager keeps the bundle
# unsynced). In map mode the chart renders MutatingAdmissionPolicies (the
# capabilities guard reads the LIVE cluster's API versions — this is the
# positive render proof) and NO MutatingWebhookConfiguration; the MWC-patch
# certgen hook is webhook-mode-only, the TLS-cert CREATE hook still runs so
# the webhook/dashboard pod can start.
helm upgrade --install "$RELEASE" "$REPO_ROOT/chart" -n "$NS" --create-namespace \
    -f "$REPO_ROOT/build/test/values-test.yaml" \
    --set engine.mode=map \
    --set webhook.image.repository="${IMAGE%%:*}" \
    --set webhook.image.tag="${IMAGE##*:}" \
    --set webhook.image.pullPolicy=IfNotPresent \
    --set trust-manager.crds.enabled=false \
    --set namespace.skipCreation=true \
    --set dashboard.enabled=true

echo "==> Waiting for webhook (dashboard pod) and trust-manager"
kubectl wait --for=condition=available deployment/kubetrust -n "$NS" --timeout=180s
kubectl wait --for=condition=available deployment/trust-manager -n "$NS" --timeout=180s

echo "==> Labeling default namespace (kubetrust=enabled)"
kubectl label namespace default kubetrust=enabled --overwrite

echo "==> Waiting for trust bundle configmap in default namespace"
BUNDLE_READY=false
for _ in $(seq 1 30); do
  if kubectl get configmap kubetrust-bundle -n default >/dev/null 2>&1; then
    BUNDLE_READY=true
    break
  fi
  sleep 2
done
if [ "$BUNDLE_READY" != true ]; then
  fail "configmap kubetrust-bundle never appeared in default namespace"
fi

# ---------------------------------------------------------------------------
# Assertions
# ---------------------------------------------------------------------------

echo "==> [1/6] No MutatingWebhookConfiguration from the chart; MAP policies exist"
if kubectl get mutatingwebhookconfiguration kubetrust >/dev/null 2>&1; then
  fail "MutatingWebhookConfiguration 'kubetrust' exists — engine.mode=map must not create one"
fi
echo "    kubectl get mwc kubetrust -> NotFound OK"
MWC_ALL="$(kubectl get mutatingwebhookconfigurations --no-headers 2>/dev/null | wc -l | tr -d ' ')"
if [ "$MWC_ALL" = "0" ]; then
  echo "    cluster-wide MWC count = 0 OK"
else
  fail "expected 0 MutatingWebhookConfigurations cluster-wide, got $MWC_ALL: $(kubectl get mutatingwebhookconfigurations -o name)"
fi
for res in policy:kubetrust-inject-pod policy:kubetrust-inject-workload policy:kubetrust-inject-cronjob \
           binding:kubetrust-inject-pod binding:kubetrust-inject-workload binding:kubetrust-inject-cronjob; do
  kind_="${res%%:*}"; name_="${res#*:}"
  case "$kind_" in
    policy)  plural="mutatingadmissionpolicies" ;;
    binding) plural="mutatingadmissionpolicybindings" ;;
  esac
  kubectl get "$plural" "$name_" >/dev/null 2>&1 || fail "$kind_ $name_ missing on cluster"
done
MAP_POLICIES="$(kubectl get mutatingadmissionpolicies --no-headers 2>/dev/null | wc -l | tr -d ' ')"
MAP_BINDINGS="$(kubectl get mutatingadmissionpolicybindings --no-headers 2>/dev/null | wc -l | tr -d ' ')"
if [ "$MAP_POLICIES" = "3" ] && [ "$MAP_BINDINGS" = "3" ]; then
  echo "    MAP POLICIES OK (3 policies + 3 bindings, names verified)"
else
  fail "expected 3 MutatingAdmissionPolicies + 3 bindings, got $MAP_POLICIES + $MAP_BINDINGS"
fi

echo "==> G6: waiting ${PROPAGATION_WAIT}s for policy/binding propagation"
# The apiserver picks policies up on a refresh cycle (~30s observed in the
# spike; sub-second apply→create sequences race the sync and the policy
# silently doesn't fire). Sleep AFTER the resources exist, BEFORE any workload
# is created.
sleep "$PROPAGATION_WAIT"

echo "==> Clearing leftovers from any earlier run"
kubectl delete deployment map-smoke excluded-test map-big50 -n default --ignore-not-found --wait=true >/dev/null 2>&1 || true
kubectl delete job map-job -n default --ignore-not-found --wait=true >/dev/null 2>&1 || true
kubectl delete cronjob map-cron -n default --ignore-not-found --wait=true >/dev/null 2>&1 || true
kubectl annotate namespace default kubetrust.io/exclude-workloads- >/dev/null 2>&1 || true

echo "==> Port-forwarding svc/kubetrust dashboard port (80 -> local $PF_PORT)"
if (exec 3<>"/dev/tcp/127.0.0.1/$PF_PORT") 2>/dev/null; then
  fail "local port $PF_PORT already in use (set PF_PORT=<other> and re-run)"
fi
kubectl port-forward --context "$KCTX" -n "$NS" svc/kubetrust "$PF_PORT:80" >"$PF_LOG" 2>&1 &
PF_PID=$!
PF_UP=false
for _ in $(seq 1 60); do
  if curl -fsS --max-time 3 "$BASE/healthz" >/dev/null 2>&1; then
    PF_UP=true
    break
  fi
  sleep 1
done
if [ "$PF_UP" != true ]; then
  echo "FAIL: dashboard never answered /healthz through port-forward" >&2
  cat "$PF_LOG" >&2
  exit 1
fi
echo "    PORT-FORWARD OK"

echo "==> [2/6] GET /api/summary — engine must be 'map'"
SUMMARY="$(curl -fsS --max-time 5 "$BASE/api/summary")"
ENGINE="$(python3 -c 'import json,sys; print(json.load(sys.stdin)["engine"])' <<<"$SUMMARY")"
if [ "$ENGINE" = "map" ]; then
  echo "    ENGINE OK (engine: $ENGINE)"
  echo "    summary: $SUMMARY"
else
  fail "/api/summary engine='$ENGINE', want 'map' (summary: $SUMMARY)"
fi

echo "==> [3/6] Sample workloads -> Protected (injected BY MAP)"
if ensure_protected Deployment map-smoke create_map_smoke; then
  assert_injected_onspec Deployment map-smoke
else
  fail "map-smoke never showed Protected in /api/workloads"
fi
if ensure_protected Job map-job create_map_job; then
  assert_injected_onspec Job map-job
else
  fail "map-job never showed Protected in /api/workloads"
fi
if ensure_protected CronJob map-cron create_map_cron; then
  assert_injected_onspec CronJob map-cron
else
  fail "map-cron never showed Protected in /api/workloads"
fi
echo "    waiting for map-smoke rollout (proof the injected pod actually runs)"
kubectl wait --for=condition=available deployment/map-smoke -n default --timeout=120s >/dev/null

echo "==> [4/6] Exclusion flow: annotate Deployment/excluded-test -> stays out"
kubectl annotate namespace default kubetrust.io/exclude-workloads=Deployment/excluded-test --overwrite >/dev/null
kubectl create deployment excluded-test --image=nginx -n default >/dev/null
kubectl wait --for=condition=available deployment/excluded-test -n default --timeout=120s >/dev/null
EXCL_VOLS="$(kubectl get deployment excluded-test -n default -o jsonpath='{.spec.template.spec.volumes[*].name}')"
if [ -z "$EXCL_VOLS" ]; then
  echo "    MAP HONORED EXCLUSION OK (excluded-test pod spec carries no volumes)"
else
  fail "excluded-test was injected despite the exclusion annotation (volumes: '$EXCL_VOLS')"
fi
if poll 30 4 workload_has Excluded excluded-test; then
  echo "    /api/workloads?status=Excluded lists excluded-test OK"
else
  fail "excluded-test never showed under /api/workloads?status=Excluded"
fi
if workload_has Protected excluded-test; then
  fail "excluded-test must not be listed Protected"
fi
echo "    /api/workloads?status=Protected does not list excluded-test OK"

echo "==> [5/6] Overview page HTML carries the MAP banner + badge"
OVERVIEW="$(curl -fsS --max-time 5 "$BASE/")"
if grep -q "map engine — admission stats unavailable" <<<"$OVERVIEW"; then
  echo "    OVERVIEW BANNER OK ('map engine — admission stats unavailable')"
else
  fail "overview page HTML missing the MAP banner"
fi
if grep -q 'class="engine-badge">map</span>' <<<"$OVERVIEW"; then
  echo "    ENGINE BADGE OK (shell header badge = map)"
else
  fail "overview page shell header badge does not read 'map'"
fi

echo "==> [6/6] G11 stretch: 50-container deployment (CEL cost budget headroom)"
# 50 single-binary containers exercise both per-container map() comprehensions
# (containers + initContainers is absent here) plus the exclusion logic, in
# one admission request. failurePolicy=Ignore means a budget overrun fails
# OPEN: the policy is skipped and the workload is admitted unmodified — that
# outcome is a documented FINDING, not a script failure.
python3 - "$BIG50_YAML" <<'PY'
import json, sys
doc = {
    "apiVersion": "apps/v1",
    "kind": "Deployment",
    "metadata": {"name": "map-big50", "namespace": "default"},
    "spec": {
        "replicas": 1,
        "selector": {"matchLabels": {"app": "map-big50"}},
        "template": {
            "metadata": {"labels": {"app": "map-big50"}},
            "spec": {
                "containers": [
                    {"name": f"c{i:02d}", "image": "busybox:1.36", "command": ["sh", "-c", "sleep 3600"]}
                    for i in range(50)
                ]
            },
        },
    },
}
with open(sys.argv[1], "w") as f:
    json.dump(doc, f)
PY
kubectl apply -f "$BIG50_YAML" >/dev/null
echo "    waiting for the 50-container pod (image pull + 50 containers)"
if kubectl wait --for=condition=available deployment/map-big50 -n default --timeout=420s >/dev/null 2>&1; then
  echo "    50-container pod is running"
else
  echo "    FINDING (G11): 50-container deployment never became available — workload scale problem, budget check inconclusive"
fi
BIG_VOLS="$(kubectl get deployment map-big50 -n default -o jsonpath='{.spec.template.spec.volumes[*].name}')"
if [ -n "$BIG50_YAML" ]; then rm -f "$BIG50_YAML"; fi
case ",$BIG_VOLS," in
  *ca-certificates*)
    echo "    G11 OK: 50-container deployment INJECTED (CEL budget holds at 50 containers)"
    ;;
  *)
    echo "    FINDING (G11): 50-container deployment admitted UNMODIFIED (no ca-certificates volume)"
    echo "      → CEL cost budget exceeded and failurePolicy=Ignore skipped the policy (fail-open, spike §6.3)."
    echo "      → This is the pinned failure direction: no admission denial, injection missing for huge workloads."
    ;;
esac

echo "==> Cleanup (cluster + release stay up)"
kubectl delete deployment map-smoke excluded-test map-big50 -n default --ignore-not-found --wait=true >/dev/null 2>&1 || true
kubectl delete job map-job -n default --ignore-not-found --wait=true >/dev/null 2>&1 || true
kubectl delete cronjob map-cron -n default --ignore-not-found --wait=true >/dev/null 2>&1 || true
kubectl annotate namespace default kubetrust.io/exclude-workloads- >/dev/null 2>&1 || true

if $TEARDOWN; then
  echo "==> Deleting kind cluster"
  kind delete cluster --name "$CLUSTER_NAME"
else
  echo "==> Done. Cluster $CLUSTER_NAME left running (delete with: kind delete cluster --name $CLUSTER_NAME)"
fi
