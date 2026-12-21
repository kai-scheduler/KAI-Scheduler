#!/bin/bash
# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0
#
# Helpers shared by the demo scripts. Callers define WORK_DIR and PREEMPTION_DELAY.

DEMO_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO_ROOT=$(cd "${DEMO_DIR}/../.." && pwd)

log() { echo -e "\n=== $*"; }

# kc <cluster> <kubectl args...> reaches $KUBECONFIG_DIR/<cluster>.kubeconfig if KUBECONFIG_DIR is set, else context kind-<cluster>.
kc() {
  local cluster=$1
  shift
  if [[ -n "${KUBECONFIG_DIR}" ]]; then
    kubectl --kubeconfig "${KUBECONFIG_DIR}/${cluster}.kubeconfig" "$@"
  else
    kubectl --context "kind-${cluster}" "$@"
  fi
}

hc() {
  local cluster=$1
  shift
  if [[ -n "${KUBECONFIG_DIR}" ]]; then
    helm --kubeconfig "${KUBECONFIG_DIR}/${cluster}.kubeconfig" "$@"
  else
    helm --kube-context "kind-${cluster}" "$@"
  fi
}

# install_admission <cluster> <image> <pull policy> [pull secret]
# Deploys kai-kueue-admission with the flags of the cluster's own KAI scheduler, so the dry run matches it.
install_admission() {
  local cluster=$1 image=$2 pull_policy=$3 pull_secret=$4
  log "Installing kai-kueue-admission on ${cluster}"
  local scheduler_args args pull_secrets='[]'
  scheduler_args=$(kc "${cluster}" -n kai-scheduler get deployment kai-scheduler-default \
    -o jsonpath='{.spec.template.spec.containers[0].args}')
  args=$(jq -c --arg delay "${PREEMPTION_DELAY}" \
    '[.[] | select(startswith("--listen-address") | not)] + ["--preemption-delay=" + $delay, "--v=3"]' <<<"${scheduler_args}")
  [[ -n "${pull_secret}" ]] && pull_secrets="[{\"name\":\"${pull_secret}\"}]"

  kc "${cluster}" apply -f "${DEMO_DIR}/manifests/kai-kueue-admission.yaml"
  kc "${cluster}" -n kai-scheduler patch deployment kai-kueue-admission --type json -p "[
    {\"op\": \"replace\", \"path\": \"/spec/template/spec/containers/0/image\", \"value\": \"${image}\"},
    {\"op\": \"replace\", \"path\": \"/spec/template/spec/containers/0/imagePullPolicy\", \"value\": \"${pull_policy}\"},
    {\"op\": \"replace\", \"path\": \"/spec/template/spec/containers/0/args\", \"value\": ${args}},
    {\"op\": \"add\", \"path\": \"/spec/template/spec/imagePullSecrets\", \"value\": ${pull_secrets}}
  ]"
  kc "${cluster}" -n kai-scheduler rollout restart deployment/kai-kueue-admission
  kc "${cluster}" -n kai-scheduler rollout status deployment/kai-kueue-admission --timeout=300s
}
