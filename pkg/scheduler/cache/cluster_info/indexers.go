// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package cluster_info

import (
	v1 "k8s.io/api/core/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	commonconstants "github.com/kai-scheduler/api/constants"
)

const (
	podByPodGroupIndexerName = "podByPodGroupIndexer"

	// PodByPodGroupIndexerName is the DataLister.ListPodByIndex index that maps a PodGroup ID to its pods.
	PodByPodGroupIndexerName = podByPodGroupIndexerName
)

func podByPodGroupIndexer(obj interface{}) ([]string, error) {
	pod, ok := obj.(*v1.Pod)
	if !ok {
		log.InfraLogger.V(2).Warnf("error converting object to pod: \n%+v", obj)
		return []string{""}, nil
	}

	podGroup := pod.Annotations[commonconstants.PodGroupAnnotationForPod]
	if podGroup == "" {
		return []string{""}, nil
	}
	return []string{string(common_info.NewPodGroupID(pod.Namespace, podGroup))}, nil
}
