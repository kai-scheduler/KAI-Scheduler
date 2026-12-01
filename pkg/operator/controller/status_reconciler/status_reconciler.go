// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package status_reconciler

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/operator/operands/deployable"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
)

// reconcileFailedReason is used when the reconcile loop returns an error; not yet in kai/v1 ConditionReason.
const reconcileFailedReason = "reconcile_failed"

type objectWithConditions interface {
	client.Object
	GetConditions() []metav1.Condition
	SetConditions([]metav1.Condition)
	DeepCopy() objectWithConditions
	GetInternalObject() client.Object
}

type StatusReconciler struct {
	client.Client
	deployable deployable.Deployable
}

func New(client client.Client, deployable *deployable.DeployableOperands) *StatusReconciler {
	return &StatusReconciler{
		deployable: deployable,
		Client:     client,
	}
}

// UpdateStartReconcileStatus sets Reconciling=True to signal to observers (e.g. kstatus/Helm --wait)
// that reconciliation is in progress. It is a no-op when the Reconciling condition already exists
// for the current generation, which means this reconcile was re-triggered by our own status patch
// rather than by a spec change — skipping the patch breaks the status-update → reconcile loop.
func (r *StatusReconciler) UpdateStartReconcileStatus(ctx context.Context, object objectWithConditions) error {
	if r.hasReconcilingConditionForGeneration(object) {
		return nil
	}
	if err := r.reconcileCondition(ctx, object, r.getReconcilingCondition(object.GetGeneration(), true)); err != nil {
		return err
	}
	return r.reconcileCondition(ctx, object, r.getDeployedCondition(ctx, object.GetGeneration()))
}

func (r *StatusReconciler) hasReconcilingConditionForGeneration(object objectWithConditions) bool {
	for _, c := range object.GetConditions() {
		if c.Type == string(kaiv1.ConditionTypeReconciling) {
			return c.ObservedGeneration == object.GetGeneration()
		}
	}
	return false
}

func (r *StatusReconciler) ReconcileStatus(ctx context.Context, object objectWithConditions, reconcileErr error) error {
	if reconcileErr != nil {
		return r.reconcileFailedStatus(ctx, object, reconcileErr)
	}
	if err := r.reconcileCondition(ctx, object, r.getDeployedCondition(ctx, object.GetGeneration())); err != nil {
		return err
	}
	if err := r.reconcileCondition(ctx, object, r.getAvailableCondition(ctx, object.GetGeneration())); err != nil {
		return err
	}
	if err := r.reconcileCondition(ctx, object, r.getDependenciesFulfilledCondition(ctx, object)); err != nil {
		return err
	}
	if err := r.reconcileCondition(ctx, object, r.getReadyCondition(ctx, object.GetGeneration())); err != nil {
		return err
	}
	return r.reconcileCondition(ctx, object, r.getReconcilingCondition(object.GetGeneration(), false))
}

func (r *StatusReconciler) reconcileFailedStatus(ctx context.Context, object objectWithConditions, reconcileErr error) error {
	gen := object.GetGeneration()
	msg := reconcileErr.Error()
	now := metav1.Now()

	// One patch so a mid-loop failure cannot leave Ready/Reconciling on the
	// success path while Deployed/Available already reflect the error.
	// Skip DependenciesFulfilled: ArgoCD treats False as Degraded (missing
	// dependency), which is the wrong signal for a Deploy/Monitor error.
	return r.reconcileConditions(ctx, object, []metav1.Condition{
		{
			Type:               string(kaiv1.ConditionTypeDeployed),
			Status:             metav1.ConditionFalse,
			Reason:             reconcileFailedReason,
			Message:            msg,
			ObservedGeneration: gen,
			LastTransitionTime: now,
		},
		{
			Type:               string(kaiv1.ConditionTypeAvailable),
			Status:             metav1.ConditionFalse,
			Reason:             reconcileFailedReason,
			Message:            msg,
			ObservedGeneration: gen,
			LastTransitionTime: now,
		},
		{
			Type:               string(kaiv1.ConditionTypeReady),
			Status:             metav1.ConditionFalse,
			Reason:             string(kaiv1.NotReady),
			Message:            msg,
			ObservedGeneration: gen,
			LastTransitionTime: now,
		},
		{
			Type:               string(kaiv1.ConditionTypeReconciling),
			Status:             metav1.ConditionFalse,
			Reason:             reconcileFailedReason,
			Message:            msg,
			ObservedGeneration: gen,
			LastTransitionTime: now,
		},
	})
}

func (r *StatusReconciler) reconcileCondition(ctx context.Context, object objectWithConditions, condition metav1.Condition) error {
	return r.reconcileConditions(ctx, object, []metav1.Condition{condition})
}

func (r *StatusReconciler) reconcileConditions(ctx context.Context, object objectWithConditions, conditions []metav1.Condition) error {
	configToUpdate := object.DeepCopy()
	patch := client.MergeFrom(configToUpdate.DeepCopy().GetInternalObject())
	updatedConditions := append([]metav1.Condition(nil), configToUpdate.GetConditions()...)
	changed := false

	for _, condition := range conditions {
		found := false
		for index, existingCondition := range updatedConditions {
			if existingCondition.Type != condition.Type {
				continue
			}
			found = true
			if existingCondition.ObservedGeneration == condition.ObservedGeneration &&
				existingCondition.Status == condition.Status &&
				existingCondition.Reason == condition.Reason &&
				existingCondition.Message == condition.Message {
				break
			}
			updatedConditions[index] = condition
			changed = true
			break
		}
		if !found {
			updatedConditions = append(updatedConditions, condition)
			changed = true
		}
	}

	if !changed {
		return nil
	}

	configToUpdate.SetConditions(updatedConditions)
	object.SetConditions(updatedConditions)

	return r.Status().Patch(ctx, configToUpdate.GetInternalObject(), patch)
}

