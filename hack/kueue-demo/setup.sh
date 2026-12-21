#!/bin/bash
# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0
#
# Creates the KAI + MultiKueue demo: one manager kind cluster and WORKERS kind clusters with fake GPU nodes.
# Each worker runs KAI, Kueue, and kai-kueue-admission; the manager runs Kueue with MultiKueue.
#
# Environment:
#   WORKERS            worker cluster names (default "worker1 worker2")
#   MANAGER            manager cluster name (default "manager")
#   NODES_PER_WORKER   GPU nodes per worker, 8 fake GPUs each (default 2)
#   KUEUE_VERSION      Kueue release (default v0.20.9)
#   KAI_VERSION        KAI release to install; empty builds KAI from this checkout (default empty)
#   PREEMPTION_DELAY   how long a workload waits for free capacity before it may be admitted with evictions (default 60s)
#   KIND_IMAGE         kind node image (default kindest/node:v1.35.0)

set -eo pipefail

source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

: "${WORKERS:=worker1 worker2}"
: "${MANAGER:=manager}"
: "${NODES_PER_WORKER:=2}"
: "${KUEUE_VERSION:=v0.20.9}"
: "${KAI_VERSION:=}"
: "${PREEMPTION_DELAY:=60s}"
: "${KIND_IMAGE:=kindest/node:v1.35.0}"
: "${FAKE_GPU_OPERATOR_VERSION:=0.2.0}"

ARCH=$(go env GOARCH)
LOCAL_REGISTRY=localhost:30100
WORKLOAD_IMAGE=registry.k8s.io/e2e-test-images/agnhost:2.53
WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/kueue-demo-XXXXXX")
trap 'rm -rf "${WORK_DIR}"' EXIT

ctx() { echo "kind-$1"; }

create_cluster() {
  local name=$1 gpu_nodes=$2
  if kind get clusters 2>/dev/null | grep -qx "${name}"; then
    log "Cluster ${name} already exists"
    return
  fi
  local config="${WORK_DIR}/${name}-kind.yaml"
  {
    echo "kind: Cluster"
    echo "apiVersion: kind.x-k8s.io/v1alpha4"
    echo "nodes:"
    echo "- role: control-plane"
    for _ in $(seq 1 "${gpu_nodes}"); do
      cat <<EOF
- role: worker
  labels:
    run.ai/simulated-gpu-node-pool: default
    nvidia.com/gpu.deploy.device-plugin: "true"
    nvidia.com/gpu.deploy.dcgm-exporter: "true"
    nvidia.com/gpu.memory: "11441"
EOF
    done
  } >"${config}"
  log "Creating cluster ${name}"
  kind create cluster --name "${name}" --image "${KIND_IMAGE}" --config "${config}"
}

# Applies a manifest until Kueue's webhooks accept it.
apply_with_retry() {
  local context=$1 file=$2
  for _ in $(seq 1 30); do
    if kubectl --context "${context}" apply --server-side -f "${file}"; then
      return
    fi
    sleep 5
  done
  echo "Failed to apply ${file} to ${context}" >&2
  exit 1
}

install_kueue() {
  local context=$1
  log "Installing Kueue ${KUEUE_VERSION} on ${context}"
  kubectl --context "${context}" apply --server-side \
    -f "https://github.com/kubernetes-sigs/kueue/releases/download/${KUEUE_VERSION}/manifests.yaml"
  kubectl --context "${context}" -n kueue-system rollout status deployment/kueue-controller-manager --timeout=300s
}

install_fake_gpu_operator() {
  local context=$1
  log "Installing fake-gpu-operator on ${context}"
  helm --kube-context "${context}" upgrade -i gpu-operator \
    oci://ghcr.io/run-ai/fake-gpu-operator/fake-gpu-operator \
    --namespace gpu-operator --create-namespace --version "${FAKE_GPU_OPERATOR_VERSION}" \
    --values "${REPO_ROOT}/hack/fake-gpu-operator-values.yaml" --set draPlugin.enabled=false --wait
}

build_kai() {
  [[ -n "${KAI_VERSION}" ]] && return
  KAI_BUILD_VERSION=0.0.0-$(git -C "${REPO_ROOT}" rev-parse --short HEAD | sed 's/^0*//')
  log "Building KAI ${KAI_BUILD_VERSION} from ${REPO_ROOT}"
  make -C "${REPO_ROOT}" build DOCKER_REPO_BASE="${LOCAL_REGISTRY}" VERSION="${KAI_BUILD_VERSION}"
  helm dependency build "${REPO_ROOT}/deployments/kai-scheduler"
  helm package "${REPO_ROOT}/deployments/kai-scheduler" -d "${WORK_DIR}" \
    --app-version "${KAI_BUILD_VERSION}" --version "${KAI_BUILD_VERSION}"
}

