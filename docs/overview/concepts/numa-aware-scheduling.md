# NUMA-Aware Scheduling

Some workloads run best when their CPUs, memory, GPUs, NICs, and other devices are close to one another on a node. A node can be divided into NUMA zones. A NUMA zone is a group of CPU cores, memory, and devices that sit close together. A pod usually performs best when everything it uses comes from the same zone.

KAI's NUMA plugin helps schedule workloads whose CPU, memory, GPUs, NICs, or other devices must be close to one another on a NUMA node. It reads per-node [`NodeResourceTopology`](https://github.com/k8stopologyawareschedwg/noderesourcetopology-api) (NRT) objects and predicts the kubelet Topology Manager's admission decision. The kubelet remains the authority for the final allocation.

The NUMA plugin is turned off by default, and an administrator turns it on in each scheduling shard that needs it.

## Why NUMA Matters

For distributed training, strict locality between GPU, CPU, and NIC makes a difference to throughput. Take a training pod that asks for one whole GPU, a block of CPUs, memory, and an RDMA NIC. It performs best when all four sit in the same NUMA zone. If the scheduler puts it on a node where the free GPU is in a different zone from the free CPUs, the pod still runs, but it runs slower, or the kubelet rejects it, depending on how the node is configured.

## Who Decides, the Kubelet and the Scheduler

The decision about NUMA alignment is made twice, and the two decisions are not made by the same component.

- **The kubelet decides at admission.** After the scheduler has chosen a node, the Topology Manager of the kubelet on that node decides how to allocate the CPUs, memory, and devices of the pod, according to its policy. With some policies it rejects a pod that cannot be aligned. The pod then fails with a `TopologyAffinityError` and returns to `Pending`.
- **The scheduler predicts.** The scheduler cannot enforce alignment, but it can predict what the kubelet will decide, and it avoids nodes where the kubelet is expected to reject the pod. Without this, the scheduler could keep choosing the same unsuitable node and waste scheduling cycles.

To predict, the scheduler reads one `NodeResourceTopology` (NRT) object for each node. An NRT object lists the NUMA zones of the node and the resources that are available in each zone. It is published by an exporter that runs on the node, either the Node Feature Discovery (NFD) topology updater or the Resource Topology Exporter.

## Scheduler Behavior by Kubelet Policy

The kubelet Topology Manager has a policy, and the scheduler follows it. The policy is a setting of the kubelet on each node.

| Kubelet policy | KAI behavior | Result for workloads |
| --- | --- | --- |
| `best-effort` | Doesn't filter a node solely for NUMA feasibility. KAI scores candidates higher when it predicts the workload will span fewer NUMA zones. | The kubelet always admits the pod. KAI prefers locality but a workload may still receive a sub-optimal NUMA allocation. |
| `restricted` | Filters out nodes that cannot satisfy the kubelet's preferred minimal NUMA span for all relevant resources. It can select multiple NUMA zones when that is the minimal valid placement. | Avoids bindings that the kubelet is expected to reject while permitting correctly aligned multi-NUMA workloads, such as large training pods. |
| `single-numa-node` | Filters out nodes unless every NUMA-relevant request fits within one NUMA zone. | Keeps the workload's relevant CPU, memory, and devices on one NUMA node; a pod that only fits across zones remains pending. |

### Visual Examples

Each diagram uses a Guaranteed pod; its requested CPU, memory, and GPU resources are stated above the example. Each box shows the resources available in one NUMA zone; `✓` means KAI keeps the node eligible and `✗` means KAI filters it out.

#### `best-effort`: prefer a local placement, but admit either node

```mermaid
flowchart LR
    P["Pod<br/>4 CPU · 16 GiB · 1 GPU"]

    subgraph A["Candidate A: local"]
        A0["NUMA 0<br/>4 CPU · 16 GiB · 1 GPU"]
        AOK["1 zone<br/>Preferred ✓"]
        A0 --> AOK
    end

    subgraph B["Candidate B: split"]
        B0["NUMA 0<br/>0 CPU · 0 GiB · 1 GPU"]
        B1["NUMA 1<br/>4 CPU · 16 GiB · 0 GPU"]
        BOK["2 zones<br/>Eligible ✓"]
        B0 --> BOK
        B1 --> BOK
    end

    P -->|"all resources"| A0
    P -->|"GPU"| B0
    P -->|"CPU + memory"| B1
```

