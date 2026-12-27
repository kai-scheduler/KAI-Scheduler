// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package allocate_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	. "go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

func waitingJob(name string, gpusPerPod float64, pods int) *jobs_fake.TestJobBasic {
	job := &jobs_fake.TestJobBasic{
		Name: name, QueueName: "queue0", Priority: constants.PriorityTrainNumber, RequiredGPUsPerTask: gpusPerPod,
	}
	for range pods {
		job.Tasks = append(job.Tasks, &tasks_fake.TestTaskBasic{State: pod_status.Pending})
	}
	return job
}

func runningJob(name, node string, gpus float64) *jobs_fake.TestJobBasic {
	job := waitingJob(name, gpus, 1)
	job.QueueName, job.Tasks[0].State, job.Tasks[0].NodeName = "queue1", pod_status.Running, node
	return job
}

// allocateJobs runs the action and returns the waiting jobs that were matched against the nodes and those that were placed.
func allocateJobs(
	t *testing.T, nodes map[string]nodes_fake.TestNodeBasic, quota float64, prepare func(ssn *framework.Session),
	jobs ...*jobs_fake.TestJobBasic,
) (ssn *framework.Session, tried, placed []string) {
	test_utils.InitTestingInfrastructure()
	ssn = test_utils.BuildSession(test_utils.TestTopologyBasic{
		Jobs: jobs, Nodes: nodes,
		Queues: []test_utils.TestQueueBasic{{Name: "queue0", DeservedGPUs: quota, GPUOverQuotaWeight: 1}, {Name: "queue1"}},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
			NumberOfCacheBinds: 100, NumberOfPipelineActions: 100,
		}},
	}, NewController(t))
	ssn.SchedulerParams.UseSchedulingSignatures = true
	if prepare != nil {
		prepare(ssn)
	}
	ssn.AddNodePreOrderFn(func(task *pod_info.PodInfo, _ []*node_info.NodeInfo) error {
		if name := ssn.ClusterInfo.PodGroupInfos[task.Job].Name; !slices.Contains(tried, name) {
			tried = append(tried, name)
		}
		return nil
	})
	allocate.New().Execute(ssn)
	for _, job := range jobs {
		if job.QueueName == "queue0" && jobByName(ssn, job.Name).GetNumActiveUsedTasks() > 0 {
			placed = append(placed, job.Name)
		}
	}
	return ssn, tried, placed
}

func jobByName(ssn *framework.Session, name string) *podgroup_info.PodGroupInfo {
	return ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", name)]
}

// explanation is what the user sees on the job and its pods, without the job's name.
func explanation(ssn *framework.Session, name string) string {
	job := jobByName(ssn, name)
	var messages []string
	for _, fitError := range job.JobFitErrors {
		messages = append(messages, fitError.Messages()...)
	}
	for uid, fitErrors := range job.TasksFitErrors {
		messages = append(messages, fmt.Sprintf("%s: %s", uid, fitErrors.Error()))
	}
	slices.Sort(messages)
	return strings.ReplaceAll(strings.Join(messages, "\n"), name, "<job>")
}

func changePods(change func(pod *v1.Pod)) func(ssn *framework.Session) {
	return func(ssn *framework.Session) {
		for _, name := range []string{"wait0", "wait1"} {
			for _, task := range jobByName(ssn, name).GetPendingTasks() {
				change(task.Pod)
			}
		}
	}
}

func TestSameJobsAreTriedOnce(t *testing.T) {
	for _, pods := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d pods", pods), func(t *testing.T) {
			run := func(signatures bool) (*framework.Session, []string, []string) {
				return allocateJobs(t, map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: pods}}, 4,
					func(ssn *framework.Session) { ssn.SchedulerParams.UseSchedulingSignatures = signatures },
					runningJob("running", "node0", 1), waitingJob("wait0", 1, pods), waitingJob("wait1", 1, pods))
			}
			ssn, tried, placed := run(true)
			assert.Equal(t, []string{"wait0"}, tried)
			assert.Empty(t, placed)

			plain, tried, _ := run(false)
			assert.Equal(t, []string{"wait0", "wait1"}, tried)
			assert.Contains(t, explanation(ssn, "wait1"), "GPUs")
			assert.Equal(t, explanation(plain, "wait1"), explanation(ssn, "wait1"))
		})
	}
}

