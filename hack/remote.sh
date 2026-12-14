#!/usr/bin/env bash
# Optional, after up.sh: a second minikube cluster with KEDA, registered in the
# demo Argo CD as "edge", with demo applications on it. Run it again when the
# cluster's address changed after a restart.
source "$(dirname "$0")/common.sh"

REMOTE="$PROFILE-remote"
r() { kubectl --context "$REMOTE" "$@"; }

if ! minikube -p "$REMOTE" status >/dev/null 2>&1; then
  log "Starting minikube profile '$REMOTE' in the network of '$PROFILE'"
  minikube start -p "$REMOTE" --driver=docker --network="$PROFILE" --cpus=2 --memory=1900 --keep-context
fi

log "Installing KEDA on the remote cluster"
helm --kube-context "$REMOTE" upgrade --install keda keda --repo https://kedacore.github.io/charts \
  $(version_flag "$KEDA_CHART_VERSION") \
  -n keda --create-namespace --wait --timeout 10m

log "Registering the cluster in Argo CD as 'edge'"
r apply -f - <<EOF
apiVersion: v1
kind: ServiceAccount
metadata: {name: argocd-manager, namespace: kube-system}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: argocd-manager}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects: [{kind: ServiceAccount, name: argocd-manager, namespace: kube-system}]
---
apiVersion: v1
kind: Secret
type: kubernetes.io/service-account-token
metadata:
  name: argocd-manager-token
  namespace: kube-system
  annotations: {kubernetes.io/service-account.name: argocd-manager}
EOF
token=
for _ in $(seq 1 30); do
  token="$(r -n kube-system get secret argocd-manager-token -o jsonpath='{.data.token}' | base64 -d)"
  [ -n "$token" ] && break
  sleep 1
done
[ -n "$token" ] || { echo "No token for argocd-manager" >&2; exit 1; }
ca="$(r -n kube-system get secret argocd-manager-token -o jsonpath='{.data.ca\.crt}')"
k apply -f - <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: cluster-edge
  namespace: $NS
  labels: {argocd.argoproj.io/secret-type: cluster}
stringData:
  name: edge
  server: https://$(minikube -p "$REMOTE" ip):8443
  config: '{"bearerToken":"$token","tlsClientConfig":{"caData":"$ca"}}'
EOF

log "Turning on remote clusters in the backend"
k apply -f "$ROOT/deploy/remote-clusters.yaml"
k -n "$NS" set env deploy/keda-argocd-backend REMOTE_CLUSTERS=true
k -n "$NS" rollout status deploy/keda-argocd-backend --timeout=120s

log "Applying the remote demo applications"
k apply -f "$ROOT/deploy/local/demo/remote-applications.yaml"
for app in edge-sensors edge-guestbook; do
  for _ in $(seq 1 60); do
    [ "$(k -n "$NS" get application "$app" -o jsonpath='{.status.operationState.phase}' 2>/dev/null)" = Succeeded ] && break
    sleep 5
  done
  echo "  $app: $(k -n "$NS" get application "$app" -o jsonpath='{.status.sync.status}/{.status.health.status}')"
done
r apply -f "$ROOT/deploy/local/demo/remote-scalers.yaml"

log "Done. The failing trigger needs two minutes to be noticed by KEDA."
