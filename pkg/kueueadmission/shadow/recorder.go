// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package shadow

import (
	"sync"

	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
)

const gpuResourceName v1.ResourceName = "nvidia.com/gpu"

type placementRecord struct {
	job  common_info.PodGroupID
	pod  string
	node string
}

type evictionRecord struct {
	victim    Victim
	victimPod string
	preemptor string
}

// recordingCache is a scheduler cache whose session writes are recorded instead of sent to the cluster.
// Reads, including snapshots, go to the wrapped cache.
type recordingCache struct {
	cache.Cache

	mu        sync.Mutex
	binds     []placementRecord
	pipelined []placementRecord
	evictions []evictionRecord
}

func (c *recordingCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.binds, c.pipelined, c.evictions = nil, nil, nil
}

func (c *recordingCache) Bind(podInfo *pod_info.PodInfo, hostname string, _ map[string]string, _ cache.NUMAPrediction) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.binds = append(c.binds, placementRecord{job: podInfo.Job, pod: podKey(podInfo.Namespace, podInfo.Name), node: hostname})
	return nil
}

func (c *recordingCache) TaskPipelined(task *pod_info.PodInfo, _ string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pipelined = append(c.pipelined, placementRecord{job: task.Job, pod: podKey(task.Namespace, task.Name), node: task.NodeName})
}

func (c *recordingCache) Evict(
	pod *v1.Pod, job *podgroup_info.PodGroupInfo, metadata eviction_info.EvictionMetadata, _ string,
) error {
	record := evictionRecord{
		victimPod: podKey(pod.Namespace, pod.Name),
		victim: Victim{
			Namespace: pod.Namespace,
			PodGroup:  job.Name,
			Pod:       pod.Name,
			Node:      pod.Spec.NodeName,
			Action:    metadata.Action,
			Priority:  job.Priority,
			GPUs:      podGPUs(pod),
		},
	}
	if metadata.Preemptor != nil {
		record.preemptor = metadata.Preemptor.String()
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.evictions = append(c.evictions, record)
	return nil
}

func (c *recordingCache) RecordJobStatusEvent(
	*podgroup_info.PodGroupInfo,
	func(*podgroup_info.PodGroupInfo, *pod_info.PodInfo) ([]*common_info.TasksFitError, error),
) error {
	return nil
}

func (c *recordingCache) RecordPodGroupEvictionEvent(*podgroup_info.PodGroupInfo, string) {}

func podKey(namespace, name string) string {
	return namespace + "/" + name
}

func podGPUs(pod *v1.Pod) int64 {
	var gpus int64
	for _, container := range pod.Spec.Containers {
		if quantity, found := container.Resources.Limits[gpuResourceName]; found {
			gpus += quantity.Value()
		}
	}
	return gpus
}
