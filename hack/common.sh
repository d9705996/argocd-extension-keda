# Shared settings for the local dev scripts. Every kubectl/helm call names the
# context explicitly, so the scripts never touch your other clusters or switch
# your current context.
set -euo pipefail

# Git Bash: "pwd -W" gives C:/... paths, which Windows tools (kubectl, helm,
# minikube) understand without MSYS path conversion (turned off below).
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && { pwd -W 2>/dev/null || pwd; })"
PROFILE="${PROFILE:-keda-ext}"
CTX="$PROFILE"
NS=argocd

ARGOCD_CHART_VERSION="${ARGOCD_CHART_VERSION:-}"   # empty = latest
KEDA_CHART_VERSION="${KEDA_CHART_VERSION:-}"       # empty = latest

# Isolated helm repo config/cache: don't depend on (or modify) the user's repos.
export HELM_REPOSITORY_CONFIG="$ROOT/.cache/helm/repositories.yaml"
export HELM_REPOSITORY_CACHE="$ROOT/.cache/helm/repository"
mkdir -p "$HELM_REPOSITORY_CACHE"

# Git Bash on Windows rewrites arguments like /foo into Windows paths.
export MSYS_NO_PATHCONV=1

k() { kubectl --context "$CTX" "$@"; }
h() { helm --kube-context "$CTX" "$@"; }
log() { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }

version_flag() { [ -n "$1" ] && echo "--version $1" || true; }