install_kai() {
  local name=$1 context
  context=$(ctx "$1")
  log "Installing KAI on ${context}"
  local values=(--values "${REPO_ROOT}/hack/kai-scheduler-fake-npe-values.yaml" --set global.gpuSharing=true)
  if [[ -n "${KAI_VERSION}" ]]; then
    helm --kube-context "${context}" upgrade -i kai-scheduler oci://ghcr.io/kai-scheduler/kai-scheduler/kai-scheduler \
      -n kai-scheduler --create-namespace --version "${KAI_VERSION}" "${values[@]}" --wait
  else
    for image in $(docker images --format '{{.Repository}}:{{.Tag}}' | grep "^${LOCAL_REGISTRY}/.*:${KAI_BUILD_VERSION}$"); do
      kind load docker-image "${image}" --name "${name}"
    done
    helm --kube-context "${context}" upgrade -i kai-scheduler "${WORK_DIR}/kai-scheduler-${KAI_BUILD_VERSION}.tgz" \
      -n kai-scheduler --create-namespace "${values[@]}" --wait
  fi
  kubectl --context "${context}" get clusterrole pods-patcher >/dev/null 2>&1 ||
    kubectl --context "${context}" create clusterrole pods-patcher --verb=patch --resource=pods
  kubectl --context "${context}" -n kai-resource-reservation get rolebinding fake-status-updater >/dev/null 2>&1 ||
    kubectl --context "${context}" create rolebinding fake-status-updater --clusterrole=pods-patcher \
      --serviceaccount=gpu-operator:status-updater -n kai-resource-reservation

  # The operator renders the scheduler's ConfigMap from the default SchedulingShard.
  for _ in $(seq 1 60); do
    kubectl --context "${context}" -n kai-scheduler get configmap kai-scheduler-default >/dev/null 2>&1 && return
    sleep 5
  done
  echo "ConfigMap kai-scheduler/kai-scheduler-default did not appear on ${context}" >&2
  exit 1
}

build_admission() {
  ADMISSION_IMAGE="${LOCAL_REGISTRY}/kai-kueue-admission:demo"
  log "Building ${ADMISSION_IMAGE}"
  make -C "${REPO_ROOT}" builder "build-go-${ARCH}" docker-build-generic \
    SERVICE_NAME=kai-kueue-admission DOCKER_REPO_BASE="${LOCAL_REGISTRY}" VERSION=demo \
    DOCKER_BUILD_PLATFORM="linux/${ARCH}"
}

setup_worker() {
  local name=$1 context
  context=$(ctx "$1")
  install_fake_gpu_operator "${context}"
  install_kai "${name}"
  install_kueue "${context}"
  apply_with_retry "${context}" "${DEMO_DIR}/manifests/worker.yaml"
  kind load docker-image "${ADMISSION_IMAGE}" --name "${name}"
  install_admission "${name}" "${ADMISSION_IMAGE}" Never
  kind load docker-image "${WORKLOAD_IMAGE}" --name "${name}"
}

setup_manager() {
  local context
  context=$(ctx "${MANAGER}")
  install_kueue "${context}"
  apply_with_retry "${context}" "${DEMO_DIR}/manifests/manager.yaml"

  local config="${WORK_DIR}/multikueue.yaml" clusters=""
  for worker in ${WORKERS}; do
    log "Connecting ${worker} to the manager"
    kind get kubeconfig --internal --name "${worker}" >"${WORK_DIR}/${worker}.kubeconfig"
    kubectl --context "${context}" -n kueue-system create secret generic "${worker}-kubeconfig" \
      --from-file=kubeconfig="${WORK_DIR}/${worker}.kubeconfig" --dry-run=client -o yaml |
      kubectl --context "${context}" apply -f -
    clusters+="  - ${worker}"$'\n'
    cat >>"${config}" <<EOF
apiVersion: kueue.x-k8s.io/v1beta2
kind: MultiKueueCluster
metadata:
  name: ${worker}
spec:
  clusterSource:
    kubeConfig:
      locationType: Secret
      location: ${worker}-kubeconfig
---
EOF
  done
  cat >>"${config}" <<EOF
apiVersion: kueue.x-k8s.io/v1beta2
kind: MultiKueueConfig
metadata:
  name: workers
spec:
  clusters:
${clusters}
EOF
  apply_with_retry "${context}" "${config}"
  kubectl --context "${context}" wait --for=condition=Active multikueuecluster --all --timeout=180s
  kubectl --context "${context}" wait --for=condition=Active admissioncheck/multikueue --timeout=180s
}

docker pull "${WORKLOAD_IMAGE}"
for worker in ${WORKERS}; do
  create_cluster "${worker}" "${NODES_PER_WORKER}"
done
create_cluster "${MANAGER}" 0

build_kai
build_admission
for worker in ${WORKERS}; do
  setup_worker "${worker}"
done
setup_manager

"${DEMO_DIR}/demo.sh" mode kai

log "Demo ready: manager context $(ctx "${MANAGER}"), workers: ${WORKERS}"
echo "Next: ${DEMO_DIR}/demo.sh fragmentation"
