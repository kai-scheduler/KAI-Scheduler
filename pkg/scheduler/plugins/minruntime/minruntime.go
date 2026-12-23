// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package minruntime

import (
	"slices"
	"time"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/queue_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	defaultReclaimMinRuntimeConfig       = "defaultReclaimMinRuntime"
	defaultPreemptMinRuntimeConfig       = "defaultPreemptMinRuntime"
	defaultConsolidationMinRuntimeConfig = "defaultConsolidationMinRuntime"
	reclaimResolveMethod                 = "reclaimResolveMethod"
	resolveMethodLCA                     = "lca"
	resolveMethodQueue                   = "queue"
)

type minruntimePlugin struct {
	defaultReclaimMinRuntime       metav1.Duration
	defaultPreemptMinRuntime       metav1.Duration
	defaultConsolidationMinRuntime *metav1.Duration
	reclaimResolveMethod           string
	queues                         map[common_info.QueueID]*queue_info.QueueInfo
	snapshotTime                   time.Time

	resolver *resolver
}

func parseMinRuntime(arguments framework.PluginArguments, minRuntimeConfig string) metav1.Duration {
	minRuntime, err := arguments.GetDuration(minRuntimeConfig, 0*time.Second)
	if err != nil {
		log.InfraLogger.Errorf("Failed to parse %v as duration: %v, using default value 0s", minRuntimeConfig, err)
		return metav1.Duration{Duration: 0 * time.Second}
	}
	if minRuntime < 0 {
		log.InfraLogger.Errorf("Parsed %v (%v) is negative, using default value 0s", minRuntimeConfig, minRuntime)
		return metav1.Duration{Duration: 0 * time.Second}
	}
	return metav1.Duration{Duration: minRuntime}
}

func New(arguments framework.PluginArguments) framework.Plugin {
	plugin := &minruntimePlugin{}

	plugin.defaultReclaimMinRuntime = parseMinRuntime(arguments, defaultReclaimMinRuntimeConfig)
	plugin.defaultPreemptMinRuntime = parseMinRuntime(arguments, defaultPreemptMinRuntimeConfig)
	if _, configured := arguments[defaultConsolidationMinRuntimeConfig]; configured {
		duration := parseMinRuntime(arguments, defaultConsolidationMinRuntimeConfig)
		plugin.defaultConsolidationMinRuntime = &duration
	}

	validResolveMethods := []string{resolveMethodLCA, resolveMethodQueue}
	plugin.reclaimResolveMethod = arguments[reclaimResolveMethod]
	if len(plugin.reclaimResolveMethod) == 0 {
		plugin.reclaimResolveMethod = resolveMethodLCA
	}
	if !slices.Contains(validResolveMethods, plugin.reclaimResolveMethod) {
		log.InfraLogger.Errorf("Invalid reclaim resolve method %v, using default value %v", plugin.reclaimResolveMethod, resolveMethodLCA)
		plugin.reclaimResolveMethod = resolveMethodLCA
	}
	return plugin
}

func (mr *minruntimePlugin) Name() string {
	return "minruntime"
}

func (mr *minruntimePlugin) OnSessionOpen(ssn *framework.Session) {
	ssn.AddReclaimVictimFilterFn(mr.reclaimFilterFn)
	ssn.AddPreemptVictimFilterFn(mr.preemptFilterFn)
	ssn.AddConsolidationVictimFilterFn(mr.consolidationFilterFn)
	ssn.AddReclaimScenarioValidatorFn(mr.reclaimScenarioValidatorFn)
	ssn.AddPreemptScenarioValidatorFn(mr.preemptScenarioValidatorFn)
	mr.queues = ssn.ClusterInfo.Queues
	mr.snapshotTime = ssn.ClusterInfo.SnapshotTime
	mr.resolver = NewResolver(mr.queues, mr.defaultPreemptMinRuntime, mr.defaultReclaimMinRuntime, mr.defaultConsolidationMinRuntime)
}

func (mr *minruntimePlugin) OnSessionClose(ssn *framework.Session) {
	mr.queues = nil
	mr.resolver = nil
}

func (mr *minruntimePlugin) reclaimFilterFn(pendingJob *podgroup_info.PodGroupInfo, victim *podgroup_info.PodGroupInfo) bool {
	// always return true for elastic jobs, they are checked in scenario validator
	if victim.IsElastic() {
		return true
	}
	return !mr.isReclaimMinRuntimeProtected(pendingJob, victim)
}

func (mr *minruntimePlugin) preemptFilterFn(pendingJob *podgroup_info.PodGroupInfo, victim *podgroup_info.PodGroupInfo) bool {
	// always return true for elastic jobs, they are checked in scenario validator
	if victim.IsElastic() {
		return true
	}
	return !mr.isPreemptMinRuntimeProtected(pendingJob, victim)
}

