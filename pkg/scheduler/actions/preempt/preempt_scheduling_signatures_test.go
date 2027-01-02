// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package preempt_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/nodes_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// In each case the first job can't be placed even with preemption, and the second one can. The second job must not be
// skipped because of the first.
func TestPreemptAfterFailedJobWithOtherConstraints(t *testing.T) {
	test_utils.InitTestingInfrastructure()

	type changeJob func(job *jobs_fake.TestJobBasic)
	gpus := func(count float64) changeJob {
		return func(job *jobs_fake.TestJobBasic) { job.RequiredGPUsPerTask = count }
	}
	mig := func(legacy bool) changeJob {
		return func(job *jobs_fake.TestJobBasic) {
			job.RequiredGPUsPerTask, job.Tasks[0].IsLegacyMigTask = 0, legacy
			job.Tasks[0].RequiredMigInstances = map[v1.ResourceName]int{"nvidia.com/mig-1g.5gb": 1}
		}
	}
	subGroups := func(minimum int32) changeJob {
		return func(job *jobs_fake.TestJobBasic) {
			job.RootSubGroupSet = subgroup_info.NewSubGroupSet(subgroup_info.RootSubGroupSetName, nil)
			job.RootSubGroupSet.SetMinSubGroup(&minimum)
			job.Tasks = nil
			for _, name := range []string{"a", "b"} {
				job.RootSubGroupSet.AddPodSet(subgroup_info.NewPodSet(name, 1, nil))
				job.Tasks = append(job.Tasks, &tasks_fake.TestTaskBasic{State: pod_status.Pending, SubGroupName: name})
			}
		}
	}

	tests := map[string]struct {
		resident, victim, first, second changeJob
		nodeGPUs                        int
		prepare                         func(first, second *v1.Pod)
	}{
		"less GPU memory": {
			resident: gpus(0), nodeGPUs: 1,
			first:  func(job *jobs_fake.TestJobBasic) { job.RequiredGPUsPerTask, job.RequiredGpuMemory = 0, 5000 },
			second: func(job *jobs_fake.TestJobBasic) { job.RequiredGPUsPerTask, job.RequiredGpuMemory = 0, 50 },
		},
		"preemptible": { // the queue has no quota for non-preemptible GPUs
			resident: gpus(0), nodeGPUs: 1,
			first: func(job *jobs_fake.TestJobBasic) { job.Preemptibility = enginev2alpha2.NonPreemptible },
		},
		"semi-preemptible with its minimum satisfied": {
			resident: gpus(0), nodeGPUs: 1,
			first: func(job *jobs_fake.TestJobBasic) { job.Preemptibility = enginev2alpha2.SemiPreemptible },
			second: func(job *jobs_fake.TestJobBasic) {
				job.Preemptibility, job.RootSubGroupSet = enginev2alpha2.SemiPreemptible, jobs_fake.DefaultSubGroup(0)
			},
		},
		"other host port protocol": {
			resident: func(job *jobs_fake.TestJobBasic) {
				job.RequiredGPUsPerTask, job.Tasks[0].HostPorts = 0, []int32{53}
			},
			nodeGPUs: 1,
			prepare: func(first, second *v1.Pod) {
				first.Spec.Containers[0].Ports = []v1.ContainerPort{{HostPort: 53, Protocol: v1.ProtocolTCP}}
				second.Spec.Containers[0].Ports = []v1.ContainerPort{{HostPort: 53, Protocol: v1.ProtocolUDP}}
			},
		},
		"smaller gang minimum": {
			nodeGPUs: 2,
			first: func(job *jobs_fake.TestJobBasic) {
				job.Tasks = append(job.Tasks, &tasks_fake.TestTaskBasic{State: pod_status.Pending})
			},
			second: func(job *jobs_fake.TestJobBasic) {
				job.Tasks = append(job.Tasks, &tasks_fake.TestTaskBasic{State: pod_status.Pending})
				job.RootSubGroupSet = jobs_fake.DefaultSubGroup(1)
			},
		},
		"smaller sub-group minimum": {
			nodeGPUs: 2, first: subGroups(2), second: subGroups(1),
		},
		"other GPU sharing mode": {
			resident: gpus(0.5), victim: gpus(0.5), nodeGPUs: 1,
			first: func(job *jobs_fake.TestJobBasic) {
				job.RequiredGPUsPerTask = 0.5
				job.Tasks[0].Annotations = map[string]string{"nvidia.com/container.main.gpu-compute.mode": "sm-sharing"}
			},
			second: gpus(0.5),
		},
		"parts of two GPUs instead of one GPU": {
			resident: func(job *jobs_fake.TestJobBasic) {
				job.RequiredGPUsPerTask, job.RequiredMultiFractionDevicesPerTask = 0.5, ptr.To(uint64(2))
				job.Tasks[0].GPUGroups = []string{"0", "1"}
			},
			victim: func(job *jobs_fake.TestJobBasic) {
				job.RequiredGPUsPerTask, job.RequiredMultiFractionDevicesPerTask = 0.5, ptr.To(uint64(2))
				job.Tasks[0].GPUGroups = []string{"0", "1"}
			},
			nodeGPUs: 2,
			first:    gpus(0.8),
			second: func(job *jobs_fake.TestJobBasic) {
				job.RequiredGPUsPerTask, job.RequiredMultiFractionDevicesPerTask = 0.4, ptr.To(uint64(2))
			},
		},
		"MIG job after a legacy MIG job": {
			resident: gpus(0), victim: mig(false), first: mig(true), second: mig(false),
		},
		"CPU job after a MIG job": {
			resident: mig(false), first: mig(false),
			victim: func(job *jobs_fake.TestJobBasic) { job.RequiredGPUsPerTask, job.RequiredCPUsPerTask = 0, 5 },
			second: func(job *jobs_fake.TestJobBasic) { job.RequiredGPUsPerTask, job.RequiredCPUsPerTask = 0, 5 },
		},
		"pod affinity in another namespace": {
			resident: func(job *jobs_fake.TestJobBasic) {
				job.RequiredGPUsPerTask, job.Namespace = 0, "second"
				job.Tasks[0].PodAffinityLabels = map[string]string{"app": "store"}
			},
			nodeGPUs: 1,
			first:    func(job *jobs_fake.TestJobBasic) { job.Namespace = "first" },
			second:   func(job *jobs_fake.TestJobBasic) { job.Namespace = "second" },
			prepare: func(first, second *v1.Pod) {
				for _, pod := range []*v1.Pod{first, second} {
					pod.Spec.Affinity = &v1.Affinity{PodAffinity: &v1.PodAffinity{
						RequiredDuringSchedulingIgnoredDuringExecution: []v1.PodAffinityTerm{{
							LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "store"}},
							TopologyKey:   v1.LabelHostname,
						}},
					}}
				}
			},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			job := func(name string, priority int32, state pod_status.PodStatus, change changeJob) *jobs_fake.TestJobBasic {
				job := &jobs_fake.TestJobBasic{
					Name: name, QueueName: "queue0", Priority: priority, RequiredGPUsPerTask: 1,
					Preemptibility: enginev2alpha2.Preemptible,
					Tasks:          []*tasks_fake.TestTaskBasic{{State: state}},
				}
				if state == pod_status.Running {
					job.Tasks[0].NodeName = "node0"
				}
				if change != nil {
					change(job)
				}
				return job
			}
			first := job("first", 60, pod_status.Pending, test.first)
			second := job("second", 60, pod_status.Pending, test.second)

			node := nodes_fake.TestNodeBasic{
				GPUs: test.nodeGPUs, CPUMillis: 8000, Labels: map[string]string{v1.LabelHostname: "node0"},
			}
			if test.nodeGPUs == 0 {
				node.MigStrategy = node_info.MigStrategyMixed
				node.MigInstances = map[v1.ResourceName]int{"nvidia.com/mig-1g.5gb": 1}
			}

			controller := gomock.NewController(t)
			ssn := test_utils.BuildSession(test_utils.TestTopologyBasic{
				Jobs: []*jobs_fake.TestJobBasic{
					job("resident", 70, pod_status.Running, test.resident),
					first, second,
					job("victim", 50, pod_status.Running, test.victim),
				},
				Nodes:  map[string]nodes_fake.TestNodeBasic{"node0": node},
				Queues: []test_utils.TestQueueBasic{{Name: "queue0", GPUOverQuotaWeight: 1}},
				Mocks: &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{
					NumberOfPipelineActions: 2, NumberOfCacheEvictions: 1,
				}},
			}, controller)
			ssn.SchedulerParams.UseSchedulingSignatures = true
			placedPods := func(job *jobs_fake.TestJobBasic) int {
				return ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID(job.Namespace, job.Name)].GetNumActiveUsedTasks()
			}
			if test.prepare != nil {
				pod := func(job *jobs_fake.TestJobBasic) *v1.Pod {
					return ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID(job.Namespace, job.Name)].GetPendingTasks()[0].Pod
				}
				test.prepare(pod(first), pod(second))
			}

			preempt.New().Execute(ssn)
			assert.Zero(t, placedPods(first))
			assert.Equal(t, 1, placedPods(second))
		})
	}
}
