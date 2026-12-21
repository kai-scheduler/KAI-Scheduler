// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package shadow

import (
	"sync"

	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info/data_lister"
	commonconstants "github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// overlayLister adds projected PodGroups and pods to what the cluster listers return,
// so a snapshot treats projected jobs exactly like real pending ones.
type overlayLister struct {
	data_lister.DataLister

	mu          sync.RWMutex
	podGroups   []*v2alpha2.PodGroup
	pods        []*v1.Pod
	podsByGroup map[string][]any
}

func newOverlayLister(inner data_lister.DataLister) *overlayLister {
	return &overlayLister{DataLister: inner}
}

func (o *overlayLister) set(podGroups []*v2alpha2.PodGroup, pods []*v1.Pod) {
	podsByGroup := map[string][]any{}
	for _, pod := range pods {
		for _, podGroup := range podGroups {
			if podGroup.Namespace == pod.Namespace && podGroup.Name == pod.Annotations[commonconstants.PodGroupAnnotationForPod] {
				key := string(common_info.NewPodGroupID(podGroup.Namespace, podGroup.Name))
				podsByGroup[key] = append(podsByGroup[key], pod)
			}
		}
	}

	o.mu.Lock()
	defer o.mu.Unlock()
	o.podGroups = podGroups
	o.pods = pods
	o.podsByGroup = podsByGroup
}

func (o *overlayLister) clear() {
	o.set(nil, nil)
}

func (o *overlayLister) ListPods() ([]*v1.Pod, error) {
	pods, err := o.DataLister.ListPods()
	if err != nil {
		return nil, err
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	return append(pods, o.pods...), nil
}

func (o *overlayLister) ListPodGroups() ([]*v2alpha2.PodGroup, error) {
	podGroups, err := o.DataLister.ListPodGroups()
	if err != nil {
		return nil, err
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	return append(podGroups, o.podGroups...), nil
}

func (o *overlayLister) ListPodByIndex(index, value string) ([]any, error) {
	pods, err := o.DataLister.ListPodByIndex(index, value)
	if err != nil || index != cluster_info.PodByPodGroupIndexerName {
		return pods, err
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	return append(pods, o.podsByGroup[value]...), nil
}
