// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package render builds core requests from a workload description, for frontends whose workloads
// don't exist as pods and PodGroups in the cluster yet.
package render

import (
	"fmt"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/placementadvisor/core"
	commonconstants "github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// namePrefix keeps rendered PodGroups and pods apart from real objects of the same name.
const namePrefix = "advisor-"

// PodSet is a group of identical pods the workload is expected to create.
type PodSet struct {
	Name     string
	Count    int32
	Template v1.PodTemplateSpec
}

// Job describes the PodGroup and pods a workload is expected to create.
type Job struct {
	Namespace         string
	Name              string
	UID               types.UID
	Queue             string
	PriorityClassName string
	Preemptibility    v2alpha2.Preemptibility
	MinMember         int32
	// PreemptionDelay is anchored on CreationTimestamp, as for a real PodGroup.
	PreemptionDelay   *metav1.Duration
	CreationTimestamp metav1.Time
	NodePoolLabels    map[string]string
	PodSets           []PodSet
}

// Request renders the job into a core request whose pods are owned by schedulerName.
func (j *Job) Request(id, schedulerName string) core.Request {
	podGroupName := namePrefix + j.Name
	minMember := max(j.MinMember, 1)
	podGroup := &v2alpha2.PodGroup{
		ObjectMeta: metav1.ObjectMeta{
			Name:              podGroupName,
			Namespace:         j.Namespace,
			UID:               types.UID(fmt.Sprintf("%s-podgroup", j.UID)),
			CreationTimestamp: j.CreationTimestamp,
			Labels:            copyMap(j.NodePoolLabels),
		},
		Spec: v2alpha2.PodGroupSpec{
			MinMember:         &minMember,
			Queue:             j.Queue,
			PriorityClassName: j.PriorityClassName,
			Preemptibility:    j.Preemptibility,
			PreemptionDelay:   j.PreemptionDelay,
		},
	}

	var pods []*v1.Pod
	for _, podSet := range j.PodSets {
		for i := range podSet.Count {
			pods = append(pods, j.renderPod(podGroupName, podSet, i, schedulerName))
		}
	}
	return core.Request{ID: id, PodGroup: podGroup, Pods: pods}
}

func (j *Job) renderPod(podGroupName string, podSet PodSet, index int32, schedulerName string) *v1.Pod {
	template := podSet.Template.DeepCopy()
	annotations := copyMap(template.Annotations)
	annotations[commonconstants.PodGroupAnnotationForPod] = podGroupName
	labels := copyMap(template.Labels)
	for key, value := range j.NodePoolLabels {
		labels[key] = value
	}

	pod := &v1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              fmt.Sprintf("%s-%s-%d", podGroupName, podSet.Name, index),
			Namespace:         j.Namespace,
			UID:               types.UID(fmt.Sprintf("%s-%s-%d", j.UID, podSet.Name, index)),
			CreationTimestamp: j.CreationTimestamp,
			Labels:            labels,
			Annotations:       annotations,
		},
		Spec:   template.Spec,
		Status: v1.PodStatus{Phase: v1.PodPending},
	}
	pod.Spec.SchedulerName = schedulerName
	pod.Spec.NodeName = ""
	defaultRequestsToLimits(&pod.Spec)
	return pod
}

// defaultRequestsToLimits sets each missing container request to its limit, as the API server does when it creates a pod.
func defaultRequestsToLimits(spec *v1.PodSpec) {
	for _, containers := range [][]v1.Container{spec.InitContainers, spec.Containers} {
		for i := range containers {
			resources := &containers[i].Resources
			for name, limit := range resources.Limits {
				if _, found := resources.Requests[name]; found {
					continue
				}
				if resources.Requests == nil {
					resources.Requests = v1.ResourceList{}
				}
				resources.Requests[name] = limit.DeepCopy()
			}
		}
	}
}

func copyMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}
