#!/usr/bin/env bash
# End-to-end smoke for the kubetrust webhook on a local kind cluster.
#
# Replaces the ttl.sh push flow in build/test/k3ddeploy.sh with a fully local
# run: builds the webhook image, creates a kind cluster, loads the image,
# deploys the chart via helm, then asserts CA-bundle injection on workloads
# and exclusion via the kubetrust.io/exclude-workloads namespace annotation.
#
# Prerequisites: docker, kind, helm, kubectl (kubectl via `arkade get kubectl`
# lands in ~/.arkade/bin, which this script adds to PATH if kubectl is absent).
#
# Usage:
#   bash build/test/e2e-kind.sh              # full run, cluster left running
#   bash build/test/e2e-kind.sh --teardown   # full run, cluster deleted after
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CLUSTER_NAME="kubetrust-e2e"
IMAGE="kubetrust/webhook:e2e"
RELEASE="kubetrust"
NS="kubetrust-system"

if ! command -v kubectl >/dev/null 2>&1 && [ -x "$HOME/.arkade/bin/kubectl" ]; then
  export PATH="$HOME/.arkade/bin:$PATH"
fi
for tool in docker kind helm kubectl; do
  command -v "$tool" >/dev/null 2>&1 || { echo "missing tool: $tool" >&2; exit 1; }
done

TEARDOWN=false
if [ "${1:-}" = "--teardown" ]; then
  TEARDOWN=true
fi

# create_and_wait_injected <name>: create a deployment and verify the webhook
# injected the ca-certificates volume. Right after a webhook pod replacement
# the API server can briefly fail to reach the new pod (failurePolicy=Ignore
# makes that silent), so a miss is retried with a fresh deployment before the
# check is allowed to fail.
create_and_wait_injected() {
  local dep="$1" attempt
  kubectl create deployment "$dep" --image=nginx -n default
  kubectl wait --for=condition=available "deployment/$dep" -n default --timeout=120s
  for attempt in 1 2 3 4 5; do
    if kubectl get deployment "$dep" -n default -o jsonpath='{.spec.template.spec.volumes[*].name}' | grep -q ca-certificates; then
      return 0
    fi
    echo "    no injection yet (attempt $attempt/5) — recreating $dep"
    kubectl delete deployment "$dep" -n default --wait=true
    kubectl create deployment "$dep" --image=nginx -n default
    kubectl wait --for=condition=available "deployment/$dep" -n default --timeout=120s
    sleep 2
  done
  return 1
}

echo "==> Building webhook image $IMAGE"
docker build -t "$IMAGE" "$REPO_ROOT/build"

# The context pin below (and `kind create cluster` itself) repoints the
# user's global kubeconfig, so capture the prior context before touching the
# cluster and restore it when the script exits — normally or on INT/TERM.
PRIOR_CONTEXT="$(kubectl config current-context 2>/dev/null || true)"
restore_context() {
  if [ -n "$PRIOR_CONTEXT" ]; then
    echo "==> Restoring kubectl context to $PRIOR_CONTEXT"
    kubectl config use-context "$PRIOR_CONTEXT" >/dev/null
  else
    echo "==> No prior kubectl context; clearing current-context"
    kubectl config unset current-context >/dev/null
  fi
}
trap restore_context EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

echo "==> Ensuring kind cluster $CLUSTER_NAME"
if ! kind get clusters | grep -qx "$CLUSTER_NAME"; then
  kind create cluster --name "$CLUSTER_NAME"
fi
echo "==> Pinning kubectl/helm context to $CLUSTER_NAME"
# The exists-guard above skips creation on re-runs, and only `kind create
# cluster` switches the kubeconfig context — without an explicit pin every
# kubectl/helm call would run against whatever context the kubeconfig
# currently points at, possibly a foreign cluster. Export refreshes the
# context entry; use-context pins it.
kind export kubeconfig --name "$CLUSTER_NAME"
kubectl config use-context "kind-$CLUSTER_NAME" >/dev/null

echo "==> Loading image into cluster"
kind load docker-image "$IMAGE" --name "$CLUSTER_NAME"

echo "==> Installing trust-manager Bundle CRD"
# The vendored trust-manager chart renders its CRD under templates/ (not crds/),
# so on a clean cluster helm's client-side validation of the parent chart's own
# Bundle resource fails before anything is applied. Pre-creating the CRD (and
# disabling the subchart's copy below with trust-manager.crds.enabled=false)
# makes a fresh install work without patching chart files.
helm template "$RELEASE" "$REPO_ROOT/chart" \
  --show-only charts/trust-manager/templates/crd-trust.cert-manager.io_bundles.yaml \
  | kubectl apply -f -

