// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package podgrouper

import (
	"context"
	"fmt"
	"strings"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgroup"
	pluginshub "github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgrouper/hub"
	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgrouper/plugins/grouper"
)

type Interface interface {
	// GetPodOwners returns all the owners of a pod, the top owner returned also as Unstructured
	GetPodOwners(ctx context.Context, pod *v1.Pod) (*unstructured.Unstructured, []*metav1.PartialObjectMetadata, error)
	GetPGMetadata(ctx context.Context, pod *v1.Pod, topOwner *unstructured.Unstructured, allOwners []*metav1.PartialObjectMetadata) (*podgroup.Metadata, error)
	// GetPluginName returns the name of the grouper plugin that handles the given top owner
	GetPluginName(topOwner *unstructured.Unstructured) string
}

type podGrouper struct {
	client     client.Client
	pluginsHub pluginshub.PluginsHub

	// For runtime client with cache enabled, GET/LIST calls create an informer/watch for the specified object.
	// Unfortunetly, this is true even if the GET call fails with an RBAC error. The created listener will panic and the reconciler crashes.
	// Using a client without cache for calls that might get this error allow ius to handle the error gracefully.
	// https://github.com/kubernetes/client-go/issues/1310#issuecomment-1921598658
	// https://github.com/kubernetes-sigs/controller-runtime/issues/1222#issuecomment-713037979
	clientWithoutCache client.Client
}

type GetPodGroupMetadataFunc func(topOwner *unstructured.Unstructured, pod *v1.Pod, otherOwners ...*metav1.PartialObjectMetadata) (*podgroup.Metadata, error)

func NewPodgrouper(client client.Client, clientWithoutCache client.Client, pluginsHub pluginshub.PluginsHub) *podGrouper {
	podGrouper := &podGrouper{
		client:             client,
		clientWithoutCache: clientWithoutCache,
		pluginsHub:         pluginsHub,
	}

	return podGrouper
}

func (pg *podGrouper) GetPodOwners(ctx context.Context, pod *v1.Pod) (
	*unstructured.Unstructured, []*metav1.PartialObjectMetadata, error,
) {
	logger := log.FromContext(ctx)
	logger.V(1).Info(fmt.Sprintf("Pod %s/%s owners: %+v", pod.Namespace, pod.Name, pod.OwnerReferences))

	if len(pod.OwnerReferences) == 0 {
		podInstance, err := podAsUnstructured(pod)
		return podInstance, make([]*metav1.PartialObjectMetadata, 0), err
	}

	topOwner, owners, err := pg.getResourceOwners(ctx, pod)
	if err != nil {
		return nil, nil, err
	}

	logger.V(1).Info(fmt.Sprintf("Found top owner: %s/%s, kind: %s", topOwner.Namespace, topOwner.Name,
		topOwner.Kind))
	topOwnerInstance, err := pg.getTopOwnerInstance(ctx, topOwner)
	return topOwnerInstance, owners, err
}

func (pg *podGrouper) GetPGMetadata(ctx context.Context, pod *v1.Pod, topOwner *unstructured.Unstructured, allOwners []*metav1.PartialObjectMetadata) (*podgroup.Metadata, error) {
	logger := log.FromContext(ctx)
	plugin := pg.getPlugin(topOwner)
	// Log a reference only: the owner object embeds the full pod spec, env values included.
	logger.V(1).Info(fmt.Sprintf("Using %v plugin for pod.", plugin.Name()),
		"pod", fmt.Sprintf("%s/%s", pod.Namespace, pod.Name),
		"topOwner", fmt.Sprintf("%s/%s", topOwner.GetNamespace(), topOwner.GetName()),
		"topOwnerKind", topOwner.GroupVersionKind().GroupKind().String())
	metadata, err := plugin.GetPodGroupMetadata(topOwner, pod, allOwners...)
	if err != nil {
		metrics.IncErrors(plugin.Name())
	}
	return metadata, err
}

func (pg *podGrouper) GetPluginName(topOwner *unstructured.Unstructured) string {
	return pg.getPlugin(topOwner).Name()
}

func (pg *podGrouper) getPlugin(topOwner *unstructured.Unstructured) grouper.Grouper {
	ownerKind := metav1.GroupVersionKind(topOwner.GroupVersionKind())
	return pg.pluginsHub.GetPodGrouperPlugin(ownerKind)
}

