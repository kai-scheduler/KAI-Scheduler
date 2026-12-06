# Use NUMA-Aware Scheduling

Ask for NUMA-aligned placement. For how NUMA-aware scheduling works, see [NUMA-Aware Scheduling](../overview/concepts/numa-aware-scheduling.md).

## Before You Begin

NUMA-aware scheduling is set up on the cluster. See [Set Up NUMA-Aware Scheduling](../administer/set-up-numa-aware-scheduling.md).

## Which Requests Are Aligned

Nodes with `none`, missing NRT data, or no NUMA-relevant resources are not NUMA-filtered. For a workload, devices with topology are NUMA-relevant at any QoS class. CPU, memory, and hugepages are NUMA-relevant only for Guaranteed pods.

> [!NOTE]
> CPU and memory locality applies to Guaranteed pods. CPU Manager `static` additionally requires integer CPU requests. Device locality depends on the device plugin publishing NUMA topology.

## Request NUMA-Aligned Placement

> [!NOTE]
> TBD. The existing NUMA page has no manifest example for a user. An example pod that asks for CPU, memory, and a GPU needs to be written and tested on a NUMA node.
