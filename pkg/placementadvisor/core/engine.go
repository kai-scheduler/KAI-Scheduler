// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"fmt"
	"net/http"
	"time"

	nrtclientset "github.com/k8stopologyawareschedwg/noderesourcetopology-api/pkg/generated/clientset/versioned"
	v1 "k8s.io/api/core/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info/data_lister"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	kubeaischedulerver "github.com/kai-scheduler/api/client/clientset/versioned"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

type Params struct {
	KubeClient      kubernetes.Interface
	KAIClient       kubeaischedulerver.Interface
	NRTClient       nrtclientset.Interface
	DiscoveryClient discovery.DiscoveryInterface
	Config          *conf.SchedulerConfiguration
	SchedulerParams *conf.SchedulerParams
	Now             func() time.Time
}

// Engine evaluates requests with the scheduler's own actions and plugins, one cycle at a time.
type Engine struct {
	cache   *recordingCache
	overlay *overlayLister
	config  *conf.SchedulerConfiguration
	params  *conf.SchedulerParams
	actions []framework.Action
	mux     *http.ServeMux
	now     func() time.Time

	synced chan struct{}
	// slot holds a token while a cycle runs, so waiting for it can honor a context.
	slot   chan struct{}
	cycles int
}

func New(params Params) (*Engine, error) {
	actions, err := conf_util.GetActionsFromConfig(params.Config)
	if err != nil {
		return nil, fmt.Errorf("resolving scheduler actions: %w", err)
	}
	evictionActionNames := []string{}
	for _, action := range actions {
		if framework.IsEvictionAction(action.Name()) {
			evictionActionNames = append(evictionActionNames, string(action.Name()))
		}
	}

	engine := &Engine{
		config:  params.Config,
		params:  params.SchedulerParams,
		actions: actions,
		mux:     http.NewServeMux(),
		now:     params.Now,
		synced:  make(chan struct{}),
		slot:    make(chan struct{}, 1),
	}
	if engine.now == nil {
		engine.now = time.Now
	}

	schedulerParams := params.SchedulerParams
	innerCache, err := cache.New(&cache.SchedulerCacheParams{
		KubeClient:                 params.KubeClient,
		KAISchedulerClient:         params.KAIClient,
		NRTClient:                  params.NRTClient,
		SchedulerName:              schedulerParams.SchedulerName,
		NodePoolParams:             schedulerParams.PartitionParams,
		RestrictNodeScheduling:     schedulerParams.RestrictSchedulingNodes,
		DetailedFitErrors:          schedulerParams.DetailedFitErrors,
		ScheduleCSIStorage:         schedulerParams.ScheduleCSIStorage,
		FullHierarchyFairness:      schedulerParams.FullHierarchyFairness,
		UpdatePodEvictionCondition: schedulerParams.UpdatePodEvictionCondition,
		StuckInReleasingThreshold:  schedulerParams.StuckInReleasingThreshold,
		DiscoveryClient:            params.DiscoveryClient,
		EvictionActionNames:        evictionActionNames,
		// Turns off the event sink, PodGroup status writes and stale BindRequest cleanup.
		NoActions: true,
		DataListerWrapper: func(inner data_lister.DataLister) data_lister.DataLister {
			engine.overlay = newOverlayLister(inner)
			return engine.overlay
		},
	})
	if err != nil {
		return nil, fmt.Errorf("creating scheduler cache: %w", err)
	}
	engine.cache = &recordingCache{Cache: innerCache}
	return engine, nil
}

// Start runs the informers until ctx ends. It implements the controller-runtime Runnable interface.
func (e *Engine) Start(ctx context.Context) error {
	e.cache.Run(ctx.Done())
	e.cache.WaitForCacheSync(ctx.Done())
	if ctx.Err() != nil {
		return nil
	}
	close(e.synced)
	<-ctx.Done()
	return nil
}

// NeedLeaderElection is false: the engine writes nothing, so every replica runs it.
func (e *Engine) NeedLeaderElection() bool {
	return false
}

// Synced reports whether the informers have synced.
func (e *Engine) Synced() bool {
	select {
	case <-e.synced:
		return true
	default:
		return false
	}
}

// Evaluate runs one cycle with the requests added to the cluster state and returns their verdicts.
// It waits for the informers to sync and for any running cycle to finish, unless ctx ends first.
func (e *Engine) Evaluate(ctx context.Context, reqs []Request) (map[string]Verdict, error) {
	for _, req := range reqs {
		if req.PodGroup == nil {
			return nil, fmt.Errorf("request %s has no PodGroup", req.ID)
		}
	}
	select {
	case <-e.synced:
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for the scheduler cache to sync: %w", ctx.Err())
	}
	select {
	case e.slot <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("waiting for a running cycle: %w", ctx.Err())
	}
	defer func() { <-e.slot }()

	var podGroups []*v2alpha2.PodGroup
	var pods []*v1.Pod
	for _, req := range reqs {
		podGroups = append(podGroups, req.PodGroup)
		pods = append(pods, req.Pods...)
	}
	e.overlay.set(podGroups, pods)
	defer e.overlay.clear()
	e.cache.reset()

	e.cycles++
	snapshotTime := e.now()
	ssn, err := framework.OpenSession(e.cache, e.config, e.params, fmt.Sprintf("advisor-%d", e.cycles), e.mux)
	if err != nil {
		return nil, fmt.Errorf("opening session: %w", err)
	}
	defer framework.CloseSession(ssn)

	for _, action := range e.actions {
		action.Execute(ssn)
	}

	verdicts := make(map[string]Verdict, len(reqs))
	for _, req := range reqs {
		podGroupID := common_info.NewPodGroupID(req.PodGroup.Namespace, req.PodGroup.Name)
		minMember := int32(1)
		if req.PodGroup.Spec.MinMember != nil {
			minMember = *req.PodGroup.Spec.MinMember
		}
		verdicts[req.ID] = e.cache.verdictFor(ssn.ClusterInfo.PodGroupInfos[podGroupID], minMember, snapshotTime)
	}
	return verdicts, nil
}
