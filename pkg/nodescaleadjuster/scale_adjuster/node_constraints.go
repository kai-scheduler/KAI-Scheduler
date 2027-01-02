// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale_adjuster

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/nodescaleadjuster/consts"
)

// nodeConstraints holds the parts of a pod spec that limit which nodes it can run on.
// Fields are exported because equality.Semantic.DeepEqual panics on unexported ones.
type nodeConstraints struct {
	NodeSelector         map[string]string
	RequiredNodeAffinity *corev1.NodeSelector
	Tolerations          []corev1.Toleration
}

// podGroup holds unschedulable pods with the same node constraints and the scaling pods created for them.
type podGroup struct {
	constraints       nodeConstraints
	unschedulablePods []*corev1.Pod
	scalingPods       []*corev1.Pod
}

func getNodeConstraints(pod *corev1.Pod) nodeConstraints {
	constraints := nodeConstraints{
		NodeSelector: pod.Spec.NodeSelector,
		Tolerations:  pod.Spec.Tolerations,
	}
	if pod.Spec.Affinity != nil && pod.Spec.Affinity.NodeAffinity != nil {
		constraints.RequiredNodeAffinity =
			pod.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution
	}
	return constraints
}

// groupByNodeConstraints keeps the order in which the constraints first appear in unschedulablePods.
func groupByNodeConstraints(unschedulablePods, scalingPods []*corev1.Pod) []*podGroup {
	var groups []*podGroup
	findGroup := func(constraints nodeConstraints) *podGroup {
		for _, group := range groups {
			if equality.Semantic.DeepEqual(group.constraints, constraints) {
				return group
			}
		}
		return nil
	}

	groupByPod := map[types.NamespacedName]*podGroup{}
	for _, pod := range unschedulablePods {
		constraints := getNodeConstraints(pod)
		group := findGroup(constraints)
		if group == nil {
			group = &podGroup{constraints: constraints}
			groups = append(groups, group)
		}
		group.unschedulablePods = append(group.unschedulablePods, pod)
		groupByPod[types.NamespacedName{Namespace: pod.Namespace, Name: pod.Name}] = group
	}

	for _, scalingPod := range scalingPods {
		// Admission plugins can change the spec of a scaling pod (ExtendedResourceToleration adds a GPU
		// toleration, for example), so the constraints of the pod it was created for are more reliable.
		group := groupByPod[types.NamespacedName{
			Namespace: scalingPod.Labels[consts.SharedGpuPodNamespace],
			Name:      scalingPod.Labels[consts.SharedGpuPodName],
		}]
		if group == nil {
			group = findGroup(getNodeConstraints(scalingPod))
		}
		if group != nil {
			group.scalingPods = append(group.scalingPods, scalingPod)
		}
	}
	return groups
}
