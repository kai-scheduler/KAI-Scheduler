/*
Copyright 2017 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scheduler

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/allocprobe"

	"fmt"
	"math/rand"
	"net/http"
	"time"

	nrtclientset "github.com/k8stopologyawareschedwg/noderesourcetopology-api/pkg/generated/clientset/versioned"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	schedcache "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb"
	api "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb/api"
	usagedbapi "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	kubeaischedulerver "github.com/kai-scheduler/api/client/clientset/versioned"
)

type Scheduler struct {
	cache           schedcache.Cache
	config          *conf.SchedulerConfiguration
	schedulerParams *conf.SchedulerParams
	schedulePeriod  time.Duration
	mux             *http.ServeMux
}

func NewScheduler(
	config *rest.Config,
	schedulerConf *conf.SchedulerConfiguration,
	schedulerParams *conf.SchedulerParams,
	mux *http.ServeMux,
) (*Scheduler, error) {
	configuredActions, err := conf_util.GetActionsFromConfig(schedulerConf)
	if err != nil {
		return nil, err
	}
	evictionActionNames := getEvictionActionNames(configuredActions)

	kubeClient, kubeAiSchedulerClient := newClients(config)

	nrtClient, err := nrtclientset.NewForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("Failed to create NodeResourceTopology client: %v", err)
	}

	discoveryClient, err := discovery.NewDiscoveryClientForConfig(config)
	if err != nil {
		return nil, fmt.Errorf("Failed to create discovery client: %v", err)
	}

	usageDBClient, err := getUsageDBClient(schedulerConf.UsageDBConfig)
	if err != nil {
		return nil, fmt.Errorf("error getting usage db client: %v", err)
	}

	var usageDBParams *api.UsageParams
	if schedulerConf.UsageDBConfig != nil {
		usageDBParams = schedulerConf.UsageDBConfig.GetUsageParams()
	}

	schedulerCacheParams := &schedcache.SchedulerCacheParams{
		KubeClient:                  kubeClient,
		KAISchedulerClient:          kubeAiSchedulerClient,
		NRTClient:                   nrtClient,
		UsageDBParams:               usageDBParams,
		UsageDBClient:               usageDBClient,
		SchedulerName:               schedulerParams.SchedulerName,
		NodePoolParams:              schedulerParams.PartitionParams,
		RestrictNodeScheduling:      schedulerParams.RestrictSchedulingNodes,
		DetailedFitErrors:           schedulerParams.DetailedFitErrors,
		ScheduleCSIStorage:          schedulerParams.ScheduleCSIStorage,
		FullHierarchyFairness:       schedulerParams.FullHierarchyFairness,
		NumOfStatusRecordingWorkers: schedulerParams.NumOfStatusRecordingWorkers,
		UpdatePodEvictionCondition:  schedulerParams.UpdatePodEvictionCondition,
		StuckInReleasingThreshold:   schedulerParams.StuckInReleasingThreshold,
		DiscoveryClient:             discoveryClient,
		EvictionActionNames:         evictionActionNames,
		NoActions:                   schedulerConf.NoActions(),
	}

	schedulerCache, err := schedcache.New(schedulerCacheParams)
	if err != nil {
		return nil, fmt.Errorf("Failed to create scheduler cache: %v", err)
	}

	scheduler := &Scheduler{
		config:          schedulerConf,
		schedulerParams: schedulerParams,
		cache:           schedulerCache,
		schedulePeriod:  schedulerParams.SchedulePeriod,
		mux:             mux,
	}

	return scheduler, nil
}

func getEvictionActionNames(actions []framework.Action) []string {
	actionNames := make([]string, 0, len(actions))
	for _, action := range actions {
		if framework.IsEvictionAction(action.Name()) {
			actionNames = append(actionNames, string(action.Name()))
		}
	}
	return actionNames
}

func (s *Scheduler) Run(stopCh <-chan struct{}) {
	cacheStart := time.Now()
	s.cache.Run(stopCh)
	s.cache.WaitForCacheSync(stopCh)
	allocprobe.Emit("synced", allocprobe.Fields{"elapsed": allocprobe.Since(cacheStart)})

	go func() {
		wait.Until(s.runOnce, s.schedulePeriod, stopCh)
	}()
}

func (s *Scheduler) runOnce() {
	sessionId := generateSessionID(6)
	log.InfraLogger.SetSessionID(string(sessionId))

	log.InfraLogger.V(1).Infof("Start scheduling ...")
	scheduleStartTime := time.Now()
	defer log.InfraLogger.V(1).Infof("End scheduling ...")

	defer metrics.UpdateE2eDuration(scheduleStartTime)

	ssn, err := framework.OpenSession(s.cache, s.config, s.schedulerParams, sessionId, s.mux)
	if err != nil {
		log.InfraLogger.Errorf("Error while opening session, will try again next cycle. \nCause: %+v", err)
		return
	}
	session := string(sessionId)
	tracePhase := func(phase string, start time.Time) {
		counts := map[string]int{"nodes": len(ssn.ClusterInfo.Nodes), "jobs": len(ssn.ClusterInfo.PodGroupInfos)}
		for _, job := range ssn.ClusterInfo.PodGroupInfos {
			if job.IsReadyForScheduling() {
				counts["readyJobs"]++
			}
			for _, p := range job.GetAllPodsMap() {
				counts[p.Status.String()]++
			}
		}
		allocprobe.Phase(session, phase, start, counts)
	}
	tracePhase("open", scheduleStartTime)
	defer func() {
		start := time.Now()
		framework.CloseSession(ssn)
		allocprobe.Phase(session, "close", start, nil)
	}()

	actions, _ := conf_util.GetActionsFromConfig(s.config)
	for _, action := range actions {
		log.InfraLogger.SetAction(string(action.Name()))
		metrics.SetCurrentAction(string(action.Name()))
		actionStartTime := time.Now()
		action.Execute(ssn)
		metrics.UpdateActionDuration(string(action.Name()), metrics.Duration(actionStartTime))
		tracePhase(string(action.Name()), actionStartTime)
	}
	log.InfraLogger.RemoveActionLogger()
}

func newClients(config *rest.Config) (kubernetes.Interface, kubeaischedulerver.Interface) {
	k8cClientConfig := rest.CopyConfig(config)

	// Force protobuf serialization for k8s built-in resources
	k8cClientConfig.AcceptContentTypes = "application/vnd.kubernetes.protobuf"
	k8cClientConfig.ContentType = "application/vnd.kubernetes.protobuf"
	return kubernetes.NewForConfigOrDie(k8cClientConfig), kubeaischedulerver.NewForConfigOrDie(config)
}

func getUsageDBClient(dbConfig *usagedbapi.UsageDBConfig) (usagedbapi.Interface, error) {
	resolver := usagedb.NewClientResolver(nil)
	return resolver.GetClient(dbConfig)
}

func generateSessionID(l int) string {
	str := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	bytes := []byte(str)
	var result []byte
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	for range l {
		result = append(result, bytes[r.Intn(len(bytes))])
	}

	return string(result)
}
