// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package test_utils

import (
	"context"
	"flag"
	"fmt"
	"strconv"
	"testing"
	"time"

	// lint:ignore ST1001 we want to use gomock here
	. "go.uber.org/mock/gomock"
	"golang.org/x/exp/slices"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes/fake"

	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	kaiv1alpha1 "github.com/kai-scheduler/api/kai/v1alpha1"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

var SchedulerVerbosity = flag.String("vv", "", "Scheduler's verbosity")

type TestTopologyBasic struct {
	Name string
	Jobs []*jobs_fake.TestJobBasic

	Nodes                    map[string]nodes_fake.TestNodeBasic
	Queues                   []TestQueueBasic
	Departments              []TestDepartmentBasic
	DisableDefaultDepartment bool // When true, allows n-level queue hierarchies using only the Queues field
	JobExpectedResults       map[string]TestExpectedResultBasic
	TaskExpectedResults      map[string]TestExpectedResultBasic
	ExpectedNodesResources   map[string]TestExpectedNodesResources
	Mocks                    *TestMock

	dra_fake.TestDRAObjects
	Topologies []*kaiv1alpha1.Topology

	DeferredResizePreemption bool
}

type TestMock struct {
	CacheRequirements *CacheMocking
	Cache             *cache.Cache
	GPUMetric         *GPUMetricMocks
	SchedulerConf     *conf.SchedulerConfiguration
}

type CacheMocking struct {
	NumberOfCacheBinds             int
	NumberOfCacheEvictions         int
	NumberOfPodGroupEvictionEvents int
	NumberOfPipelineActions        int
}

type GPUMetricMocks struct {
	ActiveGPUs []int
}

type TestQueueBasic struct {
	Name                        string
	Priority                    *int
	DeservedGPUs                float64
	DeservedCPUs                *float64
	DeservedMemory              *float64
	MaxAllowedGPUs              float64
	MaxAllowedCPUs              *float64
	MaxAllowedMemory            *float64
	GPUOverQuotaWeight          float64
	ParentQueue                 string
	InteractiveTimeoutInMinutes int64
	ReclaimMinRuntime           *metav1.Duration
	ConsolidationMinRuntime     *metav1.Duration
	UseOnlyFreeCPUResources     bool
	V1                          bool
}

type TestDepartmentBasic struct {
	Name             string
	DeservedGPUs     float64
	MaxAllowedGPUs   float64
	MaxAllowedCPUs   *float64
	MaxAllowedMemory *float64
}

type TestSessionConfig struct {
	Config                *conf.SchedulerConfiguration
	Plugins               []conf.Tier
	CachePlugins          map[string]bool
	ScenarioSearchBudgets *kaiv1.ScenarioSearchBudgets
}

type TestExpectedResultBasic struct {
	NodeName                    string
	GPUsRequired                float64
	GPUsAccepted                float64
	MilliCpuRequired            float64
	MemoryRequired              float64
	Status                      pod_status.PodStatus
	GPUGroups                   []string
	DontValidateGPUGroup        bool
	LastStartTimestampOlderThan *time.Duration
	ExpectedErrorMessage        string
	// NUMAZones, when non-nil, asserts the task's resulting NUMA placement zone indices
	// (order-insensitive). An empty (non-nil) slice asserts the task has no NUMA placement.
	NUMAZones []int
}

type TestExpectedNodesResources struct {
	ReleasingGPUs float64
	IdleGPUs      float64
	// NUMAZonesAvailable, when non-nil, asserts each zone's per-resource Available ledger after
	// scheduling: zone index to resource name to quantity string.
	NUMAZonesAvailable map[int]map[v1.ResourceName]string
}

func MatchExpectedAndRealTasks(t *testing.T, testNumber int, testMetadata TestTopologyBasic, ssn *framework.Session) {
	if err := ssn.FlushActions(context.Background()); err != nil {
		t.Fatalf("session finalization failed: %v", err)
	}

	groupMatcher := newGPUGroupMatcher()
	jobIDsByName := map[string][]common_info.PodGroupID{}
	for _, job := range testMetadata.Jobs {
		jobIDsByName[job.Name] = append(jobIDsByName[job.Name], common_info.NewPodGroupID(job.Namespace, job.Name))
	}

	for jobName, jobExpectedResult := range testMetadata.JobExpectedResults {
		var sumOfJobRequestedGPU, sumOfJobRequestedMillisCpu, sumOfJobRequestedMemory, sumOfAcceptedGpus float64
		jobID := common_info.PodGroupID(jobName)
		ids := jobIDsByName[jobName]
		if len(ids) > 1 {
			t.Errorf("Job name %q is ambiguous; expected results must use namespaced PodGroup IDs", jobName)
			continue
		}
		if len(ids) == 1 {
			jobID = ids[0]
		}
		job, found := ssn.ClusterInfo.PodGroupInfos[jobID]
		if !found {
			t.Errorf("Test number: %d, name: %s, has failed. Couldn't find job: %s for expected tasks.", testNumber, testMetadata.Name, jobName)
			continue
		}
		for _, taskInfo := range job.GetAllPodsMap() {

			if taskInfo.Status != jobExpectedResult.Status {
				t.Errorf("Test number: %d, name: %s, has failed. Task name: %s, actual uses status: %s, was expecting status: %s", testNumber, testMetadata.Name, taskInfo.Name, taskInfo.Status, jobExpectedResult.Status)
				if jobExpectedResult.Status == pod_status.Running {
					t.Errorf("%v", job.JobFitErrors)
					t.Errorf("%v", job.TasksFitErrors)
				}
			}

			if len(jobExpectedResult.NodeName) > 0 && taskInfo.NodeName != jobExpectedResult.NodeName {
				t.Errorf("Test number: %d, name: %s, has failed. Task name: %s, actual uses node: %s, was expecting node: %s", testNumber, testMetadata.Name, taskInfo.Name, taskInfo.NodeName, jobExpectedResult.NodeName)
			}

			if jobExpectedResult.NUMAZones != nil && !sameZoneIndices(taskInfo.NUMAPlacement.ZoneIndices(), jobExpectedResult.NUMAZones) {
				t.Errorf("Test number: %d, name: %s, has failed. Task name: %s, actual NUMA zones: %v, was expecting zones: %v", testNumber, testMetadata.Name, taskInfo.Name, taskInfo.NUMAPlacement.ZoneIndices(), jobExpectedResult.NUMAZones)
			}

			sumOfJobRequestedGPU += taskInfo.GpuRequirement.GPUs()
			sumOfJobRequestedMillisCpu += taskInfo.ResReqVector.Get(resource_info.CPUIndex)
			sumOfJobRequestedMemory += taskInfo.ResReqVector.Get(resource_info.MemoryIndex)
			sumOfAcceptedGpus += taskInfo.AcceptedGpuRequirement.GPUs()

			if pod_status.IsActiveUsedStatus(taskInfo.Status) &&
				!jobExpectedResult.DontValidateGPUGroup &&
				taskInfo.IsSharedGPUAllocation() {
				if err := groupMatcher.match(taskInfo.NodeName, taskInfo.GPUGroupIDs(), jobExpectedResult.GPUGroups); err != nil {
					t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, %v",
						testNumber, testMetadata.Name, taskInfo.Name, err)
				}
			}
		}

		if pod_status.AllocatedStatus(jobExpectedResult.Status) {
			if job.LastStartTimestamp == nil {
				t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual last start timestamp is not set expecting pod_status.%v", testNumber, testMetadata.Name, jobName, jobExpectedResult.Status.String())
			} else if jobExpectedResult.LastStartTimestampOlderThan != nil {
				now := time.Now()
				if now.Sub(*job.LastStartTimestamp) < *jobExpectedResult.LastStartTimestampOlderThan {
					t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual last start timestamp is not older than %v", testNumber, testMetadata.Name, jobName,
						*jobExpectedResult.LastStartTimestampOlderThan)
				}
			}
		}

		if sumOfAcceptedGpus != jobExpectedResult.GPUsAccepted && jobExpectedResult.GPUsAccepted != 0 {
			t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual accept GPUs: %v, was expecting GPUs: %v", testNumber, testMetadata.Name, jobName, sumOfAcceptedGpus, jobExpectedResult.GPUsAccepted)
		}
		if sumOfJobRequestedGPU != jobExpectedResult.GPUsRequired {
			t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual uses  GPUs: %v, was expecting GPUs: %v", testNumber, testMetadata.Name, jobName, sumOfJobRequestedGPU, jobExpectedResult.GPUsRequired)
		}
		if jobExpectedResult.MilliCpuRequired != 0 && sumOfJobRequestedMillisCpu != jobExpectedResult.MilliCpuRequired {
			t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual uses MilliCpu: %v, was expecting MilliCpu: %v", testNumber, testMetadata.Name, jobName, sumOfJobRequestedMillisCpu, jobExpectedResult.MilliCpuRequired)
		}
		if jobExpectedResult.MemoryRequired != 0 && sumOfJobRequestedMemory != jobExpectedResult.MemoryRequired {
			t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual uses Memory: %v, was expecting Memory: %v", testNumber, testMetadata.Name, jobName, sumOfJobRequestedMemory, jobExpectedResult.MemoryRequired)
		}

		// Validate expected error message for jobs that didn't get allocated
		if len(jobExpectedResult.ExpectedErrorMessage) > 0 {
			if len(job.JobFitErrors) == 0 {
				t.Errorf("Test number: %d, name: %s, has failed. Job: %s expected error message but got no fit errors", testNumber, testMetadata.Name, jobName)
			} else {
				actualErrorMessage := common_info.JobFitErrorsToDetailedMessage(job.JobFitErrors)
				if actualErrorMessage != jobExpectedResult.ExpectedErrorMessage {
					t.Errorf("Test number: %d, name: %s, has failed. Job: %s\nExpected error message:\n%s\nActual error message:\n%s",
						testNumber, testMetadata.Name, jobName, jobExpectedResult.ExpectedErrorMessage, actualErrorMessage)
				}
			}
		}
	}

	if len(testMetadata.TaskExpectedResults) > 0 {
		for jobId, job := range ssn.ClusterInfo.PodGroupInfos {
			for taskId, task := range ssn.ClusterInfo.PodGroupInfos[jobId].GetAllPodsMap() {
				taskExpectedResult, found := testMetadata.TaskExpectedResults[string(taskId)]
				if !found {
					continue
				}

				if task.Status != taskExpectedResult.Status {
					t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual uses status: %v, "+
						"was expecting status: %v", testNumber, testMetadata.Name, taskId, task.Status,
						taskExpectedResult.Status.String())
				}

				if len(taskExpectedResult.NodeName) > 0 && task.NodeName != taskExpectedResult.NodeName {
					t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual uses node: %v, "+
						"was expecting node: %v", testNumber, testMetadata.Name, taskId, task.NodeName,
						taskExpectedResult.NodeName)
				}

				acceptedGPUs := task.AcceptedGpuRequirement.GPUs()
				if taskExpectedResult.GPUsAccepted != 0 && acceptedGPUs != taskExpectedResult.GPUsAccepted {
					t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual accept GPUs: %v, "+
						"was expecting GPUs: %v", testNumber, testMetadata.Name, taskId, acceptedGPUs,
						taskExpectedResult.GPUsAccepted)
				}

				requestedGPUs := task.GpuRequirement.GPUs()
				if requestedGPUs != taskExpectedResult.GPUsRequired {
					t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual uses  GPUs: %v, "+
						"was expecting GPUs: %v", testNumber, testMetadata.Name, taskId, requestedGPUs,
						taskExpectedResult.GPUsRequired)
				}

				requestedMilliCPUs := task.ResReqVector.Get(resource_info.CPUIndex)
				if taskExpectedResult.MilliCpuRequired != 0 && requestedMilliCPUs != taskExpectedResult.MilliCpuRequired {
					t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual uses MilliCpu: %v, "+
						"was expecting MilliCpu: %v", testNumber, testMetadata.Name, taskId, requestedMilliCPUs,
						taskExpectedResult.MilliCpuRequired)
				}

				requestedMemory := task.ResReqVector.Get(resource_info.MemoryIndex)
				if taskExpectedResult.MemoryRequired != 0 && requestedMemory != taskExpectedResult.MemoryRequired {
					t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual uses Memory: %v, "+
						"was expecting Memory: %v", testNumber, testMetadata.Name, taskId, requestedMemory,
						taskExpectedResult.MemoryRequired)
				}

				if pod_status.AllocatedStatus(taskExpectedResult.Status) {
					if job.LastStartTimestamp == nil {
						t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual last start timestamp is not set expecting pod_status.%v", testNumber, testMetadata.Name, taskId, taskExpectedResult.Status.String())
					} else if taskExpectedResult.LastStartTimestampOlderThan != nil {
						now := time.Now()
						if now.Sub(*job.LastStartTimestamp) < *taskExpectedResult.LastStartTimestampOlderThan {
							t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, actual last start timestamp is not older than %v", testNumber, testMetadata.Name, taskId,
								*taskExpectedResult.LastStartTimestampOlderThan)
						}
					}
				}

				if pod_status.IsActiveUsedStatus(task.Status) &&
					!taskExpectedResult.DontValidateGPUGroup &&
					task.IsSharedGPUAllocation() {
					if err := groupMatcher.match(task.NodeName, task.GPUGroupIDs(), taskExpectedResult.GPUGroups); err != nil {
						t.Errorf("Test number: %d, name: %v, has failed. Task name: %v, %v",
							testNumber, testMetadata.Name, taskId, err)
					}
				}

			}
		}
	}

	for nodeName, nodeExpectedResources := range testMetadata.ExpectedNodesResources {
		ssnNode, found := ssn.ClusterInfo.Nodes[nodeName]
		if !found {
			t.Errorf("Test number: %d, name: %v, has failed. Couldn't find node: %v for expected nodes resources.", testNumber, testMetadata.Name, nodeName)
			continue
		}

		gpuIdx := resource_info.GPUIndex
		if nodeExpectedResources.ReleasingGPUs != ssnNode.ReleasingVector.Get(gpuIdx) {
			t.Errorf("Test number: %d, name: %v, has failed. Node name: %v, actual Releasing GPUs: %v, was expecting Releasing GPUs: %v", testNumber, testMetadata.Name, nodeName, ssnNode.ReleasingVector.Get(gpuIdx), nodeExpectedResources.ReleasingGPUs)
		}

		if nodeExpectedResources.IdleGPUs != ssnNode.IdleVector.Get(gpuIdx) {
			t.Errorf("Test number: %d, name: %v, has failed. Node name: %v, actual Idle GPUs: %v, was expecting Idle GPUs: %v", testNumber, testMetadata.Name, nodeName, ssnNode.IdleVector.Get(gpuIdx), nodeExpectedResources.IdleGPUs)
		}

		matchNUMAZonesAvailable(t, testNumber, testMetadata.Name, nodeName, ssnNode, nodeExpectedResources.NUMAZonesAvailable)
	}
}