func TestJobsThatTheSignatureDoesNotCoverAreTried(t *testing.T) {
	hostTerm := []v1.PodAffinityTerm{{TopologyKey: v1.LabelHostname}}
	tests := map[string]struct {
		gpus    float64
		pods    int
		change  func(first, second *jobs_fake.TestJobBasic)
		prepare func(ssn *framework.Session)
	}{
		"different requests": {gpus: 1, pods: 1, change: func(first, _ *jobs_fake.TestJobBasic) { first.RequiredGPUsPerTask = 2 }},
		"different queues":   {gpus: 1, pods: 1, change: func(first, _ *jobs_fake.TestJobBasic) { first.QueueName = "queue1" }},
		"gang of pods with other ports": {gpus: 1, pods: 2, change: func(first, second *jobs_fake.TestJobBasic) {
			first.Tasks[1].HostPorts, second.Tasks[1].HostPorts = []int32{80}, []int32{80}
		}},
		"gang of different pods": {gpus: 1, pods: 2, change: func(first, second *jobs_fake.TestJobBasic) {
			first.Tasks[1].RequiredGPUs, second.Tasks[1].RequiredGPUs = ptr.To(int64(2)), ptr.To(int64(2))
		}},
		"gang of pods that share GPUs": {gpus: 0.5, pods: 2},
		"parts of several GPUs": {gpus: 0.5, pods: 1, change: func(first, second *jobs_fake.TestJobBasic) {
			first.RequiredMultiFractionDevicesPerTask, second.RequiredMultiFractionDevicesPerTask = ptr.To(uint64(2)), ptr.To(uint64(2))
		}},
		"sub-groups": {gpus: 1, pods: 2, change: func(first, second *jobs_fake.TestJobBasic) {
			for _, job := range []*jobs_fake.TestJobBasic{first, second} {
				job.RootSubGroupSet = jobs_fake.DefaultSubGroup(1)
				job.RootSubGroupSet.AddPodSet(subgroup_info.NewPodSet("workers", 1, nil))
				job.Tasks[1].SubGroupName = "workers"
			}
		}},
		"extended resource through a claim": {gpus: 1, pods: 1, prepare: func(ssn *framework.Session) {
			for _, name := range []string{"wait0", "wait1"} {
				jobByName(ssn, name).GetPendingTasks()[0].ExtendedResourceClaim = &pod_info.ExtendedResourceClaim{}
			}
		}},
		"nodes with NUMA zones": {gpus: 1, pods: 1, prepare: func(ssn *framework.Session) {
			ssn.ClusterInfo.Nodes["node0"].NumaTopology = &node_info.NumaTopology{}
		}},
		"pod anti-affinity": {gpus: 1, pods: 1, prepare: changePods(func(pod *v1.Pod) {
			pod.Spec.Affinity = &v1.Affinity{PodAntiAffinity: &v1.PodAntiAffinity{RequiredDuringSchedulingIgnoredDuringExecution: hostTerm}}
		})},
		"topology spread": {gpus: 1, pods: 1, prepare: changePods(func(pod *v1.Pod) {
			pod.Spec.TopologySpreadConstraints = []v1.TopologySpreadConstraint{{
				MaxSkew: 1, TopologyKey: v1.LabelHostname, WhenUnsatisfiable: v1.DoNotSchedule,
			}}
		})},
		"volume that can tie the pod to a node": {gpus: 1, pods: 1, prepare: changePods(func(pod *v1.Pod) {
			pod.Spec.Volumes = []v1.Volume{{VolumeSource: v1.VolumeSource{CSI: &v1.CSIVolumeSource{Driver: "example.com"}}}}
		})},
		"reason that names the pod": {gpus: 1, pods: 1, prepare: func(ssn *framework.Session) {
			ssn.AddPredicateFn(func(task *pod_info.PodInfo, _ *podgroup_info.PodGroupInfo, _ *node_info.NodeInfo) error {
				return fmt.Errorf("not for %s/%s", task.Namespace, task.Name)
			})
			ssn.ClusterInfo.Nodes["node0"].IdleVector.Set(resource_info.GPUIndex, 1)
		}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			first, second := waitingJob("wait0", test.gpus, test.pods), waitingJob("wait1", test.gpus, test.pods)
			if test.change != nil {
				test.change(first, second)
			}
			_, tried, placed := allocateJobs(t, map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 2}}, 4, test.prepare,
				runningJob("running", "node0", 2), first, second)
			assert.ElementsMatch(t, []string{"wait0", "wait1"}, tried)
			assert.Empty(t, placed)
		})
	}
}

// Both pods have the same signature, but the claim of the first one needs more devices than there are.
func TestPodsWithResourceClaimsAreTried(t *testing.T) {
	test_utils.InitTestingInfrastructure()
	featuregates.SetDynamicResourcesEnabledForTest(true)
	defer featuregates.SetDynamicResourcesEnabledForTest(false)

	first, second := waitingJob("wait0", 0, 1), waitingJob("wait1", 0, 1)
	first.Namespace, second.Namespace = "test", "test"
	first.Tasks[0].ResourceClaimNames, second.Tasks[0].ResourceClaimNames = []string{"two"}, []string{"one"}
	ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
		Jobs:   []*jobs_fake.TestJobBasic{first, second},
		Nodes:  map[string]nodes_fake.TestNodeBasic{"node0": {}},
		Queues: []test_utils.TestQueueBasic{{Name: "queue0"}},
		TestDRAObjects: dra_fake.TestDRAObjects{
			DeviceClasses:  []string{"device"},
			ResourceSlices: []*dra_fake.TestResourceSlice{{Name: "slice", DeviceClassName: "device", NodeName: "node0", Count: 1}},
			ResourceClaims: []*dra_fake.TestResourceClaim{
				{Name: "two", Namespace: "test", DeviceClassName: "device", Count: 2},
				{Name: "one", Namespace: "test", DeviceClassName: "device", Count: 1},
			},
		},
		Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{NumberOfCacheBinds: 1}},
	}, NewController(t))
	ssn.SchedulerParams.UseSchedulingSignatures = true
	allocate.New().Execute(ssn)
	assert.Zero(t, ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "wait0")].GetNumActiveUsedTasks())
	assert.Equal(t, 1, ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", "wait1")].GetNumActiveUsedTasks())
}

