#!/usr/bin/env bash
# Expose the Argo CD UI on http://localhost:${PORT:-8080}.
# Reconnects automatically when argocd-server restarts (e.g. after hack/ui.sh).
source "$(dirname "$0")/common.sh"
set +e
PORT="${PORT:-8080}"
echo "Argo CD UI: http://localhost:$PORT  (Ctrl+C to stop)"
echo "User: admin   Password: $(k -n "$NS" get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d)"
while true; do
  k -n "$NS" port-forward svc/argocd-server "$PORT:80"
  echo "port-forward stopped, reconnecting in 2s..."
  sleep 2
done