// gpuGroupMatcher checks which tasks share a GPU on each node. Labels are placeholders, since new
// groups get generated IDs; tasks without labels are skipped.
type gpuGroupMatcher struct {
	labelToGroup map[string]map[string]string
	groupToLabel map[string]map[string]string
}

func newGPUGroupMatcher() *gpuGroupMatcher {
	return &gpuGroupMatcher{
		labelToGroup: map[string]map[string]string{},
		groupToLabel: map[string]map[string]string{},
	}
}

func (m *gpuGroupMatcher) match(nodeName string, actual, expected []string) error {
	if len(expected) == 0 {
		return nil
	}
	if len(actual) != len(expected) {
		return fmt.Errorf("running on GPU groups: %v, was expecting GPU group labels: %v", actual, expected)
	}
	if m.labelToGroup[nodeName] == nil {
		m.labelToGroup[nodeName] = map[string]string{}
		m.groupToLabel[nodeName] = map[string]string{}
	}
	for i, label := range expected {
		group := actual[i]
		if knownGroup, found := m.labelToGroup[nodeName][label]; found && knownGroup != group {
			return fmt.Errorf("on node %v GPU group label %s is GPU group %s for another task, "+
				"but this task got GPU group %s", nodeName, label, knownGroup, group)
		}
		if knownLabel, found := m.groupToLabel[nodeName][group]; found && knownLabel != label {
			return fmt.Errorf("on node %v GPU group %s has label %s for another task, "+
				"but this task expected label %s", nodeName, group, knownLabel, label)
		}
		m.labelToGroup[nodeName][label] = group
		m.groupToLabel[nodeName][group] = label
	}
	return nil
}