func (pg *podGrouper) getResourceOwners(ctx context.Context, pod *v1.Pod) (
	ownerInstance *metav1.PartialObjectMetadata, owners []*metav1.PartialObjectMetadata, err error,
) {
	logger := log.FromContext(ctx)
	podOwnerRef := &pod.OwnerReferences[0]
	owners = make([]*metav1.PartialObjectMetadata, 0)

	var nextOwner *metav1.OwnerReference
	var lastOwnerInstance *metav1.PartialObjectMetadata
	for nextOwner = podOwnerRef; nextOwner != nil; {
		ownerInstance, err := pg.getOwnerInstance(ctx, nextOwner, pod.Namespace)
		if err != nil {
			ownerInstance, err = pg.handleGetOwnerError(ctx, err, pod, nextOwner, lastOwnerInstance)
			return ownerInstance, owners, err
		}
		owners = append(owners, ownerInstance)

		nextOwners := ownerInstance.GetOwnerReferences()
		if len(nextOwners) == 0 {
			logger.V(1).Info("Found final owner", "owner", nextOwner)
			return ownerInstance, owners, nil
		} else if len(nextOwners) > 1 {
			return nil, nil, fmt.Errorf("found %s <%s in namespace %s> with multiple owners: %v",
				nextOwner.Kind, nextOwner.Name, pod.Namespace, nextOwners)
		}

		nextOwner = &nextOwners[0]
		lastOwnerInstance = ownerInstance
	}

	logger.V(1).Info(fmt.Sprintf("encountered a resource with nil owner, returning last owner '%s': <%s/%s>",
		lastOwnerInstance.Kind, lastOwnerInstance.GetNamespace(), lastOwnerInstance.GetName()))
	return lastOwnerInstance, owners, nil
}

func (pg *podGrouper) getOwnerInstance(ctx context.Context, ownerRef *metav1.OwnerReference, namespace string) (
	*metav1.PartialObjectMetadata, error) {
	owner := &metav1.PartialObjectMetadata{}
	groupVersion := strings.Split(ownerRef.APIVersion, "/")
	if len(groupVersion) == 1 {
		groupVersion = []string{"", groupVersion[0]}
	}
	owner.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   groupVersion[0],
		Version: groupVersion[1],
		Kind:    ownerRef.Kind,
	})
	err := pg.clientWithoutCache.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ownerRef.Name}, owner)
	if err != nil {
		return nil, err
	}
	// In some edge cases the owner is already deleted and an identical resource with the same name has been created
	if ownerRef.UID != owner.GetUID() {
		return nil, errors.NewResourceExpired(fmt.Sprintf("Owner resource with uid %s not found", ownerRef.UID))
	}

	return owner, nil
}

func (pg *podGrouper) getPodAsResourceOwner(pod *v1.Pod) (
	*metav1.PartialObjectMetadata, error) {
	obj := &metav1.PartialObjectMetadata{}
	obj.SetGroupVersionKind(pod.GroupVersionKind())
	obj.TypeMeta = pod.TypeMeta
	obj.ObjectMeta = pod.ObjectMeta
	return obj, nil
}

func podAsUnstructured(pod *v1.Pod) (*unstructured.Unstructured, error) {
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(pod)
	if err != nil {
		return nil, err
	}
	podInstance := &unstructured.Unstructured{Object: content}
	podInstance.SetGroupVersionKind(v1.SchemeGroupVersion.WithKind("Pod"))
	return podInstance, nil
}

func (pg *podGrouper) getTopOwnerInstance(ctx context.Context, topOwner *metav1.PartialObjectMetadata) (*unstructured.Unstructured, error) {
	topOwnerInstance := &unstructured.Unstructured{}
	topOwnerInstance.SetGroupVersionKind(topOwner.GroupVersionKind())
	key := types.NamespacedName{
		Namespace: topOwner.GetNamespace(),
		Name:      topOwner.GetName(),
	}
	err := pg.clientWithoutCache.Get(ctx, key, topOwnerInstance)
	return topOwnerInstance, err
}

func (pg *podGrouper) handleGetOwnerError(
	ctx context.Context, err error, pod *v1.Pod, owner *metav1.OwnerReference, lastOwnerInstance *metav1.PartialObjectMetadata,
) (*metav1.PartialObjectMetadata, error) {
	logger := log.FromContext(ctx)
	if errors.IsForbidden(err) {
		if lastOwnerInstance != nil {
			logger.V(1).Info(fmt.Sprintf("No permissions to get resourceOwner '%s': <%s/%s>. "+
				"returning last owner '%s': <%s/%s>",
				owner.Kind, owner, owner.Name,
				lastOwnerInstance.Kind, lastOwnerInstance.GetNamespace(), lastOwnerInstance.GetName()))
			return lastOwnerInstance, nil
		} else {
			logger.V(1).Info(fmt.Sprintf("No permissions to get resourceOwner '%s': <%s/%s>. "+
				"returning the pod as the owner '%s': <%s/%s>",
				owner.Kind, owner, owner.Name, pod.Kind, pod.Namespace, pod.Name))
			return pg.getPodAsResourceOwner(pod)
		}
	}
	return nil, fmt.Errorf("failed to find %s: <%s/%s>, uid: <%v>: %w",
		owner.Kind, pod.Namespace, owner.Name, owner.UID, err)
}
