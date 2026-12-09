# Run Elastic Workloads

Run workloads that scale between a minimum and a maximum. For how elasticity works, see [Gang Scheduling and Elasticity](../overview/concepts/gang-scheduling-and-elasticity.md#elastic-workloads).

## Before You Begin

This requires the [training-operator](https://github.com/kubeflow/trainer) to be installed in the cluster.

## Elastic Pytorch

To submit an elastic pytorch job, run this command:
```
kubectl apply -f example/pytorch-elastic.yaml
```
It will create a PytorchJob with a minimum of 1 worker, and will be able to start running as soon as there are enough resource in the cluster for the one pod.
And, if additional resources are available, the workload will be able to add 2 additional workers.
If resources are requested by more prioritized workload, KAI Scheduler will be able to evict only part of its pods and the workload will continue running.

## Semi-Preemptible Workloads

Semi-preemptible workloads are described in [Priority and Preemption](../overview/concepts/priority-and-preemption.md#semi-preemptible-workloads). To turn them on, see [Set Priority and Preemption](../user/set-priority-and-preemption.md#set-up-semi-preemptible-workloads).
