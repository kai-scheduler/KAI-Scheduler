// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package evictor

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal"
)

type defaultEvictor struct {
	kubeClient               kubernetes.Interface
	shouldUpdatePodCondition bool
}

func New(kubeClient kubernetes.Interface, updatePodCondition bool) *defaultEvictor {
	return &defaultEvictor{
		kubeClient:               kubeClient,
		shouldUpdatePodCondition: updatePodCondition,
	}
}

// +kubebuilder:rbac:groups="",resources=pods,verbs=delete

func (de *defaultEvictor) Evict(pod *v1.Pod, message string) error {
	if pod.UID == "" {
		return fmt.Errorf("cannot evict pod %s/%s without a UID", pod.Namespace, pod.Name)
	}

	if de.shouldUpdatePodCondition {
		if err := de.updatePodCondition(pod, message); err != nil {
			return err
		}
	}

	return de.kubeClient.CoreV1().Pods(pod.Namespace).Delete(context.Background(), pod.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &pod.UID},
	})
}

func (de *defaultEvictor) updatePodCondition(pod *v1.Pod, message string) error {
	condition := &v1.PodCondition{
		Type:    v1.DisruptionTarget,
		Status:  v1.ConditionTrue,
		Reason:  v1.PodReasonPreemptionByScheduler,
		Message: message,
	}

	// UpdatePodCondition must not mutate the informer's copy.
	status := v1.PodStatus{Conditions: slices.Clone(pod.Status.Conditions)}
	if !k8s_internal.UpdatePodCondition(&status, condition) {
		return nil
	}

	patchData, err := json.Marshal(map[string]any{
		"metadata": map[string]types.UID{"uid": pod.UID},
		"status":   v1.PodStatus{Conditions: []v1.PodCondition{*condition}},
	})
	if err != nil {
		return err
	}

	_, err = de.kubeClient.CoreV1().Pods(pod.Namespace).Patch(
		context.Background(), pod.Name, types.StrategicMergePatchType, patchData, metav1.PatchOptions{}, "status",
	)
	return err
}
