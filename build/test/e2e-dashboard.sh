#!/usr/bin/env bash
# End-to-end smoke for the kubetrust phase-2 dashboard API on a local kind cluster.
#
# Mirrors the proven setup in build/test/e2e-kind.sh (docker build, kind cluster,
# `kind load docker-image` — no registry push, trust-manager Bundle CRD pre-apply,
# helm install with the known fresh-cluster workarounds) and then exercises the
# dashboard API served by the webhook on :8680 through a port-forward:
#
#   /healthz, /api/summary, /api/namespaces, POST .../enable|disable,
#   PUT .../exclusions, POST /api/workloads/{kind}/{ns}/{name}/restart,
#   /api/events?since=0 (SSE), /metrics
#
# It also verifies the chart surface live: dashboard containerPort/env/service
# and that the webhook SA holds the write-scoped RBAC (kubectl auth can-i).
#
# Prerequisites: docker, kind, helm, kubectl (kubectl via `arkade get kubectl`
# lands in ~/.arkade/bin, which this script adds to PATH if kubectl is absent).
#
# Usage:
#   bash build/test/e2e-dashboard.sh              # full run, cluster left running
#   bash build/test/e2e-dashboard.sh --teardown   # full run, cluster deleted after
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CLUSTER_NAME="kubetrust-e2e"
IMAGE="kubetrust/webhook:e2e"
RELEASE="kubetrust"
NS="kubetrust-system"
KCTX="kind-$CLUSTER_NAME"
PF_PORT="${PF_PORT:-18080}"
BASE="http://127.0.0.1:$PF_PORT"

if ! command -v kubectl >/dev/null 2>&1 && [ -x "$HOME/.arkade/bin/kubectl" ]; then
  export PATH="$HOME/.arkade/bin:$PATH"
fi
for tool in docker kind helm kubectl curl; do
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
# check is allowed to fail. (Proven phase-1 helper, reused verbatim.)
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

fail() { echo "FAIL: $1" >&2; exit 1; }

# poll_api <grep-pattern> [tries]: poll /api/namespaces until the pattern
# shows up. The dashboard reads namespace state from an informer cache, so a
# write through the API can take a watch round-trip to become visible.
poll_ns_api() {
  local pattern="$1" tries="${2:-30}" i
  for i in $(seq 1 "$tries"); do
    if curl -fsS --max-time 5 "$BASE/api/namespaces" 2>/dev/null | grep -q "$pattern"; then
      return 0
    fi
    sleep 1
  done
  return 1
}

