#!/usr/bin/env bash
# Build the release artifacts: UI bundle + checksums, backend image.
#   bash hack/release.sh v0.1.0 [--push]
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="${1:?usage: release.sh <version> [--push]}"
PUSH="${2:-}"
IMAGE="ghcr.io/d9705996/argocd-extension-keda/backend"

if [ -n "$PUSH" ] && [ "$PUSH" != "--push" ]; then
  echo "Unknown option: $PUSH" >&2
  exit 1
fi
node "$ROOT/hack/release-version.js" check "$VERSION"

echo "==> UI bundle"
(cd "$ROOT/ui" && npm ci --no-fund --no-audit && npm run typecheck)
bash "$ROOT/hack/package-ui.sh"

echo "==> Backend image $IMAGE:$VERSION (runs the tests)"
if [ "$PUSH" = "--push" ]; then
  tags=(-t "$IMAGE:$VERSION")
  if [[ "$VERSION" != *-* ]]; then
    tags+=(-t "$IMAGE:latest")
  fi
  docker buildx build --platform linux/amd64,linux/arm64 \
    "${tags[@]}" --push "$ROOT/backend"
else
  docker build -t "$IMAGE:$VERSION" "$ROOT/backend"
fi

echo "Artifacts: ui/dist/extension-keda.tar ui/dist/checksums.txt, image $IMAGE:$VERSION"
