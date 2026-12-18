// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podgroup

import (
	"k8s.io/apimachinery/pkg/api/equality"

	enginev2alpha2 "github.com/kai-scheduler/KAI-scheduler/pkg/apis/scheduling/v2alpha2"
)

func podGroupsEqual(oldPodGroup, newPodGroup *enginev2alpha2.PodGroup) bool {
	// The API omits empty subGroups. Treat nil and empty slices as equal so
	// sibling pods do not race to rewrite the same PodGroup before joining it.
	return equality.Semantic.DeepEqual(oldPodGroup.Spec, newPodGroup.Spec) &&
		equality.Semantic.DeepEqual(oldPodGroup.OwnerReferences, newPodGroup.OwnerReferences) &&
		mapsEqualBySourceKeys(newPodGroup.Labels, oldPodGroup.Labels) &&
		mapsEqualBySourceKeys(newPodGroup.Annotations, oldPodGroup.Annotations)
}

func mapsEqualBySourceKeys(source, target map[string]string) bool {
	for key, sourceValue := range source {
		if targetValue, exists := target[key]; !exists || targetValue != sourceValue {
			return false
		}
	}
	return true
}

func updatePodGroup(oldPodGroup, newPodGroup *enginev2alpha2.PodGroup) {
	oldPodGroup.Annotations = copyStringMap(newPodGroup.Annotations, oldPodGroup.Annotations)
	oldPodGroup.Labels = copyStringMap(newPodGroup.Labels, oldPodGroup.Labels)
	oldPodGroup.Spec = newPodGroup.Spec
	oldPodGroup.OwnerReferences = newPodGroup.OwnerReferences
}

func copyStringMap(source map[string]string, target map[string]string) map[string]string {
	if source != nil && target == nil {
		target = map[string]string{}
	}
	for k, v := range source {
		target[k] = v
	}
	return target
}