KAI ranks Candidate A higher because it predicts a one-zone allocation. Candidate B remains eligible: if it is selected, the kubelet admits the pod even though its GPU is remote from its CPU and memory.

#### `restricted`: admit the smallest valid NUMA span

```mermaid
flowchart LR
    P["Pod<br/>6 CPU · 24 GiB · 1 GPU"]
    N0["NUMA 0<br/>4 CPU · 16 GiB · 1 GPU"]
    N1["NUMA 1<br/>4 CPU · 16 GiB · 0 GPU"]
    OK["2 zones: smallest valid span<br/>Node eligible ✓"]

    P -->|"4 CPU + 16 GiB + GPU"| N0
    P -->|"2 CPU + 8 GiB"| N1
    N0 --> OK
    N1 --> OK
```

This policy rejects candidates that cannot meet the kubelet's minimal NUMA span, but it does not require every workload to fit in one zone.

#### `single-numa-node`: require every relevant resource in one zone

```mermaid
flowchart LR
    P["Pod<br/>6 CPU · 24 GiB · 1 GPU"]
    N0["NUMA 0<br/>4 CPU · 16 GiB · 1 GPU"]
    N1["NUMA 1<br/>4 CPU · 16 GiB · 0 GPU"]
    NO["No NUMA zone fits every request<br/>Node filtered ✗"]
    Pending["Pod remains Pending"]

    P --> N0
    P --> N1
    N0 --> NO
    N1 --> NO
    NO --> Pending
```

For more information, check out the official docs on [topology-manager-policies](https://kubernetes.io/docs/tasks/administer-cluster/topology-manager/#topology-manager-policies).

## What Counts as NUMA-Relevant

A node is not filtered for NUMA when its policy is `none`, when it has no NRT data, or when the pod has no NUMA-relevant resources. For a given pod:

- **Devices with topology** are NUMA-relevant for every pod, whatever its quality of service (QoS) class. This needs a device plugin that publishes the device topology.
- **CPU, memory, and hugepages** are NUMA-relevant only for Guaranteed pods. The `static` CPU Manager policy additionally requires whole numbers of CPUs.

If a node publishes CPU or memory for each zone but the matching kubelet manager is not enabled, an administrator can tell the plugin to ignore that resource. Otherwise the scheduler can reject capacity that the kubelet would allow.

## Observed Placement

The kubelet makes the real allocation, and the scheduler needs to know what it was. When the NUMA plugin is turned on, the KAI operator deploys a NUMA placement exporter. The exporter reads the pod resources reported by the kubelet and records the NUMA placement that each pod actually got. KAI can then account for the placement the kubelet made, and not only the placement it predicted.

This matters for reclaim and preemption. If the exporter is disabled, KAI relies on predicted placement, and decisions about NUMA accounting, reclaim, and preemption can be inaccurate.

## Prediction Limits

The scheduler predicts a decision that the kubelet makes later, so it cannot promise the same result. Another scheduler, a bind that happens at the same time, or the order in which devices are allocated can change the available resources between the decision of KAI and the admission by the kubelet. The placement exporter narrows this gap, but it cannot remove every race.

What a wrong prediction costs depends on the policy:

- With `restricted` and `single-numa-node`, a wrong prediction can end in a kubelet rejection with a `TopologyAffinityError`. The pod may return to `Pending`, and it can stay pending if no candidate passes the later scheduling attempts.
- With `best-effort`, a wrong prediction never leaves a pod pending because of NUMA, as the kubelet admits the pod. The cost is possible poor locality, for example CPU, memory, and devices that span more NUMA zones than KAI predicted.

## Where to Go Next

- [Set Up NUMA-Aware Scheduling](../../administer/set-up-numa-aware-scheduling.md): how an administrator prepares the nodes and turns on the plugin.
- [Use NUMA-Aware Scheduling](../../user/use-numa-aware-scheduling.md): how a user asks for NUMA-aligned placement.
- [Troubleshoot NUMA-Aware Scheduling](../../troubleshooting/troubleshoot-numa-aware-scheduling.md): what to check when a pod stays pending or is rejected.
