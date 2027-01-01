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
# Deploys the placement advisor with the flags of the cluster's own KAI scheduler, so the dry run matches it.
install_admission() {
  local cluster=$1 image=$2 pull_policy=$3 pull_secret=$4
  log "Installing the placement advisor on ${cluster}"
  local scheduler_args args pull_secrets='[]'
  scheduler_args=$(kc "${cluster}" -n kai-scheduler get deployment kai-scheduler-default \
    -o jsonpath='{.spec.template.spec.containers[0].args}')
  args=$(jq -c --arg delay "${PREEMPTION_DELAY}" \
    '[.[] | select(startswith("--listen-address") | not)] + ["--kueue-preemption-delay=" + $delay, "--v=3"]' <<<"${scheduler_args}")
  [[ -n "${pull_secret}" ]] && pull_secrets="[{\"name\":\"${pull_secret}\"}]"

  kc "${cluster}" apply -f "${DEMO_DIR}/manifests/placement-advisor.yaml"
  kc "${cluster}" -n kai-scheduler patch deployment kai-placement-advisor --type json -p "[
    {\"op\": \"replace\", \"path\": \"/spec/template/spec/containers/0/image\", \"value\": \"${image}\"},
    {\"op\": \"replace\", \"path\": \"/spec/template/spec/containers/0/imagePullPolicy\", \"value\": \"${pull_policy}\"},
    {\"op\": \"replace\", \"path\": \"/spec/template/spec/containers/0/args\", \"value\": ${args}},
    {\"op\": \"add\", \"path\": \"/spec/template/spec/imagePullSecrets\", \"value\": ${pull_secrets}}
  ]"
  kc "${cluster}" -n kai-scheduler rollout restart deployment/kai-placement-advisor
  kc "${cluster}" -n kai-scheduler rollout status deployment/kai-placement-advisor --timeout=300s
}
