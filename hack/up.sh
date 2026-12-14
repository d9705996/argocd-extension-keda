#!/usr/bin/env bash
# Create the whole local environment: minikube + KEDA + Argo CD + extension +
# demo applications.
source "$(dirname "$0")/common.sh"

if ! minikube -p "$PROFILE" status >/dev/null 2>&1; then
  log "Starting minikube profile '$PROFILE' (current kubectl context is left unchanged)"
  minikube start -p "$PROFILE" --driver=docker --cpus=4 --memory=3500 --keep-context
fi

log "Enabling metrics-server (CPU metrics for HPAs)"
minikube -p "$PROFILE" addons enable metrics-server

log "Installing KEDA"
h upgrade --install keda keda --repo https://kedacore.github.io/charts \
  $(version_flag "$KEDA_CHART_VERSION") \
  -n keda --create-namespace --wait --timeout 10m

# The UI ConfigMap must exist before argocd-server starts (its init container reads it).
"$ROOT/hack/ui.sh"

log "Installing Argo CD"
h upgrade --install argocd argo-cd --repo https://argoproj.github.io/argo-helm \
  $(version_flag "$ARGOCD_CHART_VERSION") \
  -n "$NS" --create-namespace -f "$ROOT/deploy/local/argocd-values.yaml" --wait --timeout 10m

"$ROOT/hack/backend.sh"

log "Applying demo applications"
k apply -f "$ROOT/deploy/local/demo/applications.yaml"

log "Waiting for the first sync"
for app in orders mailer checkout guestbook helm-guestbook reports web static; do
  for _ in $(seq 1 60); do
    [ "$(k -n "$NS" get application "$app" -o jsonpath='{.status.operationState.phase}' 2>/dev/null)" = Succeeded ] && break
    sleep 5
  done
  echo "  $app: $(k -n "$NS" get application "$app" -o jsonpath='{.status.sync.status}/{.status.health.status}')"
done
k apply -f "$ROOT/deploy/local/demo/scalers.yaml"

log "Done. The failing triggers need two minutes to be noticed by KEDA."
echo "Admin password: $(k -n "$NS" get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d)"
echo "Open the UI:    bash hack/port-forward.sh   ->  http://localhost:8080 (user: admin)"
