// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"sync"

	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
)

type placementRecord struct {
	job common_info.PodGroupID
	pod string
}

// recordingCache is a scheduler cache whose cycle writes are recorded instead of sent to the cluster.
// Reads, including snapshots, go to the wrapped cache.
type recordingCache struct {
	cache.Cache

	mu sync.Mutex
	// placements are the binds and pipelined placements of the cycle.
	placements []placementRecord
	// preemptors are the PodGroups the cycle evicted other pods for.
	preemptors []string
}

func (c *recordingCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.placements, c.preemptors = nil, nil
}

func (c *recordingCache) Bind(podInfo *pod_info.PodInfo, _ string, _ map[string]string, _ cache.NUMAPrediction) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.placements = append(c.placements, placementRecord{job: podInfo.Job, pod: podKey(podInfo.Namespace, podInfo.Name)})
	return nil
}

func (c *recordingCache) TaskPipelined(task *pod_info.PodInfo, _ string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.placements = append(c.placements, placementRecord{job: task.Job, pod: podKey(task.Namespace, task.Name)})
}

func (c *recordingCache) Evict(_ *v1.Pod, _ *podgroup_info.PodGroupInfo, metadata eviction_info.EvictionMetadata, _ string) error {
	if metadata.Preemptor == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.preemptors = append(c.preemptors, metadata.Preemptor.String())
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
