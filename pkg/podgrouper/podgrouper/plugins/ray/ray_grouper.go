// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package ray

import (
	"context"
	"fmt"
	"math"

	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/ray-project/kuberay/ray-operator/controllers/ray/utils"

	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgroup"
	"github.com/kai-scheduler/KAI-scheduler/pkg/podgrouper/podgrouper/plugins/defaultgrouper"
	"github.com/kai-scheduler/api/podgrouper/constants"
	schedulingv2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

var logger = log.FromContext(context.Background())

const (
	rayClusterKind = "RayCluster"

	rayPriorityClassName = "ray.io/priority-class-name"
)

type RayGrouper struct {
	client client.Client
	*defaultgrouper.DefaultGrouper
}

func NewRayGrouper(client client.Client, defaultGrouper *defaultgrouper.DefaultGrouper) *RayGrouper {
	return &RayGrouper{
		client:         client,
		DefaultGrouper: defaultGrouper,
	}
}

// shouldUseSubGroups checks if the new subgrouping logic should be used.
// Returns false only when an existing PodGroup has no SubGroups (legacy workload).
// This ensures backwards compatibility for workloads created before subgrouping was introduced.
// This logic will be removed in v0.14
func (rg *RayGrouper) shouldUseSubGroups(namespace, name string) bool {
	existingPG := &schedulingv2alpha2.PodGroup{}
	err := rg.client.Get(context.Background(), types.NamespacedName{
		Namespace: namespace,
		Name:      name,
	}, existingPG)

	if err != nil {
		if !errors.IsNotFound(err) {
			logger.V(1).Info("Failed to get existing PodGroup, using new subgrouping logic",
				"namespace", namespace, "name", name, "error", err)
		}
		return true
	}

	return len(existingPG.Spec.SubGroups) > 0
}

// +kubebuilder:rbac:groups=ray.io,resources=rayclusters;rayjobs;rayservices,verbs=get;list;watch
// +kubebuilder:rbac:groups=ray.io,resources=rayclusters/finalizers;rayjobs/finalizers;rayservices/finalizers,verbs=patch;update;create

func (rg *RayGrouper) getPodGroupMetadataWithClusterNamePath(
	topOwner *unstructured.Unstructured, pod *v1.Pod, clusterNamePaths [][]string,
) (
	*podgroup.Metadata, error,
) {
	var rayClusterObj *unstructured.Unstructured
	var err error
	rayClusterObj, err = rg.extractRayClusterObject(topOwner, clusterNamePaths)
	if err != nil {
		return nil, err
	}

	podGroupMetadata, err := rg.getPodGroupMetadataInternal(topOwner, rayClusterObj, pod)
	if err != nil {
		return nil, err
	}

	// Ray has it's own way to specify the workload priority class
	if rayPriorityClassName, labelFound := topOwner.GetLabels()[rayPriorityClassName]; labelFound {
		podGroupMetadata.PriorityClassName = rayPriorityClassName
	}

	// Only assign pod to subgroup if we're using subgroups
	if len(podGroupMetadata.SubGroups) > 0 {
		if err = assignRayPodToSubGroup(pod, podGroupMetadata); err != nil {
			logger.V(1).Info("Failed to assign ray pod to subgroup", "pod", pod.Name, "namespace", pod.Namespace, "error", err)
		}
	}

	return podGroupMetadata, nil
}

func assignRayPodToSubGroup(pod *v1.Pod, pgMetadata *podgroup.Metadata) error {
	group, found := pod.Labels[utils.RayNodeGroupLabelKey]
	if !found {
		return fmt.Errorf("ray node group label (%s) not found on pod %s/%s", utils.RayNodeGroupLabelKey, pod.Namespace, pod.Name)
	}

	for _, subGroup := range pgMetadata.SubGroups {
		if subGroup.Name == group {
			subGroup.PodsReferences = append(subGroup.PodsReferences, pod.Name)
			return nil
		}
	}

	return fmt.Errorf("subgroup %s not found in pod group metadata", group)
}

func (rg *RayGrouper) getPodGroupMetadataInternal(
	topOwner *unstructured.Unstructured, rayClusterObj *unstructured.Unstructured, pod *v1.Pod) (
	*podgroup.Metadata, error,
) {
	podGroupMetadata, err := rg.DefaultGrouper.GetPodGroupMetadata(topOwner, pod)
	if err != nil {
		return nil, err
	}

	minReplicas, subGroups, err := calcJobNumOfPodsAndSubGroups(rayClusterObj)
	if err != nil {
		return nil, err
	}

	podGroupMetadata.MinAvailable = minReplicas
	if rg.shouldUseSubGroups(podGroupMetadata.Namespace, podGroupMetadata.Name) {
		podGroupMetadata.SubGroups = subGroups
	}

	return podGroupMetadata, nil
}

func (rg *RayGrouper) extractRayClusterObject(
	topOwner *unstructured.Unstructured, rayClusterNamePaths [][]string) (
	rayClusterObj *unstructured.Unstructured, err error,
) {
	if len(rayClusterNamePaths) == 0 {
		// If no rayClusterNamePaths are provided, use the topOwner as the rayClusterObj
		return topOwner, nil
	}

	var found bool = false
	var rayClusterName string
	for pathIndex := 0; (pathIndex < len(rayClusterNamePaths)) && !found; pathIndex++ {
		rayClusterName, found, err = unstructured.NestedString(topOwner.Object, rayClusterNamePaths[pathIndex]...)
		if err != nil {
			return nil, err
		}
	}
	if !found || rayClusterName == "" {
		return nil, fmt.Errorf("failed to extract rayClusterName for %s/%s of kind %s."+
			" Please make sure that the ray-operator is up and a rayCluster child-object has been created",
			topOwner.GetNamespace(), topOwner.GetName(), topOwner.GetKind())
	}

	rayClusterObj = &unstructured.Unstructured{}
	rayClusterObj.SetAPIVersion(topOwner.GetAPIVersion())
	rayClusterObj.SetKind(rayClusterKind)
	key := types.NamespacedName{
		Namespace: topOwner.GetNamespace(),
		Name:      rayClusterName,
	}
	err = rg.client.Get(context.Background(), key, rayClusterObj)
	if err != nil {
		return nil, err
	}

	return rayClusterObj, nil
}

// These calculations are based on the way KubeRay creates volcano pod-groups
// https://github.com/ray-project/kuberay/blob/dbcc686eabefecc3b939cd5c6e7a051f2473ad34/ray-operator/controllers/ray/batchscheduler/volcano/volcano_scheduler.go#L106
// https://github.com/ray-project/kuberay/blob/dbcc686eabefecc3b939cd5c6e7a051f2473ad34/ray-operator/controllers/ray/batchscheduler/volcano/volcano_scheduler.go#L51
func calcJobNumOfPodsAndSubGroups(topOwner *unstructured.Unstructured) (int32, []*podgroup.SubGroupMetadata, error) {
	minReplicas := int32(1)
	headTopologyConstraints, err := getHeadGroupTopologyConstraints(topOwner)
	if err != nil {
		return 0, nil, err
	}

	subGroups := []*podgroup.SubGroupMetadata{
		{
			Name:                utils.RayNodeHeadGroupLabelValue,
			MinAvailable:        1,
			TopologyConstraints: headTopologyConstraints,
		},
	}

	workerGroupSpecs, workerSpecFound, err := unstructured.NestedSlice(topOwner.Object,
		"spec", "workerGroupSpecs")
	if err != nil {
		return 0, nil, err
	}
	if !workerSpecFound || len(workerGroupSpecs) == 0 {
		return minReplicas, subGroups, nil
	}

	autoscaling, _, err := unstructured.NestedBool(topOwner.Object, "spec", "enableInTreeAutoscaling")
	if err != nil {
		return 0, nil, err
	}

	for groupIndex, groupSpec := range workerGroupSpecs {
		groupMinReplicas, groupDesiredReplicas, err := getReplicaCountersForWorkerGroup(groupSpec)
		if err != nil {
			return 0, nil, err
		}
		if groupMinReplicas == 0 && groupDesiredReplicas == 0 {
			continue
		}

		numOfHosts, err := getGroupNumOfHosts(groupSpec)
		if err != nil {
			return 0, nil, err
		}

		workerGroupMinReplicas := int32(groupDesiredReplicas * numOfHosts)
		if autoscaling || groupMinReplicas > 0 {
			// Autoscaling uses minReplicas for the subgroup minimum, even when
			// it is zero or omitted, regardless of the desired replica count.
			workerGroupMinReplicas = int32(groupMinReplicas * numOfHosts)
		}
		minReplicas += workerGroupMinReplicas

		// Get worker group name or generate one
		workerGroupName := getWorkerGroupName(groupSpec, groupIndex)
		workerGroupTopologyConstraints, err := getWorkerGroupTopologyConstraints(groupSpec, workerGroupName)
		if err != nil {
			return 0, nil, err
		}
		subGroups = append(subGroups, &podgroup.SubGroupMetadata{
			Name:                workerGroupName,
			MinAvailable:        workerGroupMinReplicas,
			TopologyConstraints: workerGroupTopologyConstraints,
		})
	}

	return minReplicas, subGroups, nil
}

func getWorkerGroupTopologyConstraints(groupSpec interface{}, groupName string) (*podgroup.TopologyConstraintMetadata, error) {
	workerGroupSpec, ok := groupSpec.(map[string]interface{})
	if !ok {
		return nil, fmt.Errorf("failed to parse worker group spec %s", groupName)
	}
	return getTemplateTopologyConstraints(workerGroupSpec, "workerGroupSpecs."+groupName)
}

func getHeadGroupTopologyConstraints(topOwner *unstructured.Unstructured) (*podgroup.TopologyConstraintMetadata, error) {
	headGroupSpec, found, err := unstructured.NestedMap(topOwner.Object, "spec", "headGroupSpec")
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, nil
	}
	return getTemplateTopologyConstraints(headGroupSpec, "headGroupSpec")
}

