// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_updater

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"reflect"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/utils"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const schedulingStatusManagerPrefix = "kai-scheduler-status/"

var errSchedulingInputsChanged = errors.New("scheduling inputs changed")

func (su *defaultStatusUpdater) applyPodGroupStatus(ctx context.Context, desired *enginev2alpha2.PodGroup, baseline ...*enginev2alpha2.PodGroupStatus) (*enginev2alpha2.PodGroup, error) {
	if err := su.verifySchedulingStatusSchema(ctx); err != nil {
		return nil, err
	}
	desired = desired.DeepCopy()
	normalized := normalizeSchedulingConditions(desired)
	if desired.DeletionTimestamp != nil {
		return nil, apierrors.NewConflict(schema.GroupResource{Group: enginev2alpha2.SchemeGroupVersion.Group, Resource: "podgroups"}, desired.Name, errSchedulingInputsChanged)
	}
	nodePool := utils.GetNodePoolNameFromLabels(desired.Labels, su.nodePoolLabelKey)
	manager := schedulingStatusManagerPrefix + nodePool
	// Once the schema and ownership are established, try the snapshot RV directly.
	// A conflict still requires a fresh read to fence stale scheduling decisions.
	if !normalized && su.statusSchemaVerified.Load() && desired.ResourceVersion != "" && ownsSchedulingCondition(desired, manager, nodePool) {
		migrationRequired, err := migrateSchedulingStatusFields(desired.DeepCopy(), manager, nodePool, desired.Status.SchedulingState != nil)
		if err != nil {
			return nil, err
		}
		if !migrationRequired {
			updated, err := su.sendSchedulingStatus(ctx, desired, nodePool, manager, desired.ResourceVersion)
			if !apierrors.IsConflict(err) {
				return updated, err
			}
		}
	}
	var updated *enginev2alpha2.PodGroup
	err := retry.RetryOnConflict(retry.DefaultBackoff, func() error {
		var err error
		updated, err = su.applyPodGroupStatusOnce(ctx, desired, baseline...)
		return err
	})
	if errors.Is(err, errSchedulingInputsChanged) {
		err = apierrors.NewConflict(schema.GroupResource{Group: enginev2alpha2.SchemeGroupVersion.Group, Resource: "podgroups"}, desired.Name, err)
	}
	return updated, err
}