func (r *StatusReconciler) getDeployedCondition(ctx context.Context, gen int64) metav1.Condition {
	deployed, err := r.deployable.IsDeployed(ctx, r.Client)
	if err != nil {
		return metav1.Condition{
			Type:               string(kaiv1.ConditionTypeDeployed),
			Status:             metav1.ConditionFalse,
			Reason:             string(kaiv1.Deployed),
			Message:            err.Error(),
			ObservedGeneration: gen,
			LastTransitionTime: metav1.Now(),
		}
	}
	if deployed {
		return metav1.Condition{
			Type:               string(kaiv1.ConditionTypeDeployed),
			Status:             metav1.ConditionTrue,
			Reason:             string(kaiv1.Deployed),
			Message:            "Resources deployed",
			ObservedGeneration: gen,
			LastTransitionTime: metav1.Now(),
		}
	}
	return metav1.Condition{
		Type:               string(kaiv1.ConditionTypeDeployed),
		Status:             metav1.ConditionFalse,
		Reason:             string(kaiv1.Deployed),
		Message:            "Resources not deployed yet",
		ObservedGeneration: gen,
		LastTransitionTime: metav1.Now(),
	}
}

func (r *StatusReconciler) getReconcilingCondition(gen int64, reconciling bool) metav1.Condition {
	if reconciling {
		return metav1.Condition{
			Type:               string(kaiv1.ConditionTypeReconciling),
			Status:             metav1.ConditionTrue,
			Reason:             string(kaiv1.Reconciling),
			Message:            "Reconciliation in progress",
			ObservedGeneration: gen,
			LastTransitionTime: metav1.Now(),
		}
	}
	return metav1.Condition{
		Type:               string(kaiv1.ConditionTypeReconciling),
		Status:             metav1.ConditionFalse,
		Reason:             string(kaiv1.Reconciled),
		Message:            "Reconciliation completed successfully",
		ObservedGeneration: gen,
		LastTransitionTime: metav1.Now(),
	}
}

func (r *StatusReconciler) getAvailableCondition(ctx context.Context, gen int64) metav1.Condition {
	available, err := r.deployable.IsAvailable(ctx, r.Client)
	if err != nil {
		return metav1.Condition{
			Type:               string(kaiv1.ConditionTypeAvailable),
			Status:             metav1.ConditionFalse,
			Reason:             string(kaiv1.Available),
			Message:            err.Error(),
			ObservedGeneration: gen,
			LastTransitionTime: metav1.Now(),
		}
	}
	if available {
		return metav1.Condition{
			Type:               string(kaiv1.ConditionTypeAvailable),
			Status:             metav1.ConditionTrue,
			Reason:             string(kaiv1.Available),
			Message:            "System available",
			ObservedGeneration: gen,
			LastTransitionTime: metav1.Now(),
		}
	}
	return metav1.Condition{
		Type:               string(kaiv1.ConditionTypeAvailable),
		Status:             metav1.ConditionFalse,
		Reason:             string(kaiv1.Available),
		Message:            "System not available",
		ObservedGeneration: gen,
		LastTransitionTime: metav1.Now(),
	}
}

func (r *StatusReconciler) getDependenciesFulfilledCondition(ctx context.Context, object objectWithConditions) metav1.Condition {
	missingDependencies, err := r.deployable.HasMissingDependencies(ctx, r.Client, object.GetInternalObject())
	if err != nil {
		return metav1.Condition{
			Type:               string(kaiv1.ConditionDependenciesFulfilled),
			Status:             metav1.ConditionFalse,
			Reason:             string(kaiv1.DependenciesMissing),
			Message:            err.Error(),
			ObservedGeneration: object.GetGeneration(),
			LastTransitionTime: metav1.Now(),
		}
	}

	if len(missingDependencies) > 0 {
		return metav1.Condition{
			Type:               string(kaiv1.ConditionDependenciesFulfilled),
			Status:             metav1.ConditionFalse,
			Reason:             string(kaiv1.DependenciesMissing),
			Message:            missingDependencies,
			ObservedGeneration: object.GetGeneration(),
			LastTransitionTime: metav1.Now(),
		}
	}

	return metav1.Condition{
		Type:               string(kaiv1.ConditionDependenciesFulfilled),
		Status:             metav1.ConditionTrue,
		Reason:             string(kaiv1.DependenciesFulfilled),
		Message:            "Dependencies are fulfilled",
		ObservedGeneration: object.GetGeneration(),
		LastTransitionTime: metav1.Now(),
	}
}

func (r *StatusReconciler) getReadyCondition(ctx context.Context, gen int64) metav1.Condition {
	condition := r.getAvailableCondition(ctx, gen)
	condition.Type = string(kaiv1.ConditionTypeReady)
	if condition.Status == metav1.ConditionTrue {
		condition.Reason = string(kaiv1.Ready)
		condition.Message = "System is ready"
	} else {
		condition.Reason = string(kaiv1.NotReady)
		condition.Message = "System not ready"
	}
	return condition
}