func getTemplateTopologyConstraints(groupSpec map[string]interface{}, groupName string) (*podgroup.TopologyConstraintMetadata, error) {
	topology, found, err := unstructured.NestedString(groupSpec, "template", "metadata", "annotations", constants.TopologyKey)
	if err != nil {
		return nil, err
	}
	if !found {
		topology = ""
	}

	required, found, err := unstructured.NestedString(groupSpec, "template", "metadata", "annotations", constants.TopologyRequiredPlacementKey)
	if err != nil {
		return nil, err
	}
	if !found {
		required = ""
	}

	preferred, found, err := unstructured.NestedString(groupSpec, "template", "metadata", "annotations", constants.TopologyPreferredPlacementKey)
	if err != nil {
		return nil, err
	}
	if !found {
		preferred = ""
	}

	// Topology by itself is not a valid scheduling constraint for Ray subgroups.
	// Create subgroup constraints only when at least one placement level is provided.
	if required == "" && preferred == "" {
		return nil, nil
	}
	if topology == "" {
		return nil, fmt.Errorf("topology annotation (%s) is required for %s when topology placement annotations are set",
			constants.TopologyKey, groupName)
	}

	return &podgroup.TopologyConstraintMetadata{
		Topology:               topology,
		RequiredTopologyLevel:  required,
		PreferredTopologyLevel: preferred,
	}, nil
}