func TestPodsRepelledByAPlacedPodAreNotRemembered(t *testing.T) {
	repelled, repels := waitingJob("wait0", 1, 1), runningJob("running", "node0", 0)
	repelled.Tasks[0].PodAffinityLabels = map[string]string{"tier": "noisy"}
	repels.Tasks[0].PodAntiAffinitySelector = map[string]string{"tier": "noisy"}
	repels.Tasks[0].PodAntiAffinityTopologyKey = v1.LabelHostname
	_, _, placed := allocateJobs(t, map[string]nodes_fake.TestNodeBasic{
		"node0": {GPUs: 1, Labels: map[string]string{v1.LabelHostname: "node0"}},
	}, 4, nil, repels, repelled, waitingJob("wait1", 1, 1))
	assert.Equal(t, []string{"wait1"}, placed)
}

func TestJobWithItsOwnReasonKeepsIt(t *testing.T) {
	for _, notReady := range []string{"wait0", "wait1"} {
		ssn, _, _ := allocateJobs(t, map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}}, 4, func(ssn *framework.Session) {
			ssn.AddPrePredicateFn(func(_ *pod_info.PodInfo, job *podgroup_info.PodGroupInfo) error {
				if job.Name == notReady {
					return errors.New("not ready")
				}
				return nil
			})
		}, runningJob("running", "node0", 1), waitingJob("wait0", 1, 1), waitingJob("wait1", 1, 1))
		for _, name := range []string{"wait0", "wait1"} {
			assert.Equal(t, name == notReady, strings.Contains(explanation(ssn, name), "not ready"))
			assert.Equal(t, name != notReady, strings.Contains(explanation(ssn, name), "GPUs"))
		}
	}
}

func TestJobsOverQuotaAreToldSo(t *testing.T) {
	first, second := waitingJob("wait0", 1, 1), waitingJob("wait1", 1, 1)
	first.Preemptibility, second.Preemptibility = enginev2alpha2.NonPreemptible, enginev2alpha2.NonPreemptible
	ssn, _, _ := allocateJobs(t, map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}}, 0, nil, first, second)
	assert.Contains(t, explanation(ssn, "wait0"), "quota")
	assert.Equal(t, explanation(ssn, "wait0"), explanation(ssn, "wait1"))
}

// Undoing the first attempt leaves a GPU idle that was not idle before.
func TestJobIsTriedWhenANodeHasMoreRoom(t *testing.T) {
	_, _, placed := allocateJobs(t, map[string]nodes_fake.TestNodeBasic{"node0": {GPUs: 1}}, 4, func(ssn *framework.Session) {
		ssn.AddPredicateFn(func(task *pod_info.PodInfo, job *podgroup_info.PodGroupInfo, node *node_info.NodeInfo) error {
			if job.Name == "wait0" {
				node.IdleVector.Set(resource_info.GPUIndex, 1)
				return errors.New("no room")
			}
			return nil
		})
		ssn.ClusterInfo.Nodes["node0"].ReleasingVector.Set(resource_info.GPUIndex, 1)
		ssn.ClusterInfo.Nodes["node0"].IdleVector.Set(resource_info.GPUIndex, 0)
	}, waitingJob("wait0", 1, 1), waitingJob("wait1", 1, 1))
	assert.Equal(t, []string{"wait1"}, placed)
}

// Once its CPU pod is placed, that pod is the one that "handsback" is charged for, and no longer its running GPU pod.
func TestJobIsTriedAfterAnotherJobHandedQuotaBack(t *testing.T) {
	sharesGPU := func(name string) *jobs_fake.TestJobBasic {
		job := waitingJob(name, 0, 1)
		job.RequiredGpuMemory, job.Preemptibility = 10240, enginev2alpha2.NonPreemptible
		return job
	}
	handsBack, last := waitingJob("handsback", 0, 2), sharesGPU("wait1")
	handsBack.Priority--
	last.Priority -= 2
	handsBack.Preemptibility, handsBack.RootSubGroupSet = enginev2alpha2.SemiPreemptible, jobs_fake.DefaultSubGroup(1)
	handsBack.RequiredCPUsPerTask = 1
	handsBack.Tasks[1] = &tasks_fake.TestTaskBasic{State: pod_status.Running, NodeName: "full", RequiredGPUs: ptr.To(int64(1))}
	_, _, placed := allocateJobs(t, map[string]nodes_fake.TestNodeBasic{
		"full": {GPUs: 1, GPUMemory: 65536}, "small": {GPUs: 1, GPUMemory: 16384},
	}, 1.2, nil, sharesGPU("wait0"), handsBack, last)
	assert.ElementsMatch(t, []string{"handsback", "wait1"}, placed)
}