// sameZoneIndices reports whether two zone-index slices hold the same indices, ignoring order.
func sameZoneIndices(got, want []int) bool {
	gotSorted := append([]int(nil), got...)
	wantSorted := append([]int(nil), want...)
	slices.Sort(gotSorted)
	slices.Sort(wantSorted)
	return slices.Equal(gotSorted, wantSorted)
}

func matchNUMAZonesAvailable(
	t *testing.T, testNumber int, testName, nodeName string,
	ssnNode *node_info.NodeInfo, expected map[int]map[v1.ResourceName]string,
) {
	if expected == nil {
		return
	}
	if ssnNode.NumaTopology == nil {
		t.Errorf("Test number: %d, name: %v, has failed. Node %v has no NumaTopology but NUMAZonesAvailable was expected", testNumber, testName, nodeName)
		return
	}
	for zoneIndex, resources := range expected {
		if zoneIndex < 0 || zoneIndex >= len(ssnNode.NumaTopology.Zones) {
			t.Errorf("Test number: %d, name: %v, has failed. Node %v zone index %d out of range (%d zones)", testNumber, testName, nodeName, zoneIndex, len(ssnNode.NumaTopology.Zones))
			continue
		}
		zone := ssnNode.NumaTopology.Zones[zoneIndex]
		vectorMap := ssnNode.NumaTopology.VectorMap
		for name, want := range resources {
			expected := resource_info.NewResourceVectorFromResourceList(v1.ResourceList{name: resource.MustParse(want)}, vectorMap)
			idx := vectorMap.GetIndex(name)
			if idx < 0 {
				t.Errorf("Test number: %d, name: %v, has failed. Node %v zone %d resource %v missing from vector map", testNumber, testName, nodeName, zoneIndex, name)
				continue
			}
			if zone.Available.Get(idx) != expected.Get(idx) {
				t.Errorf("Test number: %d, name: %v, has failed. Node %v zone %d resource %v: actual Available %v, was expecting %v", testNumber, testName, nodeName, zoneIndex, name, zone.Available.Get(idx), want)
			}
		}
	}
}

