#!/usr/bin/env bash
# Build the backend image inside minikube and (re)deploy it.
source "$(dirname "$0")/common.sh"

log "Building backend image inside minikube (runs gofmt, go vet and tests)"
minikube -p "$PROFILE" image build -t keda-argocd-backend:dev "$ROOT/backend"

log "Deploying backend"
k apply -f "$ROOT/deploy/backend.yaml"
# deploy/backend.yaml points at the released image; use the local build.
k -n "$NS" set image deploy/keda-argocd-backend backend=keda-argocd-backend:dev
# Keep what hack/remote.sh turned on.
if k -n "$NS" get role keda-argocd-backend-clusters >/dev/null 2>&1; then
  k -n "$NS" set env deploy/keda-argocd-backend REMOTE_CLUSTERS=true
fi
k -n "$NS" rollout restart deploy/keda-argocd-backend
k -n "$NS" rollout status deploy/keda-argocd-backend --timeout=120s
