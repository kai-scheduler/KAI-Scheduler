// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// Package shadow runs KAI scheduling sessions that place projected jobs next to the real cluster state
// and record the outcome, without writing anything to the cluster.
package shadow

import (
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	nrtclientset "github.com/k8stopologyawareschedwg/noderesourcetopology-api/pkg/generated/clientset/versioned"
	v1 "k8s.io/api/core/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"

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

// Shadow evaluates projected jobs with the scheduler's own actions and plugins.
// Evaluations are serialized: each one owns the projected objects for the length of its session.
type Shadow struct {
	cache   *recordingCache
	overlay *overlayLister
	config  *conf.SchedulerConfiguration
	params  *conf.SchedulerParams
	actions []framework.Action
	mux     *http.ServeMux
	now     func() time.Time

	mu       sync.Mutex
	sessions int
}

func New(params Params) (*Shadow, error) {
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

	shadow := &Shadow{
		config:  params.Config,
		params:  params.SchedulerParams,
		actions: actions,
		mux:     http.NewServeMux(),
		now:     params.Now,
	}
	if shadow.now == nil {
		shadow.now = time.Now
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
			shadow.overlay = newOverlayLister(inner)
			return shadow.overlay
		},
	})
	if err != nil {
		return nil, fmt.Errorf("creating scheduler cache: %w", err)
	}
	shadow.cache = &recordingCache{Cache: innerCache}
	return shadow, nil
}

// Run starts the informers and waits for them to sync.
func (s *Shadow) Run(stopCh <-chan struct{}) {
	s.cache.Run(stopCh)
	s.cache.WaitForCacheSync(stopCh)
}

// Evaluate runs one session with the committed jobs and the candidate projected into the cluster,
// and returns the candidate's verdict. Committed jobs are expected to start soon (admitted, pods not
// yet created), so they compete in the session as pending jobs.
func (s *Shadow) Evaluate(candidate ProjectedJob, committed []ProjectedJob) (Verdict, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var podGroups []*v2alpha2.PodGroup
	var pods []*v1.Pod
	for _, job := range slices.Concat(committed, []ProjectedJob{candidate}) {
		podGroup, jobPods := job.render(s.params.SchedulerName)
		podGroups = append(podGroups, podGroup)
		pods = append(pods, jobPods...)
	}
	s.overlay.set(podGroups, pods)
	defer s.overlay.clear()
	s.cache.reset()

	s.sessions++
	ssn, err := framework.OpenSession(s.cache, s.config, s.params, fmt.Sprintf("shadow-%d", s.sessions), s.mux)
	if err != nil {
		return Verdict{}, fmt.Errorf("opening session: %w", err)
	}
	defer framework.CloseSession(ssn)

	for _, action := range s.actions {
		action.Execute(ssn)
	}
	return s.cache.verdictFor(&candidate, ssn.ClusterInfo.PodGroupInfos[candidate.PodGroupID()], s.now()), nil
}
