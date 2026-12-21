#!/bin/bash
# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0
#
# Sets the demo up on existing clusters that already run KAI, Kueue, fake GPUs, and a MultiKueue manager
# with a ClusterQueue named cluster-queue on every worker.
# Builds KAI and kai-kueue-admission from this checkout, pushes them to IMAGE_REPO, upgrades KAI on the workers,
# and deploys kai-kueue-admission next to it. The manager is left as it is.
#
# Environment:
#   KUBECONFIG_DIR     directory with one <cluster>.kubeconfig per cluster (required)
#   WORKERS            worker cluster names (default "worker0 worker1")
#   IMAGE_REPO         registry to push to and pull from (required, e.g. ghcr.io/<user>/kai-scheduler)
#   PULL_SECRET        image pull Secret in the kai-scheduler and reservation namespaces (default ghcr-pull)
#   VERSION            image tag (default 0.0.0-kueuepoc-<commit>)
#   BUILD              false skips building and pushing (default true)
#   KAI_QUEUE          KAI queue created for the demo jobs (default kueue-demo)
#   PREEMPTION_DELAY   default 60s

set -eo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

: "${KUBECONFIG_DIR:?KUBECONFIG_DIR is required}"
: "${IMAGE_REPO:?IMAGE_REPO is required}"
: "${WORKERS:=worker0 worker1}"
: "${PULL_SECRET:=ghcr-pull}"
: "${VERSION:=0.0.0-kueuepoc-$(git -C "${REPO_ROOT}" rev-parse --short HEAD)}"
: "${BUILD:=true}"
: "${KAI_QUEUE:=kueue-demo}"
: "${PREEMPTION_DELAY:=60s}"

SERVICES="podgrouper scheduler binder resourcereservation scalingpod nodescaleadjuster podgroupcontroller queuecontroller admission operator numa-placement-exporter helm-hooks kai-kueue-admission"
WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/kueue-demo-XXXXXX")
trap 'rm -rf "${WORK_DIR}"' EXIT

build_and_push() {
  for service in ${SERVICES}; do
    log "Building ${service}"
    make -C "${REPO_ROOT}" build-go-amd64 docker-build-generic SERVICE_NAME="${service}" \
      DOCKER_REPO_BASE="${IMAGE_REPO}" VERSION="${VERSION}" DOCKER_BUILD_PLATFORM=linux/amd64
    docker push "${IMAGE_REPO}/${service}:${VERSION}"
  done
}

upgrade_kai() {
  local worker=$1
  log "Upgrading KAI on ${worker} to ${VERSION}"
  hc "${worker}" upgrade kai-scheduler "${WORK_DIR}/kai-scheduler-${VERSION}.tgz" -n kai-scheduler --reuse-values \
    --set global.registry="${IMAGE_REPO}" --set global.tag="${VERSION}" \
    --set "global.imagePullSecrets[0].name=${PULL_SECRET}" --wait --timeout 10m
  kc "${worker}" -n kai-scheduler rollout status deployment/kai-scheduler-default --timeout=300s
}

apply_worker_objects() {
  local worker=$1
  kc "${worker}" apply -f - <<EOF
apiVersion: scheduling.run.ai/v2
kind: Queue
metadata:
  name: ${KAI_QUEUE}
spec:
  resources:
    # Deserved quota above the cluster's capacity, so even non-preemptible jobs are always in quota.
    gpu: {quota: 1000, limit: -1, overQuotaWeight: 1}
    cpu: {quota: 1000000, limit: -1, overQuotaWeight: 1}
    memory: {quota: 1000000, limit: -1, overQuotaWeight: 1}
---
apiVersion: kueue.x-k8s.io/v1beta2
kind: AdmissionCheck
metadata:
  name: kai
spec:
  controllerName: kai.scheduler/kueue-admission
EOF
}

[[ "${BUILD}" == "true" ]] && build_and_push
helm dependency build "${REPO_ROOT}/deployments/kai-scheduler"
helm package "${REPO_ROOT}/deployments/kai-scheduler" -d "${WORK_DIR}" --app-version "${VERSION}" --version "${VERSION}"

for worker in ${WORKERS}; do
  upgrade_kai "${worker}"
  apply_worker_objects "${worker}"
  install_admission "${worker}" "${IMAGE_REPO}/kai-kueue-admission:${VERSION}" Always "${PULL_SECRET}"
done

log "Demo ready on ${WORKERS}. Workers still run in baseline mode; switch with demo.sh mode kai."