func getWorkerGroupName(groupSpec interface{}, groupIndex int) string {
	groupName, found, err := unstructured.NestedString(groupSpec.(map[string]interface{}), "groupName")
	if err != nil || !found || groupName == "" {
		return fmt.Sprintf("worker-group-%d", groupIndex)
	}
	return groupName
}

func getGroupNumOfHosts(groupSpec interface{}) (int64, error) {
	numOfHosts, found, err := unstructured.NestedInt64(groupSpec.(map[string]interface{}), "numOfHosts")
	if err != nil {
		return 0, err
	}
	if !found {
		numOfHosts = 1
	}
	return numOfHosts, nil
}

func getReplicaCountersForWorkerGroup(groupSpec interface{}) (
	minReplicas int64, desiredReplicas int64, err error) {
	var found bool
	workerGroupSpec := groupSpec.(map[string]interface{})

	// KubeRay sets workerGroupSpecs[].suspend (for example for the RayJob DeleteWorkers
	// deletion policy) and deletes every Pod of a suspended group.
	suspendedWorkerGroup, found, err := unstructured.NestedBool(workerGroupSpec, "suspend")
	if err != nil {
		return 0, 0, err
	}
	if found && suspendedWorkerGroup {
		return 0, 0, nil
	}

	desiredReplicas, found, err = unstructured.NestedInt64(workerGroupSpec, "replicas")
	if err != nil {
		return 0, 0, err
	}
	if !found {
		desiredReplicas = 0
	}

	minReplicas, found, err = unstructured.NestedInt64(workerGroupSpec, "minReplicas")
	if err != nil {
		return 0, 0, err
	}
	if !found {
		minReplicas = 0
	}

	maxReplicas := int64(math.MaxInt32)
	if value, found, _ := unstructured.NestedFieldNoCopy(workerGroupSpec, "maxReplicas"); found && value != nil {
		if maxReplicas, _, err = unstructured.NestedInt64(workerGroupSpec, "maxReplicas"); err != nil {
			return 0, 0, err
		}
	}

	// KubeRay keeps the number of worker Pods within [minReplicas, maxReplicas]
	// and uses maxReplicas when minReplicas is larger.
	minReplicas = min(minReplicas, maxReplicas)
	desiredReplicas = max(min(desiredReplicas, maxReplicas), minReplicas)
	return minReplicas, desiredReplicas, nil
}
