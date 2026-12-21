#!/bin/bash
# Copyright 2026 NVIDIA CORPORATION
# SPDX-License-Identifier: Apache-2.0
#
# Drives the KAI + MultiKueue demo.
#
#   demo.sh mode kai|baseline   add or remove the KAI admission check on every worker's ClusterQueue
#   demo.sh fragmentation       both workers have 8 free GPUs; only the second has them on one node
#   demo.sh eviction            one worker is full of low-priority jobs, the other frees a node after FREE_AFTER
#   demo.sh status              where each job landed, the KAI verdicts, and the evictions
#   demo.sh reset               delete every demo job
#
# Environment:
#   WORKERS, MANAGER        cluster names (default "worker1 worker2" and "manager")
#   KUBECONFIG_DIR          if set, cluster X is reached with $KUBECONFIG_DIR/X.kubeconfig; otherwise with context kind-X
#   NAMESPACE, LOCAL_QUEUE  where demo jobs are submitted (default team-a, user-queue)
#   KAI_QUEUE               KAI queue of the demo jobs (default team-a)
#   LOW, MEDIUM, HIGH       priority classes; HIGH must be non-preemptible (default low, medium, high)
#   GPU_NODE_SELECTOR       label selector of the GPU nodes (default run.ai/simulated-gpu-node-pool)
#   GPUS_PER_NODE           default 8
#   FREE_AFTER              eviction scenario: seconds until a node frees up, or "never" (default 30)
#   WAIT                    seconds to watch the submitted job (default 90)

set -eo pipefail

: "${WORKERS:=worker1 worker2}"
: "${MANAGER:=manager}"
: "${NAMESPACE:=team-a}"
: "${LOCAL_QUEUE:=user-queue}"
: "${KAI_QUEUE:=team-a}"
: "${LOW:=low}"
: "${MEDIUM:=medium}"
: "${HIGH:=high}"
: "${GPU_NODE_SELECTOR:=run.ai/simulated-gpu-node-pool}"
: "${GPUS_PER_NODE:=8}"
: "${FREE_AFTER:=30}"
: "${WAIT:=90}"

read -r -a WORKER_LIST <<<"${WORKERS}"
FREE_AFTER=${FREE_AFTER%s}
HALF=$((GPUS_PER_NODE / 2))

kc() {
  local cluster=$1
  shift
  if [[ -n "${KUBECONFIG_DIR}" ]]; then
    kubectl --kubeconfig "${KUBECONFIG_DIR}/${cluster}.kubeconfig" "$@"
  else
    kubectl --context "kind-${cluster}" "$@"
  fi
}

log() { echo -e "\n=== $*"; }

gpu_nodes() {
  kc "$1" get nodes -l "${GPU_NODE_SELECTOR}" -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' | sort
}

# submit_job <cluster> <name> <priority> <gpus> <seconds> [kueue] [node]
# A job with "kueue" goes through the manager's LocalQueue; the rest are fillers submitted straight to a worker.
submit_job() {
  local cluster=$1 name=$2 priority=$3 gpus=$4 duration=$5 kueue=$6 node=$7
  local queue_label="" node_selector=""
  [[ "${kueue}" == "kueue" ]] && queue_label="kueue.x-k8s.io/queue-name: ${LOCAL_QUEUE}"
  [[ -n "${node}" ]] && node_selector="nodeSelector: {kubernetes.io/hostname: ${node}}"
  kc "${cluster}" apply -f - <<EOF
apiVersion: batch/v1
kind: Job
metadata:
  name: ${name}
  namespace: ${NAMESPACE}
  labels:
    kai.scheduler/queue: ${KAI_QUEUE}
    kai-kueue-demo: "true"
    ${queue_label}
spec:
  backoffLimit: 0
  template:
    metadata:
      labels:
        kai.scheduler/queue: ${KAI_QUEUE}
    spec:
      schedulerName: kai-scheduler
      priorityClassName: ${priority}
      restartPolicy: Never
      terminationGracePeriodSeconds: 0
      ${node_selector}
      containers:
      - name: main
        image: registry.k8s.io/e2e-test-images/agnhost:2.53
        command: ["sleep", "${duration}"]
        resources:
          # A CPU request gives the workload a flavor on ClusterQueues that cover only CPU, so admission checks apply.
          requests:
            cpu: 100m
          limits:
            nvidia.com/gpu: ${gpus}
EOF
}