func (su *defaultStatusUpdater) applyPodGroupStatusOnce(ctx context.Context, desired *enginev2alpha2.PodGroup, baseline ...*enginev2alpha2.PodGroupStatus) (*enginev2alpha2.PodGroup, error) {
	client := su.kaiClient.SchedulingV2alpha2().PodGroups(desired.Namespace)
	live, err := client.Get(ctx, desired.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	nodePool := utils.GetNodePoolNameFromLabels(desired.Labels, su.nodePoolLabelKey)
	if !schedulingInputsEqual(live, desired) || !schedulingStatusUnchanged(live, desired, nodePool, baseline...) {
		return nil, errSchedulingInputsChanged
	}
	if normalizeSchedulingConditions(live) {
		conditions := make([]map[string]any, 0, len(live.Status.SchedulingConditions))
		for i := range live.Status.SchedulingConditions {
			intent, err := schedulingConditionIntent(&live.Status.SchedulingConditions[i])
			if err != nil {
				return nil, err
			}
			conditions = append(conditions, intent)
		}
		data, err := json.Marshal(map[string]any{
			"metadata":        map[string]any{"uid": live.UID, "resourceVersion": live.ResourceVersion},
			statusSubresource: map[string]any{"schedulingConditions": conditions},
		})
		if err != nil {
			return nil, err
		}
		live, err = client.Patch(ctx, live.Name, types.MergePatchType, data, metav1.PatchOptions{FieldManager: "kai-scheduler-status-migration"}, statusSubresource)
		if err != nil {
			return nil, err
		}
	}
	if err := su.verifySchedulingStatusOwnership(ctx, live, nodePool); err != nil {
		return nil, err
	}
	manager := schedulingStatusManagerPrefix + nodePool
	migrated, err := migrateSchedulingStatusFields(live, manager, nodePool, desired.Status.SchedulingState != nil)
	if err != nil {
		return nil, err
	}
	if migrated {
		data, err := json.Marshal(map[string]any{"metadata": map[string]any{
			"uid": live.UID, "resourceVersion": live.ResourceVersion, "managedFields": live.ManagedFields,
		}})
		if err != nil {
			return nil, err
		}
		live, err = client.Patch(ctx, live.Name, types.MergePatchType, data, metav1.PatchOptions{})
		if err != nil {
			return nil, err
		}
	}

	// Adopt historical entries before omitting them: omission only deletes fields previously applied by this manager.
	if conditionForNodePool(desired, nodePool) == nil && conditionForNodePool(live, nodePool) != nil && !ownsSchedulingCondition(live, manager, nodePool) {
		seed := live.DeepCopy()
		seed.Status.SchedulingState = desired.Status.SchedulingState
		live, err = su.sendSchedulingStatus(ctx, seed, nodePool, manager, live.ResourceVersion)
		if err != nil {
			return nil, err
		}
	}
	return su.sendSchedulingStatus(ctx, desired, nodePool, manager, live.ResourceVersion)
}

func (su *defaultStatusUpdater) sendSchedulingStatus(ctx context.Context, podGroup *enginev2alpha2.PodGroup, nodePool, manager, resourceVersion string, dryRun ...string) (*enginev2alpha2.PodGroup, error) {
	status := map[string]any{}
	if condition := conditionForNodePool(podGroup, nodePool); condition != nil {
		intent, err := schedulingConditionIntent(condition)
		if err != nil {
			return nil, err
		}
		status["schedulingConditions"] = []any{intent}
	}
	if podGroup.Status.SchedulingState != nil {
		status["schedulingState"] = podGroup.Status.SchedulingState
	}
	metadata := map[string]any{"name": podGroup.Name, "namespace": podGroup.Namespace, "uid": podGroup.UID}
	if resourceVersion != "" {
		metadata["resourceVersion"] = resourceVersion
	}
	data, err := json.Marshal(map[string]any{
		"apiVersion": enginev2alpha2.SchemeGroupVersion.String(), "kind": "PodGroup", "metadata": metadata, statusSubresource: status,
	})
	if err != nil {
		return nil, err
	}
	force := true
	return su.kaiClient.SchedulingV2alpha2().PodGroups(podGroup.Namespace).Patch(ctx, podGroup.Name, types.ApplyPatchType, data, metav1.PatchOptions{FieldManager: manager, Force: &force, DryRun: dryRun}, statusSubresource)
}

func conditionForNodePool(podGroup *enginev2alpha2.PodGroup, nodePool string) *enginev2alpha2.SchedulingCondition {
	index := utils.GetSchedulingConditionIndex(podGroup, nodePool)
	if index < 0 {
		return nil
	}
	return &podGroup.Status.SchedulingConditions[index]
}

func schedulingConditionIntent(condition *enginev2alpha2.SchedulingCondition) (map[string]any, error) {
	intent, err := runtime.DefaultUnstructuredConverter.ToUnstructured(condition)
	if err != nil {
		return nil, err
	}
	intent["nodePool"] = condition.NodePool
	if condition.LastTransitionTime.IsZero() {
		delete(intent, "lastTransitionTime")
	}
	return intent, nil
}

// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,resourceNames=podgroups.scheduling.run.ai,verbs=get

func (su *defaultStatusUpdater) verifySchedulingStatusSchema(ctx context.Context) error {
	if su.statusSchemaVerified.Load() {
		return nil
	}
	// Inspect before normalizing legacy objects: a dry-run apply cannot type-check
	// duplicate map keys left by an atomic-list CRD.
	data, err := su.kaiClient.Discovery().RESTClient().Get().AbsPath("/apis/apiextensions.k8s.io/v1/customresourcedefinitions/podgroups.scheduling.run.ai").Do(ctx).Raw()
	if err != nil {
		return err
	}
	var definition apiextensionsv1.CustomResourceDefinition
	if err := json.Unmarshal(data, &definition); err != nil {
		return err
	}
	for _, version := range definition.Spec.Versions {
		if version.Name != enginev2alpha2.SchemeGroupVersion.Version || !version.Served || version.Schema == nil || version.Schema.OpenAPIV3Schema == nil {
			continue
		}
		status := version.Schema.OpenAPIV3Schema.Properties[statusSubresource]
		conditions := status.Properties["schedulingConditions"]
		state := status.Properties["schedulingState"]
		if conditions.XListType != nil && *conditions.XListType == "map" && slices.Equal(conditions.XListMapKeys, []string{"nodePool"}) &&
			conditions.Items != nil && conditions.Items.Schema != nil &&
			conditions.Items.Schema.XMapType != nil && *conditions.Items.Schema.XMapType == "atomic" &&
			slices.Contains(conditions.Items.Schema.Required, "nodePool") && state.XMapType != nil && *state.XMapType == "atomic" {
			return nil
		}
	}
	return apierrors.NewBadRequest("PodGroup scheduling status requires map conditions keyed by nodePool and atomic condition/state objects; upgrade the PodGroup CRD before enabling scheduler status apply")
}

// CRD updates reach the API server's field manager asynchronously. Check its
// effective topology as well before allowing an apply to persist status.
func (su *defaultStatusUpdater) verifySchedulingStatusOwnership(ctx context.Context, live *enginev2alpha2.PodGroup, nodePool string) error {
	if su.statusSchemaVerified.Load() {
		return nil
	}
	probe := live.DeepCopy()
	probe.Status = enginev2alpha2.PodGroupStatus{SchedulingConditions: []enginev2alpha2.SchedulingCondition{{NodePool: nodePool, Type: enginev2alpha2.UnschedulableOnNodePool}}}
	const manager = "kai-scheduler-status-schema-check"
	applied, err := su.sendSchedulingStatus(ctx, probe, nodePool, manager, live.ResourceVersion, metav1.DryRunAll)
	if err != nil {
		return err
	}
	if !ownsSchedulingCondition(applied, manager, nodePool) {
		return apierrors.NewBadRequest("PodGroup map list schema has not reached the API server field manager")
	}
	su.statusSchemaVerified.Store(true)
	return nil
}

func schedulingInputsEqual(a, b *enginev2alpha2.PodGroup) bool {
	return a.UID == b.UID && a.DeletionTimestamp == nil && b.DeletionTimestamp == nil &&
		reflect.DeepEqual(a.Spec, b.Spec) && reflect.DeepEqual(a.Labels, b.Labels)
}

// A retry may ignore other controllers' fields, but must not overwrite a newer verdict.
// Accept the desired value too, since a timed-out apply may already have committed.
func schedulingStatusUnchanged(live, desired *enginev2alpha2.PodGroup, nodePool string, baseline ...*enginev2alpha2.PodGroupStatus) bool {
	if len(baseline) == 0 || baseline[0] == nil {
		return true
	}
	previous := &enginev2alpha2.PodGroup{Status: *baseline[0].DeepCopy()}
	current := live.DeepCopy()
	normalizeSchedulingConditions(previous)
	normalizeSchedulingConditions(current)
	currentCondition := conditionForNodePool(current, nodePool)
	if !reflect.DeepEqual(currentCondition, conditionForNodePool(previous, nodePool)) &&
		!reflect.DeepEqual(currentCondition, conditionForNodePool(desired, nodePool)) {
		return false
	}
	if desired.Status.SchedulingState != nil &&
		!reflect.DeepEqual(current.Status.SchedulingState, previous.Status.SchedulingState) &&
		!reflect.DeepEqual(current.Status.SchedulingState, desired.Status.SchedulingState) {
		return false
	}
	return true
}
