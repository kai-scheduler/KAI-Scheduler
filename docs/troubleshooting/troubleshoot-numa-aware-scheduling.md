# Troubleshoot NUMA-Aware Scheduling

Fix problems with NUMA-aware scheduling. For how the scheduler predicts the decision of the kubelet, see [NUMA-Aware Scheduling](../overview/concepts/numa-aware-scheduling.md#prediction-limits).

## Prediction Limits

KAI attempts to predict a decision that the kubelet makes later, but it cannot guarantee an identical result: another scheduler, a concurrent bind, or device allocation order can change the resources available between KAI's decision and kubelet admission. The placement exporter narrows this gap by reporting observed placements, but it cannot remove every race.

## A Pod Is Rejected or Stays Pending

For `restricted` and `single-numa-node`, a prediction error can result in kubelet admission rejection (`TopologyAffinityError`). The pod may return to `Pending` and can remain pending when no candidate passes the subsequent scheduling attempts. Investigate the pod events, its NRT object, the kubelet topology configuration, and placement-exporter health.

## Poor Locality with best-effort

For `best-effort`, NUMA prediction errors do not cause a topology admission rejection or leave a pod pending because of NUMA: the kubelet admits the pod. The trade-off is possible sub-optimal locality, such as CPU, memory, and devices spanning more NUMA nodes than KAI predicted.

## The Scheduler Rejects Capacity the Kubelet Would Allow

If CPU or memory is reported for each zone but the matching kubelet manager is not enabled, see [Ignore Resources the Kubelet Does Not Align](../administer/set-up-numa-aware-scheduling.md#ignore-resources-the-kubelet-does-not-align).
