// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package cache

import (
	"context"
	"fmt"
	"maps"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

// +kubebuilder:rbac:groups="scheduling.run.ai",resources=pipelinerequests,verbs=get;list;watch;create;update;delete

func (sc *SchedulerCache) snapshotPipelineRequests() (map[common_info.PodID]*schedulingv1alpha2.PipelineRequest, error) {
	selector, err := sc.schedulingNodePoolParams.GetLabelSelector()
	if err != nil {
		return nil, fmt.Errorf("error getting pipeline requests selector: %w", err)
	}
	requests, err := sc.kubeAiSchedulerInformerFactory.Scheduling().V1alpha2().PipelineRequests().Lister().List(selector)
	if err != nil {
		return nil, fmt.Errorf("error listing pipeline requests: %w", err)
	}
	result := make(map[common_info.PodID]*schedulingv1alpha2.PipelineRequest, len(requests))
	for _, request := range requests {
		result[common_info.PodID(request.Spec.PodUID)] = request
	}
	return result, nil
}

// SavePipelineRequest saves the placement of a pod, replacing the one saved before.
func (sc *SchedulerCache) SavePipelineRequest(
	task *pod_info.PodInfo, spec schedulingv1alpha2.PipelineRequestSpec,
) (*schedulingv1alpha2.PipelineRequest, error) {
	labels := map[string]string{"selected-node": spec.SelectedNode}
	maps.Copy(labels, sc.schedulingNodePoolParams.GetLabels())
	request := &schedulingv1alpha2.PipelineRequest{
		ObjectMeta: metav1.ObjectMeta{
			Name:      task.Name,
			Namespace: task.Namespace,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "v1",
				Kind:       "Pod",
				Name:       task.Name,
				UID:        task.Pod.UID,
			}},
			Labels: labels,
		},
		Spec: spec,
	}

	client := sc.kubeAiSchedulerClient.SchedulingV1alpha2().PipelineRequests(task.Namespace)
	saved, err := client.Create(context.TODO(), request, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		// The pod moved, or an earlier pod with this name left a request that is not garbage collected yet.
		existing, getErr := client.Get(context.TODO(), request.Name, metav1.GetOptions{})
		if getErr != nil {
			return nil, getErr
		}
		request.ResourceVersion = existing.ResourceVersion
		saved, err = client.Update(context.TODO(), request, metav1.UpdateOptions{})
	}
	if err != nil {
		return nil, err
	}

	// Expose the request to the next snapshot before the informer watch catches up.
	if err := sc.kubeAiSchedulerInformerFactory.Scheduling().V1alpha2().PipelineRequests().Informer().GetStore().Add(
		saved.DeepCopy(),
	); err != nil {
		log.InfraLogger.Warningf("Failed to add PipelineRequest <%s/%s> to informer store: %v",
			saved.Namespace, saved.Name, err)
	}
	return saved, nil
}

func (sc *SchedulerCache) DeletePipelineRequest(request *schedulingv1alpha2.PipelineRequest) error {
	err := sc.kubeAiSchedulerClient.SchedulingV1alpha2().PipelineRequests(request.Namespace).Delete(
		context.TODO(), request.Name, metav1.DeleteOptions{Preconditions: metav1.NewUIDPreconditions(string(request.UID))})
	if err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if err := sc.kubeAiSchedulerInformerFactory.Scheduling().V1alpha2().PipelineRequests().Informer().GetStore().Delete(
		request,
	); err != nil {
		log.InfraLogger.Warningf("Failed to delete PipelineRequest <%s/%s> from informer store: %v",
			request.Namespace, request.Name, err)
	}
	return nil
}