func GetTestCacheMock(
	controller *Controller, testMocks *TestMock, additionalObjects []runtime.Object,
	clusterPodAffinityInfo *cache.K8sClusterPodAffinityInfo,
) *cache.MockCache {
	cacheMock := cache.NewMockCache(controller)
	cacheRequirements := &CacheMocking{}
	if testMocks != nil {
		cacheRequirements = testMocks.CacheRequirements
	}

	if cacheRequirements.NumberOfCacheBinds != 0 {
		cacheMock.EXPECT().PreBind(Any()).MaxTimes(cacheRequirements.NumberOfCacheBinds)
		cacheMock.EXPECT().PrepareBindRequest(Any(), Any(), Any(), Any()).DoAndReturn(func(task *pod_info.PodInfo, node string, annotations map[string]string, numa cache.NUMAPrediction) *schedulingv1alpha2.BindRequest {
			return &schedulingv1alpha2.BindRequest{ObjectMeta: metav1.ObjectMeta{Name: task.Name, Namespace: task.Namespace}, Spec: schedulingv1alpha2.BindRequestSpec{PodName: task.Name, SelectedNode: node}}
		}).MaxTimes(cacheRequirements.NumberOfCacheBinds)
		cacheMock.EXPECT().CreateBindRequest(Any(), Any()).DoAndReturn(func(_ context.Context, request *schedulingv1alpha2.BindRequest) (*schedulingv1alpha2.BindRequest, error) {
			return request.DeepCopy(), nil
		}).MaxTimes(cacheRequirements.NumberOfCacheBinds)
		cacheMock.EXPECT().PublishBindRequest(Any()).Return(nil).MaxTimes(cacheRequirements.NumberOfCacheBinds)
		cacheMock.EXPECT().FinalizeBindRequest(Any(), Any(), Any()).Return(nil).MaxTimes(cacheRequirements.NumberOfCacheBinds)
	}

	fakeClient := fake.NewSimpleClientset(additionalObjects...)
	cacheMock.EXPECT().KubeClient().AnyTimes().Return(fakeClient)

	informerFactory := informers.NewSharedInformerFactory(cacheMock.KubeClient(), 0)

	informerFactory.Resource().V1().ResourceClaims().Informer()
	informerFactory.Resource().V1().ResourceSlices().Informer()
	informerFactory.Resource().V1().DeviceClasses().Informer()

	ctx := context.Background()
	informerFactory.Start(ctx.Done())
	informerFactory.WaitForCacheSync(ctx.Done())

	cacheMock.EXPECT().KubeInformerFactory().AnyTimes().Return(informerFactory)
	cacheMock.EXPECT().SnapshotSharedLister().AnyTimes().Return(clusterPodAffinityInfo)

	k8sPlugins := k8splugins.InitializeInternalPlugins(
		cacheMock.KubeClient(), cacheMock.KubeInformerFactory(), cacheMock.SnapshotSharedLister(),
	)
	cacheMock.EXPECT().InternalK8sPlugins().AnyTimes().Return(k8sPlugins)

	if cacheRequirements.NumberOfCacheEvictions != 0 {
		cacheMock.EXPECT().DeletePod(Any(), Any()).Return(nil).MaxTimes(cacheRequirements.NumberOfCacheEvictions)
		cacheMock.EXPECT().FinalizeEviction(Any(), Any(), Any(), Any()).
			Return(nil).MaxTimes(cacheRequirements.NumberOfCacheEvictions)
	}

	if cacheRequirements.NumberOfPodGroupEvictionEvents != 0 {
		cacheMock.EXPECT().RecordPodGroupEvictionEvent(Any(), Any()).
			Times(cacheRequirements.NumberOfPodGroupEvictionEvents)
	} else {
		cacheMock.EXPECT().RecordPodGroupEvictionEvent(Any(), Any()).AnyTimes()
	}

	if cacheRequirements.NumberOfPipelineActions != 0 {
		cacheMock.EXPECT().TaskPipelined(Any(), Any()).
			MaxTimes(cacheRequirements.NumberOfPipelineActions)
	}

	helpersMock := k8s_utils.NewMockInterface(controller)
	k8s_utils.Helpers = helpersMock
	helpersMock.EXPECT().PatchPodAnnotationsAndLabelsInterface(Any(), Any(), Any(), Any()).Return(nil).AnyTimes()

	return cacheMock
}

func CreateFloat64Pointer(x float64) *float64 {
	return &x
}

func InitTestingInfrastructure() {
	actions.InitDefaultActions()
	plugins.InitDefaultPlugins()

	if *SchedulerVerbosity != "" {
		verbosity, err := strconv.Atoi(*SchedulerVerbosity)
		if err == nil {
			if err := log.InitLoggers(verbosity, false); err != nil {
				fmt.Printf("Failed to initialize loggers: %v", err)
			}
		}
	}
}
