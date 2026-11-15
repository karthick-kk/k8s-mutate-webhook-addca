#!/bin/bash
# Live dev validation on k3d: fresh cluster, chart deploy (with the proven
# fresh-cluster workarounds from e2e-dashboard.sh), sample service, and a
# port-forward for browser access at http://localhost:18080
#
# Usage: bash dev-k3d.sh [--teardown]
set -euo pipefail

CLUSTER_NAME="kubetrust-dev"
KCTX="k3d-${CLUSTER_NAME}"
NS="kubetrust-system"
RELEASE="kubetrust"
IMAGE="kubetrust/webhook:dev"
REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
export PATH="$HOME/.arkade/bin:$PATH"

PRIOR_CONTEXT="$(kubectl config current-context 2>/dev/null || true)"
restore_context() {
  if [ -n "${PF_PID:-}" ]; then kill "$PF_PID" 2>/dev/null || true; fi
  if [ -n "$PRIOR_CONTEXT" ]; then
    kubectl config use-context "$PRIOR_CONTEXT" >/dev/null 2>&1 || true
  else
    kubectl config unset current-context >/dev/null 2>&1 || true
  fi
  echo "==> kubectl context restored (${PRIOR_CONTEXT:-none})"
}
trap restore_context EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

echo "==> Building webhook image $IMAGE"
docker build -t "$IMAGE" "$REPO_ROOT/build" >/dev/null

echo "==> Ensuring k3d cluster $CLUSTER_NAME"
if ! k3d cluster list -o json 2>/dev/null | python3 -c "import json,sys; sys.exit(0 if any(c['name']=='$CLUSTER_NAME' for c in json.load(sys.stdin)) else 1)"; then
  k3d cluster create "$CLUSTER_NAME" --wait
fi
# k3d names contexts k3d-<cluster>; pin explicitly (see e2e-dashboard.sh note)
kubectl config use-context "$KCTX" >/dev/null

echo "==> Importing image into cluster"
k3d image import "$IMAGE" -c "$CLUSTER_NAME"

echo "==> Installing trust-manager Bundle CRD (vendored under templates/, see e2e-dashboard.sh)"
helm template "$RELEASE" "$REPO_ROOT/chart" \
  --show-only charts/trust-manager/templates/crd-trust.cert-manager.io_bundles.yaml \
  | kubectl apply -f -

echo "==> Deploying chart (first install may race trust-manager's webhook; converged below)"
helm upgrade --install "$RELEASE" "$REPO_ROOT/chart" -n "$NS" --create-namespace \
  -f "$REPO_ROOT/build/test/values-test.yaml" \
  --set webhook.image.repository="${IMAGE%%:*}" \
  --set webhook.image.tag="${IMAGE##*:}" \
  --set webhook.image.pullPolicy=IfNotPresent \
  --set trust-manager.crds.enabled=false \
  --set namespace.skipCreation=true \
  --set dashboard.enabled=true \
  --set targetNamespaces[0]=default || echo "    first install failed (fresh-cluster race); converging"

# Fresh-cluster race, two shapes:
#   (a) helm partially applies (namespace + trust-manager land; Bundle rejected
#       by the fail-closed webhook) — trust-manager exists, wait passes;
#   (b) helm fails client-side before applying anything (CRD not yet in
#       discovery on a slow fresh API server) — nothing exists until the CRD
#       registers and the install is retried.
kubectl wait --for=condition=Established crd/bundles.trust.cert-manager.io --timeout=120s
if ! kubectl get deployment trust-manager -n "$NS" >/dev/null 2>&1; then
  echo "    retrying install (CRD now established)"
  helm upgrade --install "$RELEASE" "$REPO_ROOT/chart" -n "$NS" --create-namespace \
    -f "$REPO_ROOT/build/test/values-test.yaml" \
    --set webhook.image.repository="${IMAGE%%:*}" \
    --set webhook.image.tag="${IMAGE##*:}" \
    --set webhook.image.pullPolicy=IfNotPresent \
    --set trust-manager.crds.enabled=false \
    --set namespace.skipCreation=true \
    --set dashboard.enabled=true \
    --set targetNamespaces[0]=default
fi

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
  --set namespace.skipCreation=true \
  --set dashboard.enabled=true \
  --set targetNamespaces[0]=default

echo "==> Waiting for webhook and trust-manager"
kubectl wait --for=condition=available deployment/kubetrust -n "$NS" --timeout=180s
kubectl wait --for=condition=available deployment/trust-manager -n "$NS" --timeout=180s

echo "==> Ensuring default namespace is enabled for injection"
kubectl label namespace default kubetrust=enabled trust=enabled --overwrite

echo "==> Waiting for the trust bundle to sync into default"
for i in $(seq 1 60); do
  if kubectl get cm kubetrust-bundle -n default >/dev/null 2>&1; then
    echo "    bundle synced into default"
    break
  fi
  sleep 2
  [ "$i" = 60 ] && { echo "FAIL: bundle never synced"; exit 1; }
done

echo "==> Deploying sample service"
kubectl create deployment sample-web --image=nginx -n default >/dev/null 2>&1 || true
kubectl create deployment sample-api --image=nginx -n default >/dev/null 2>&1 || true
kubectl create job sample-job --image=busybox -n default -- echo hi >/dev/null 2>&1 || true
kubectl wait --for=condition=available deployment/sample-web -n default --timeout=120s
kubectl wait --for=condition=available deployment/sample-api -n default --timeout=120s

echo "==> Verifying injection on the sample deployment"
for i in $(seq 1 15); do
  if kubectl get deployment sample-web -n default -o jsonpath='{.spec.template.spec.volumes[*].name}' | grep -q ca-certificates; then
    echo "INJECTION OK"
    break
  fi
  sleep 2
  [ "$i" = 15 ] && { echo "FAIL: injection never landed"; exit 1; }
done

echo "==> Port-forwarding dashboard at http://localhost:18080"
kubectl port-forward -n "$NS" svc/kubetrust 18080:80 >/tmp/kubetrust-pf.log 2>&1 &
PF_PID=$!
sleep 3
for i in $(seq 1 10); do
  if curl -sf http://127.0.0.1:18080/healthz >/dev/null 2>&1; then break; fi
  sleep 1
  [ "$i" = 10 ] && { echo "FAIL: dashboard not reachable"; exit 1; }
done
echo "DASHBOARD READY: http://localhost:18080"
echo "==> Cluster left running. Teardown: k3d cluster delete $CLUSTER_NAME (or re-run with --teardown)"
if [ "${1:-}" = "--teardown" ]; then
  k3d cluster delete "$CLUSTER_NAME"
fi
