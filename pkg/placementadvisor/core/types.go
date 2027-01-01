// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package core runs KAI scheduling cycles on hypothetical workloads against the cluster's current state,
// without writing anything to the cluster, and defines the types frontends use to reach it.
package core

import (
	"context"

	v1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// Request is one hypothetical workload, already rendered into what the podgrouper and the workload's
// controller would create for it.
type Request struct {
	// ID is unique per frontend and stable across re-evaluations of the same workload.
	ID string
	// PodGroup is the group the real workload would get, including queue, priority and subgroups.
	PodGroup *v2alpha2.PodGroup
	// Pods are the pods the real workload would create, linked to PodGroup by annotation.
	Pods []*v1.Pod
}

// Evaluator answers whether KAI would schedule requests in this cluster now.
type Evaluator interface {
	// Evaluate runs one cycle with every request added to the cluster state and returns a verdict per
	// request ID.
	Evaluate(ctx context.Context, reqs []Request) (map[string]Verdict, error)
}

// Frontend connects one dispatcher to the core. Setup registers the frontend's reconcilers or servers on mgr.
type Frontend interface {
	Name() string
	Setup(mgr ctrl.Manager, evaluator Evaluator) error
}
