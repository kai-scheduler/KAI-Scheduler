/*
Copyright 2017 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package cache

import (
	"time"

	v1 "k8s.io/api/core/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	ksf "k8s.io/kube-scheduler/framework"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info/data_lister"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

// NUMAPrediction carries the durable placement recorded on a BindRequest.
type NUMAPrediction struct {
	Zones        []schedulingv1alpha2.NUMAZonePlacement
	MemoryGroups []schedulingv1alpha2.NUMAMemoryGroupPlacement
}

type Cache interface {
	Run(stopCh <-chan struct{})
	Snapshot() (*api.ClusterInfo, error)
	WaitForCacheSync(stopCh <-chan struct{})
	Bind(podInfo *pod_info.PodInfo, hostname string, bindRequestAnnotations map[string]string, numa NUMAPrediction) error
	Evict(ssnPod *v1.Pod, job *podgroup_info.PodGroupInfo, evictionMetadata eviction_info.EvictionMetadata, message string) error
	RecordPodGroupEvictionEvent(job *podgroup_info.PodGroupInfo, action string)
	RecordJobStatusEvent(
		job *podgroup_info.PodGroupInfo,
		resolveDetailedFitErrors func(
			*podgroup_info.PodGroupInfo,
			*pod_info.PodInfo,
		) ([]*common_info.TasksFitError, error),
	) error
	TaskPipelined(task *pod_info.PodInfo, message string)
	// RecordFailedSearch makes action skip job and the jobs of its search shape, after a scenario search for
	// it found no solution, for a backoff starting at minBackoff and doubling with each failed search, up to
	// maxBackoff.
	RecordFailedSearch(action string, job *podgroup_info.PodGroupInfo, minBackoff, maxBackoff time.Duration)
	// ClearFailedSearch ends the backoff of job's search shape for action.
	ClearFailedSearch(action string, job *podgroup_info.PodGroupInfo)
	KubeClient() kubernetes.Interface
	KubeInformerFactory() informers.SharedInformerFactory
	SnapshotSharedLister() ksf.NodeInfoLister
	InternalK8sPlugins() *k8splugins.K8sPlugins
	WaitForWorkers(stopCh <-chan struct{})
	GetDataLister() data_lister.DataLister
}