func (mr *minruntimePlugin) consolidationFilterFn(pendingJob *podgroup_info.PodGroupInfo, victim *podgroup_info.PodGroupInfo) bool {
	if victim.LastStartTimestamp == nil || victim.LastStartTimestamp.IsZero() {
		return true
	}
	minRuntime, err := mr.resolver.getConsolidationMinRuntime(mr.reclaimResolveMethod, mr.queues[pendingJob.Queue], mr.queues[victim.Queue])
	if err != nil {
		log.InfraLogger.Errorf("Failed to get consolidation min runtime for victim %v: %v", victim.NamespacedName, err)
	}
	return !mr.isWithinMinRuntime(*victim.LastStartTimestamp, minRuntime.Duration)
}

func (mr *minruntimePlugin) reclaimScenarioValidatorFn(scenario api.ScenarioInfo) bool {
	reclaimer := scenario.GetPreemptor()
	for _, victimInfo := range scenario.GetVictims() {
		if !victimInfo.Job.IsElastic() {
			continue
		}
		protected := mr.isReclaimMinRuntimeProtected(reclaimer, victimInfo.Job)
		if !protected {
			continue
		}

		if !validVictimForMinAvailable(victimInfo) {
			return false
		}
	}
	return true
}

func (mr *minruntimePlugin) preemptScenarioValidatorFn(scenario api.ScenarioInfo) bool {
	preemptor := scenario.GetPreemptor()
	for _, victimInfo := range scenario.GetVictims() {
		if !victimInfo.Job.IsElastic() {
			continue
		}
		protected := mr.isPreemptMinRuntimeProtected(preemptor, victimInfo.Job)
		if !protected {
			continue
		}

		if !validVictimForMinAvailable(victimInfo) {
			return false
		}
	}
	return true
}

func (mr *minruntimePlugin) isReclaimMinRuntimeProtected(pendingJob *podgroup_info.PodGroupInfo, victim *podgroup_info.PodGroupInfo) bool {
	pendingQueue := mr.queues[pendingJob.Queue]
	victimQueue := mr.queues[victim.Queue]

	minRuntime, err := mr.resolver.getReclaimMinRuntime(mr.reclaimResolveMethod, pendingQueue, victimQueue)
	if err != nil {
		log.InfraLogger.Errorf("Failed to get reclaim min runtime for pending job %v and victim %v: %v", pendingJob.NamespacedName, victim.NamespacedName, err)
		minRuntime = mr.defaultReclaimMinRuntime
	}

	// If the victim's last start time plus minimum runtime is greater than the snapshot time,
	// the victim is protected from reclaim
	if victim.LastStartTimestamp != nil && !victim.LastStartTimestamp.IsZero() {
		return mr.isWithinMinRuntime(*victim.LastStartTimestamp, minRuntime.Duration)
	}
	return false
}

func (mr *minruntimePlugin) isPreemptMinRuntimeProtected(_ *podgroup_info.PodGroupInfo, victim *podgroup_info.PodGroupInfo) bool {
	victimQueue := mr.queues[victim.Queue]

	minRuntime, err := mr.resolver.getPreemptMinRuntime(victimQueue)
	if err != nil {
		log.InfraLogger.Errorf("Failed to get preempt min runtime for victim %v: %v", victim.NamespacedName, err)
		minRuntime = mr.defaultPreemptMinRuntime
	}

	// If the victim's last start time plus minimum runtime is greater than the snapshot time,
	// the victim is protected from preemption
	if victim.LastStartTimestamp != nil && !victim.LastStartTimestamp.IsZero() {
		return mr.isWithinMinRuntime(*victim.LastStartTimestamp, minRuntime.Duration)
	}

	return false
}

// isWithinMinRuntime reports whether a job that started at startTime has run for less than minRuntime. A job allocated
// in a live session starts after the snapshot time. Its runtime is zero, so that a zero minRuntime does not protect it.
func (mr *minruntimePlugin) isWithinMinRuntime(startTime time.Time, minRuntime time.Duration) bool {
	return max(mr.snapshotTime.Sub(startTime), 0) < minRuntime
}

func validVictimForMinAvailable(victimInfo *api.VictimInfo) bool {
	numVictimTasksPerSubGroup := map[string]int32{}
	for _, task := range victimInfo.Tasks {
		subGroupName := podgroup_info.DefaultSubGroup
		if task.SubGroupName != "" {
			subGroupName = task.SubGroupName
		}
		numVictimTasksPerSubGroup[subGroupName]++
	}

	numCurrentlyRunningSubGroup := map[string]int32{}
	for subGroupName := range numVictimTasksPerSubGroup {
		numCurrentlyRunningSubGroup[subGroupName] = int32(victimInfo.Job.GetAllPodSets()[subGroupName].GetNumActiveUsedTasks())
	}

	for subGroupName, numVictims := range numVictimTasksPerSubGroup {
		subGroupCurrentlyRunning := numCurrentlyRunningSubGroup[subGroupName]
		if victimInfo.Job.GetAllPodSets()[subGroupName].GetMinAvailable() > subGroupCurrentlyRunning-numVictims {
			return false
		}
	}
	return true
}