wait_running() {
  local cluster=$1
  shift
  for job in "$@"; do
    kc "${cluster}" -n "${NAMESPACE}" wait pod -l "batch.kubernetes.io/job-name=${job}" \
      --for=jsonpath='{.status.phase}'=Running --timeout=180s
  done
}

set_mode() {
  local patch
  case "$1" in
  kai) patch='{"spec":{"admissionChecksStrategy":{"admissionChecks":[{"name":"kai"}]}}}' ;;
  baseline) patch='{"spec":{"admissionChecksStrategy":null}}' ;;
  *)
    echo "mode must be kai or baseline" >&2
    exit 1
    ;;
  esac
  for worker in "${WORKER_LIST[@]}"; do
    kc "${worker}" patch clusterqueue cluster-queue --type merge -p "${patch}"
  done
  log "Workers now run in $1 mode"
}

current_mode() {
  kc "${WORKER_LIST[0]}" get clusterqueue cluster-queue \
    -o jsonpath='{.spec.admissionChecksStrategy.admissionChecks[*].name}' | grep -q kai && echo kai || echo baseline
}

reset() {
  log "Deleting demo jobs"
  kc "${MANAGER}" -n "${NAMESPACE}" delete jobs -l kai-kueue-demo=true --wait=true
  for worker in "${WORKER_LIST[@]}"; do
    kc "${worker}" -n "${NAMESPACE}" delete jobs -l kai-kueue-demo=true --wait=true
  done
  for worker in "${WORKER_LIST[@]}"; do
    kc "${worker}" -n "${NAMESPACE}" wait pod -l kai.scheduler/queue="${KAI_QUEUE}" --for=delete --timeout=120s 2>/dev/null || true
    kc "${worker}" -n "${NAMESPACE}" delete events --field-selector reason=Evict 2>/dev/null || true
  done
}

# Workloads of the jobs submitted through Kueue are named job-<job name>-<hash>.
demo_workloads() {
  kc "$1" -n "${NAMESPACE}" get workloads -o custom-columns="$2" | awk 'NR == 1 || $1 ~ /^job-train-/'
}

status() {
  log "${MANAGER}: workloads (mode: $(current_mode))"
  demo_workloads "${MANAGER}" 'NAME:.metadata.name,ADMITTED:.status.conditions[?(@.type=="Admitted")].status,WORKER:.status.clusterName'
  for worker in "${WORKER_LIST[@]}"; do
    log "${worker}: workloads"
    demo_workloads "${worker}" 'NAME:.metadata.name,ADMITTED:.status.conditions[?(@.type=="Admitted")].status,KAI:.status.admissionChecks[?(@.name=="kai")].state,MESSAGE:.status.admissionChecks[?(@.name=="kai")].message'
    log "${worker}: demo pods"
    kc "${worker}" -n "${NAMESPACE}" get pods -l kai.scheduler/queue="${KAI_QUEUE}" --sort-by=.metadata.creationTimestamp \
      -o custom-columns='POD:.metadata.name,PHASE:.status.phase,NODE:.spec.nodeName,PRIORITY:.spec.priorityClassName'
    log "${worker}: evictions"
    kc "${worker}" -n "${NAMESPACE}" get events --field-selector reason=Evict \
      -o custom-columns='TIME:.lastTimestamp,PODGROUP:.involvedObject.name,MESSAGE:.message' 2>/dev/null || true
  done
}

# Maps a MultiKueue cluster name (such as multikueue-test-worker0) to the worker whose name it ends with.
worker_of() {
  for worker in "${WORKER_LIST[@]}"; do
    [[ "$1" == *"${worker}" ]] && echo "${worker}" && return
  done
  return 0
}