echo "==> Deploying chart (install may race trust-manager's webhook; converged below)"
# values-test.yaml supplies customCA.pem, which the Bundle needs as a source
# (otherwise trust-manager keeps the bundle unsynced: SYNCED False/SourceNotFound).
# namespace.skipCreation=true avoids clashing with --create-namespace.
if ! helm upgrade --install "$RELEASE" "$REPO_ROOT/chart" -n "$NS" --create-namespace \
    -f "$REPO_ROOT/build/test/values-test.yaml" \
    --set webhook.image.repository="${IMAGE%%:*}" \
    --set webhook.image.tag="${IMAGE##*:}" \
    --set webhook.image.pullPolicy=IfNotPresent \
    --set trust-manager.crds.enabled=false \
    --set namespace.skipCreation=true; then
  echo "    first install failed (known fresh-cluster race, see below); converging"
fi
# Fresh-cluster race: the chart's Bundle CR is applied before trust-manager is
# reachable, and trust-manager's validating webhook is fail-closed with an
# empty caBundle until its post-install patch hook runs. Mirror what that hook
# does (caBundle from the generated secret + failurePolicy=Ignore), then
# converge the release with a second upgrade.
kubectl wait --for=condition=available deployment/trust-manager -n "$NS" --timeout=180s
CA_BUNDLE="$(kubectl get secret trust-manager-tls -n "$NS" -o jsonpath='{.data.ca}')"
kubectl patch validatingwebhookconfiguration trust-manager --type=json \
  -p "[{\"op\":\"replace\",\"path\":\"/webhooks/0/caBundle\",\"value\":\"$CA_BUNDLE\"},{\"op\":\"replace\",\"path\":\"/webhooks/0/failurePolicy\",\"value\":\"Ignore\"}]" \
  >/dev/null
helm upgrade --install "$RELEASE" "$REPO_ROOT/chart" -n "$NS" --create-namespace \
  -f "$REPO_ROOT/build/test/values-test.yaml" \
  --set webhook.image.repository="${IMAGE%%:*}" \
  --set webhook.image.tag="${IMAGE##*:}" \
  --set webhook.image.pullPolicy=IfNotPresent \
  --set trust-manager.crds.enabled=false \
  --set namespace.skipCreation=true

echo "==> Waiting for webhook and trust-manager"
kubectl wait --for=condition=available deployment/kubetrust -n "$NS" --timeout=180s
kubectl wait --for=condition=available deployment/trust-manager -n "$NS" --timeout=180s

echo "==> Labeling default namespace"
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
  echo "FAIL: configmap kubetrust-bundle never appeared in default namespace" >&2
  exit 1
fi

echo "==> Clearing leftovers from any earlier run"
kubectl delete deployment smoke smoke2 excluded-app -n default --ignore-not-found --wait=true
kubectl annotate namespace default kubetrust.io/exclude-workloads- >/dev/null 2>&1 || true

echo "==> Injection: create smoke deployment"
if create_and_wait_injected smoke; then
  echo "VOLUME OK"
else
  echo "FAIL: ca-certificates volume not injected" >&2
  exit 1
fi
if kubectl get deployment smoke -n default -o jsonpath='{.spec.template.spec.containers[0].volumeMounts[*].name}' | grep -q ca-certificates; then
  echo "MOUNT OK"
else
  echo "FAIL: ca-certificates volumeMount not injected" >&2
  exit 1
fi

echo "==> Exclusion: annotate, restart webhook (30s settings cache), verify"
kubectl annotate namespace default kubetrust.io/exclude-workloads="Deployment/excluded-app" --overwrite
# nsconfig.ClientResolver caches namespace settings for 30s, so a just-applied
# annotation is invisible until the TTL lapses. Restarting the webhook pod
# flushes the cache without waiting for it.
kubectl rollout restart deployment/kubetrust -n "$NS"
kubectl rollout status deployment/kubetrust -n "$NS" --timeout=180s
# Control workload proves the webhook is up and injecting. Without it a down
# webhook (failurePolicy=Ignore) would let the exclusion check pass vacuously.
if create_and_wait_injected smoke2; then
  echo "CONTROL INJECTION OK"
else
  echo "FAIL: control workload not injected — webhook not serving" >&2
  exit 1
fi
kubectl create deployment excluded-app --image=nginx -n default
sleep 5
if kubectl get deployment excluded-app -n default -o jsonpath='{.spec.template.spec.volumes[*].name}' | grep -q ca-certificates; then
  echo "FAIL: excluded-app got ca-certificates volume" >&2
  exit 1
else
  echo "EXCLUSION OK"
fi

echo "==> Cleanup"
kubectl annotate namespace default kubetrust.io/exclude-workloads- >/dev/null 2>&1 || true
kubectl delete deployment smoke smoke2 excluded-app -n default --wait=true

if $TEARDOWN; then
  echo "==> Deleting kind cluster"
  kind delete cluster --name "$CLUSTER_NAME"
else
  echo "==> Done. Cluster $CLUSTER_NAME left running (delete with: kind delete cluster --name $CLUSTER_NAME)"
fi