# The context pin below (and `kind create cluster` itself) repoints the user's
# global kubeconfig, so capture the prior context before touching the cluster
# and restore it when the script exits — normally or on INT/TERM. (Mandatory:
# phase-1 final review flagged this; do not regress.)
PRIOR_CONTEXT="$(kubectl config current-context 2>/dev/null || true)"
PF_PID=""
PF_LOG="$(mktemp)"
SSE_FILE=""
restore_context() {
  if [ -n "${PF_PID:-}" ]; then
    kill "$PF_PID" >/dev/null 2>&1 || true
  fi
  if [ -n "${PF_LOG:-}" ] && [ -f "$PF_LOG" ]; then
    rm -f "$PF_LOG"
  fi
  if [ -n "${SSE_FILE:-}" ] && [ -f "$SSE_FILE" ]; then
    rm -f "$SSE_FILE"
  fi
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

echo "==> Building webhook image $IMAGE"
docker build -t "$IMAGE" "$REPO_ROOT/build"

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
kubectl config use-context "$KCTX" >/dev/null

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
# dashboard.enabled=true is the default; passed explicitly so the smoke always
# exercises the dashboard surface.
if ! helm upgrade --install "$RELEASE" "$REPO_ROOT/chart" -n "$NS" --create-namespace \
    -f "$REPO_ROOT/build/test/values-test.yaml" \
    --set webhook.image.repository="${IMAGE%%:*}" \
    --set webhook.image.tag="${IMAGE##*:}" \
    --set webhook.image.pullPolicy=IfNotPresent \
    --set trust-manager.crds.enabled=false \
    --set namespace.skipCreation=true \
    --set dashboard.enabled=true; then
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
  --set namespace.skipCreation=true \
  --set dashboard.enabled=true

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
kubectl delete deployment smoke -n default --ignore-not-found --wait=true
kubectl annotate namespace default kubetrust.io/exclude-workloads- >/dev/null 2>&1 || true

echo "==> Creating smoke deployment (restart target + admission-event source)"
# The injection wait proves the webhook is serving before the dashboard checks;
# the admitted pod also populates the stats ring the SSE assertion drains.
if create_and_wait_injected smoke; then
  echo "CONTROL INJECTION OK"
else
  echo "FAIL: control workload not injected — webhook not serving" >&2
  exit 1
fi

echo "==> Verifying chart surface live (Task 9)"
DEPLOY_PORTS="$(kubectl get deployment kubetrust -n "$NS" -o jsonpath='{.spec.template.spec.containers[0].ports[*].containerPort}')"
if [ "$DEPLOY_PORTS" = "8443 8680" ]; then
  echo "DASHBOARD PORT OK (containerPorts: $DEPLOY_PORTS)"
else
  fail "deployment containerPorts are '$DEPLOY_PORTS', want '8443 8680'"
fi
for ev in DASHBOARD_ENABLED DASHBOARD_PORT DASHBOARD_READ_ONLY CA_CONFIGMAP_NAMESPACE; do
  V="$(kubectl get deployment kubetrust -n "$NS" \
    -o "jsonpath={.spec.template.spec.containers[0].env[?(@.name==\"$ev\")].value}")"
  [ -n "$V" ] || fail "deployment env $ev missing"
done
# The env name alone is not enough: the chart must actually opt the binary OUT
# of the dashboard when dashboard.enabled=false (the binary default is true).
DASH_ENABLED_VALUE="$(kubectl get deployment kubetrust -n "$NS" \
  -o 'jsonpath={.spec.template.spec.containers[0].env[?(@.name=="DASHBOARD_ENABLED")].value}')"
if [ "$DASH_ENABLED_VALUE" = "true" ]; then
  echo "DASHBOARD ENABLED VALUE OK (DASHBOARD_ENABLED=$DASH_ENABLED_VALUE)"
else
  fail "deployment env DASHBOARD_ENABLED='$DASH_ENABLED_VALUE', want 'true'"
fi
echo "DASHBOARD ENV OK (DASHBOARD_ENABLED=$(kubectl get deployment kubetrust -n "$NS" -o 'jsonpath={.spec.template.spec.containers[0].env[?(@.name=="DASHBOARD_ENABLED")].value}'), DASHBOARD_PORT=$(kubectl get deployment kubetrust -n "$NS" -o 'jsonpath={.spec.template.spec.containers[0].env[?(@.name=="DASHBOARD_PORT")].value}'), DASHBOARD_READ_ONLY=$(kubectl get deployment kubetrust -n "$NS" -o 'jsonpath={.spec.template.spec.containers[0].env[?(@.name=="DASHBOARD_READ_ONLY")].value}'), CA_CONFIGMAP_NAMESPACE=$(kubectl get deployment kubetrust -n "$NS" -o 'jsonpath={.spec.template.spec.containers[0].env[?(@.name=="CA_CONFIGMAP_NAMESPACE")].value}'))"
SVC_PORTS="$(kubectl get svc kubetrust -n "$NS" -o jsonpath='{.spec.ports[*].port}')"
if [ "$SVC_PORTS" = "443 80" ]; then
  echo "DASHBOARD SERVICE PORT OK (service ports: $SVC_PORTS)"
else
  fail "service ports are '$SVC_PORTS', want '443 80'"
fi

echo "==> Verifying write-scoped RBAC for the webhook SA (Task 9)"
CAN_I() {
  local verb="$1" res="$2" out
  out="$(kubectl auth can-i "$verb" "$res" --as="system:serviceaccount:$NS:$RELEASE")"
  if [ "$out" = "yes" ]; then
    echo "RBAC OK: SA $RELEASE can $verb $res"
  else
    fail "webhook SA cannot '$verb $res' (got: $out)"
  fi
}
CAN_I patch namespaces
CAN_I get configmaps
CAN_I get pods
CAN_I patch deployments.apps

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
echo "PORT-FORWARD OK"

echo "==> [1/8] GET /healthz"
BODY="$(curl -fsS "$BASE/healthz")"
if [ "$BODY" = "ok" ]; then echo "HEALTHZ OK (body: $BODY)"; else fail "/healthz returned '$BODY', want 'ok'"; fi

echo "==> [2/8] GET /api/summary (namespacesEnabled >= 1, engine == webhook)"
SUMMARY="$(curl -fsS "$BASE/api/summary")"
NS_ENABLED="$(grep -o '"namespacesEnabled":[0-9]*' <<<"$SUMMARY" | cut -d: -f2)"
ENGINE="$(grep -o '"engine":"[^"]*"' <<<"$SUMMARY")"
if [ -n "$NS_ENABLED" ] && [ "$NS_ENABLED" -ge 1 ]; then
  echo "SUMMARY OK (namespacesEnabled: $NS_ENABLED, $ENGINE)"
else
  fail "/api/summary namespacesEnabled='$NS_ENABLED' (want >= 1); summary: $SUMMARY"
fi
if [ "$ENGINE" = '"engine":"webhook"' ]; then
  echo "ENGINE OK"
else
  fail "/api/summary engine='$ENGINE', want '\"engine\":\"webhook\"'"
fi

echo "==> [3/8] GET /api/namespaces (default enabled: true)"
if poll_ns_api '"name":"default","enabled":true'; then
  echo "NAMESPACES OK (default enabled)"
else
  fail "/api/namespaces never listed default with enabled:true"
fi

echo "==> [4/8] POST /api/namespaces/default/disable -> enabled: false -> re-enable"
RSP="$(curl -fsS -X POST "$BASE/api/namespaces/default/disable")"
[ "$RSP" = '{"status":"ok"}' ] || fail "disable returned '$RSP'"
if poll_ns_api '"name":"default","enabled":false'; then
  echo "DISABLE OK (/api/namespaces shows default enabled:false)"
else
  fail "/api/namespaces never showed default enabled:false after disable"
fi
if [ -z "$(kubectl get ns default -o jsonpath='{.metadata.labels.kubetrust}')" ]; then
  echo "LABEL REMOVED OK (kubetrust label gone from default)"
else
  fail "kubetrust label still present on default after disable"
fi
RSP="$(curl -fsS -X POST "$BASE/api/namespaces/default/enable")"
[ "$RSP" = '{"status":"ok"}' ] || fail "enable returned '$RSP'"
if poll_ns_api '"name":"default","enabled":true'; then
  echo "REENABLE OK (/api/namespaces shows default enabled:true)"
else
  fail "/api/namespaces never showed default enabled:true after re-enable"
fi

echo "==> [5/8] PUT /api/namespaces/default/exclusions {entries:[Deployment/x]}"
RSP="$(curl -fsS -X PUT -H 'Content-Type: application/json' \
  -d '{"entries":["Deployment/x"]}' "$BASE/api/namespaces/default/exclusions")"
[ "$RSP" = '{"status":"ok"}' ] || fail "exclusions PUT returned '$RSP'"
ANNOT="$(kubectl get ns default -o jsonpath='{.metadata.annotations.kubetrust\.io/exclude-workloads}')"
if [ "$ANNOT" = "Deployment/x" ]; then
  echo "EXCLUSION OK (annotation kubetrust.io/exclude-workloads: $ANNOT)"
else
  fail "exclusion annotation is '$ANNOT', want 'Deployment/x'"
fi
RSP="$(curl -fsS -X PUT -H 'Content-Type: application/json' \
  -d '{"entries":[]}' "$BASE/api/namespaces/default/exclusions")"
[ "$RSP" = '{"status":"ok"}' ] || fail "exclusions clear returned '$RSP'"
ANNOT="$(kubectl get ns default -o jsonpath='{.metadata.annotations.kubetrust\.io/exclude-workloads}')"
if [ -z "$ANNOT" ]; then
  echo "EXCLUSION CLEAR OK (annotation removed)"
else
  fail "exclusion annotation still '$ANNOT' after clearing PUT"
fi

echo "==> [6/8] POST /api/workloads/Deployment/default/smoke/restart"
CODE="$(curl -fsS -o /dev/null -w '%{http_code}' -X POST "$BASE/api/workloads/Deployment/default/smoke/restart")"
if [ "$CODE" = "200" ]; then
  echo "RESTART OK (HTTP $CODE)"
else
  fail "restart returned HTTP $CODE, want 200"
fi
RESTARTED_AT="$(kubectl get deployment smoke -n default -o jsonpath='{.spec.template.metadata.annotations.kubectl\.kubernetes\.io/restartedAt}')"
if [ -n "$RESTARTED_AT" ]; then
  echo "RESTARTEDAT OK (kubectl.kubernetes.io/restartedAt: $RESTARTED_AT)"
else
  fail "deployment smoke restartedAt annotation not set"
fi

echo "==> [7/8] GET /api/events?since=0 (SSE: event: admission within ~5s)"
SSE_FILE="$(mktemp)"
# --max-time ends the stream after 6s (curl exit 28) but the bytes already
# received are in the file; the stats ring was populated by the smoke pod's
# admission, so the drain emits frames immediately.
curl -fsS -N --max-time 6 "$BASE/api/events?since=0" 2>/dev/null | head -c 4096 >"$SSE_FILE" || true
if grep -q "event: admission" "$SSE_FILE"; then
  echo "SSE OK (first frame: $(head -n 3 "$SSE_FILE" | tr '\n' ' '))"
else
  fail "no 'event: admission' in first SSE bytes; got: $(head -c 200 "$SSE_FILE")"
fi

echo "==> [8/8] GET /metrics (kubetrust_admission_total)"
if curl -fsS "$BASE/metrics" | grep -q "kubetrust_admission_total"; then
  echo "METRICS OK (kubetrust_admission_total present)"
else
  fail "/metrics missing kubetrust_admission_total"
fi

echo "==> Cleanup"
kubectl delete deployment smoke -n default --wait=true
kubectl annotate namespace default kubetrust.io/exclude-workloads- >/dev/null 2>&1 || true

if $TEARDOWN; then
  echo "==> Deleting kind cluster"
  kind delete cluster --name "$CLUSTER_NAME"
else
  echo "==> Done. Cluster $CLUSTER_NAME left running (delete with: kind delete cluster --name $CLUSTER_NAME)"
fi