watch_job() {
  local job=$1
  log "Watching ${job} for ${WAIT}s"
  for _ in $(seq 1 $((WAIT / 5))); do
    local cluster worker phase
    cluster=$(kc "${MANAGER}" -n "${NAMESPACE}" get workloads \
      -o jsonpath="{.items[?(@.metadata.ownerReferences[0].name==\"${job}\")].status.clusterName}" 2>/dev/null || true)
    worker=$(worker_of "${cluster}")
    if [[ -n "${worker}" ]]; then
      phase=$(kc "${worker}" -n "${NAMESPACE}" get pods -l "batch.kubernetes.io/job-name=${job}" \
        -o jsonpath='{.items[*].status.phase}' 2>/dev/null || true)
      echo "$(date +%T) ${job} dispatched to ${worker}, pods: ${phase:-none}"
      [[ "${phase}" == Running* ]] && break
    else
      echo "$(date +%T) ${job} not admitted yet"
    fi
    sleep 5
  done
  status
}

require_two_workers() {
  [[ ${#WORKER_LIST[@]} -ge 2 ]] || { echo "$1 needs two workers" >&2; exit 1; }
}

fragmentation() {
  require_two_workers fragmentation
  local w1=${WORKER_LIST[0]} w2=${WORKER_LIST[1]} i=0
  reset
  log "${w1}: ${HALF} GPUs busy on every node; ${w2}: every node busy except the last"
  local fillers1=() fillers2=() nodes2
  for node in $(gpu_nodes "${w1}"); do
    submit_job "${w1}" "filler-${i}" "${HIGH}" "${HALF}" 3600 "" "${node}"
    fillers1+=("filler-${i}")
    i=$((i + 1))
  done
  i=0
  nodes2=$(gpu_nodes "${w2}")
  for node in $(echo "${nodes2}" | sed '$d'); do
    submit_job "${w2}" "filler-${i}" "${HIGH}" "${GPUS_PER_NODE}" 3600 "" "${node}"
    fillers2+=("filler-${i}")
    i=$((i + 1))
  done
  wait_running "${w1}" "${fillers1[@]}"
  wait_running "${w2}" "${fillers2[@]}"
  log "Submitting a ${GPUS_PER_NODE}-GPU single-pod job to ${MANAGER}"
  submit_job "${MANAGER}" train "${MEDIUM}" "${GPUS_PER_NODE}" 3600 kueue
  watch_job train
}

eviction() {
  require_two_workers eviction
  local w1=${WORKER_LIST[0]} w2=${WORKER_LIST[1]} i=0
  reset
  log "${w1}: every node full of ${LOW} jobs; ${w2}: every node full of ${HIGH} jobs, the last freeing up after ${FREE_AFTER} seconds"
  local fillers1=() fillers2=() nodes2 last
  for node in $(gpu_nodes "${w1}"); do
    submit_job "${w1}" "low-${i}" "${LOW}" "${GPUS_PER_NODE}" 3600 "" "${node}"
    fillers1+=("low-${i}")
    i=$((i + 1))
  done
  i=0
  nodes2=$(gpu_nodes "${w2}")
  last=$(echo "${nodes2}" | tail -1)
  for node in ${nodes2}; do
    local name="busy-${i}"
    [[ "${node}" == "${last}" ]] && name=finishing
    submit_job "${w2}" "${name}" "${HIGH}" "${GPUS_PER_NODE}" 3600 "" "${node}"
    fillers2+=("${name}")
    i=$((i + 1))
  done
  wait_running "${w1}" "${fillers1[@]}"
  wait_running "${w2}" "${fillers2[@]}"
  if [[ "${FREE_AFTER}" != "never" ]]; then
    (sleep "${FREE_AFTER}" && kc "${w2}" -n "${NAMESPACE}" delete job finishing --wait=false >/dev/null &&
      echo "$(date +%T) deleted ${w2}/finishing") &
  fi
  log "Submitting a ${GPUS_PER_NODE}-GPU ${MEDIUM} job to ${MANAGER}"
  submit_job "${MANAGER}" train "${MEDIUM}" "${GPUS_PER_NODE}" 3600 kueue
  watch_job train
  wait
}

case "$1" in
mode) set_mode "$2" ;;
fragmentation) fragmentation ;;
eviction) eviction ;;
status) status ;;
reset) reset ;;
*)
  sed -n '5,22p' "$0" | sed 's/^# \{0,1\}//'
  exit 1
  ;;
esac
