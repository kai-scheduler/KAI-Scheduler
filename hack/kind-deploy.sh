#!/bin/bash
# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0

# Rebuilds one KAI Scheduler component and rolls it in a kind cluster:
#   1. reads the image the running deployment uses,
#   2. builds the component's image with that exact name and tag,
#   3. loads it into the kind nodes,
#   4. deletes the component's pods so the deployment starts them on the new image.
#
# Usage: hack/kind-deploy.sh <service>        (or: make kind-deploy SERVICE=<service>)
# Environment:
#   CLUSTER_NAME  kind cluster name (default: e2e-kai-scheduler)
#   NAMESPACE     namespace KAI is installed in (default: kai-scheduler)

set -euo pipefail

REPO_ROOT=$( cd "$( dirname "${BASH_SOURCE[0]}" )" && pwd )/..
SERVICE=${1:-${SERVICE:-}}
CLUSTER_NAME=${CLUSTER_NAME:-e2e-kai-scheduler}
NAMESPACE=${NAMESPACE:-kai-scheduler}

# make target (image name) -> deployment name (also its pods' "app" label)
deployment_for() {
  case "$1" in
    scheduler)          echo kai-scheduler-default ;;
    binder)             echo binder ;;
    podgrouper)         echo pod-grouper ;;
    podgroupcontroller) echo podgroup-controller ;;
    queuecontroller)    echo queue-controller ;;
    admission)          echo admission ;;
    operator)           echo kai-operator ;;
    *)                  return 1 ;;
  esac
}
SUPPORTED="scheduler binder podgrouper podgroupcontroller queuecontroller admission operator"

if [ -z "$SERVICE" ] || ! DEPLOYMENT=$(deployment_for "$SERVICE"); then
  echo "Usage: make kind-deploy SERVICE=<service> [CLUSTER_NAME=$CLUSTER_NAME]" >&2
  echo "  <service> is one of: $SUPPORTED" >&2
  exit 1
fi

if ! grep -qx "$CLUSTER_NAME" <<< "$(kind get clusters 2>/dev/null)"; then
  echo "Error: no kind cluster named $CLUSTER_NAME. Set CLUSTER_NAME, or create one with hack/setup-e2e-cluster.sh." >&2
  exit 1
fi

KUBECTL=(kubectl --context "kind-${CLUSTER_NAME}" -n "$NAMESPACE")

IMAGE=$("${KUBECTL[@]}" get deployment "$DEPLOYMENT" \
  -o jsonpath='{range .spec.template.spec.containers[*]}{.image}{"\n"}{end}' | grep "/${SERVICE}:" | head -1 || true)
if [ -z "$IMAGE" ]; then
  echo "Error: deployment $NAMESPACE/$DEPLOYMENT in kind-$CLUSTER_NAME has no container running a .../${SERVICE}:<tag> image." >&2
  exit 1
fi
if [[ "$IMAGE" == *@* ]]; then
  echo "Error: $DEPLOYMENT pins its image by digest ($IMAGE); kind-deploy needs a tag to rebuild." >&2
  exit 1
fi

PULL_POLICY=$("${KUBECTL[@]}" get deployment "$DEPLOYMENT" \
  -o jsonpath="{.spec.template.spec.containers[?(@.image==\"$IMAGE\")].imagePullPolicy}")
if [ "$PULL_POLICY" = "Always" ]; then
  echo "Warning: $DEPLOYMENT uses imagePullPolicy Always, so the node pulls $IMAGE again and ignores the loaded image." >&2
fi

REPO=${IMAGE%:*}          # localhost:30100/scheduler
TAG=${IMAGE##*:}          # 0.0.0-abc1234 or v0.19.1
REPO_BASE=${REPO%/*}      # localhost:30100

echo "Building $IMAGE..."
# --load puts the result in the docker daemon also when buildx uses a docker-container builder.
make -C "$REPO_ROOT" "$SERVICE" DOCKER_REPO_BASE="$REPO_BASE" VERSION="$TAG" \
  DOCKER_BUILDX_ADDITIONAL_ARGS="${DOCKER_BUILDX_ADDITIONAL_ARGS:---load}"

echo "Loading $IMAGE into kind cluster $CLUSTER_NAME..."
kind load docker-image "$IMAGE" --name "$CLUSTER_NAME"

echo "Restarting $DEPLOYMENT pods..."
"${KUBECTL[@]}" delete pod -l "app=${DEPLOYMENT}" --wait=true
# The old pods are gone, so every pod with the label from here on is a new one.
for _ in $(seq 1 60); do
  [ -n "$("${KUBECTL[@]}" get pod -l "app=${DEPLOYMENT}" -o name)" ] && break
  sleep 2
done
"${KUBECTL[@]}" wait pod -l "app=${DEPLOYMENT}" --for=condition=Ready --timeout=180s

echo "$SERVICE now runs the local build of $IMAGE in kind-$CLUSTER_NAME."
