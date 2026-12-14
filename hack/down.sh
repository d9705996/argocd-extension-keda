#!/usr/bin/env bash
# Delete the local minikube profile, and hack/remote.sh's (only these).
source "$(dirname "$0")/common.sh"
minikube delete -p "$PROFILE-remote" || true
minikube delete -p "$PROFILE"
