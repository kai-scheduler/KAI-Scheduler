// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package persistent_pipelines

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/allocate"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/consolidation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/preempt"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/reclaim"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/restore"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/stalegangeviction"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/dra_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/jobs_fake"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/test_utils/tasks_fake"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
)

const (
	low  = constants.PriorityTrainNumber
	mid  = constants.PriorityTrainNumber + 10
	high = constants.PriorityTrainNumber + 20
)

// cluster keeps the state between cycles the way the API server does: it changes only through the scheduler's writes
// and through finish. Evicted pods keep their node until then.
type cluster struct {
	t             testing.TB
	controller    *gomock.Controller
	topology      test_utils.TestTopologyBasic
	minAvailable  map[string]int32
	persistent    bool
	requests      map[common_info.PodID]*schedulingv1alpha2.PipelineRequest
	saveErr       error
	deleteErr     error
	beforeActions func(ssn *framework.Session)
	beforeSession func()

	// received is the type, count and portion of the GPUs that the binder is told each bound pod receives.
	received map[common_info.PodID]string

	// Counters of scheduler writes over all cycles.
	evictions, saves, pipelineEvents int
}

func newCluster(t testing.TB, persistent bool, topology test_utils.TestTopologyBasic) *cluster {
	test_utils.InitTestingInfrastructure()
	topology.Mocks = &test_utils.TestMock{CacheRequirements: &test_utils.CacheMocking{}}
	return &cluster{
		t: t, controller: gomock.NewController(t), topology: topology, persistent: persistent,
		minAvailable: map[string]int32{},
		requests:     map[common_info.PodID]*schedulingv1alpha2.PipelineRequest{},
		received:     map[common_info.PodID]string{},
	}
}

func job(name, queue string, priority int32, gpus float64, nodes ...string) *jobs_fake.TestJobBasic {
	j := &jobs_fake.TestJobBasic{Name: name, QueueName: queue, Priority: priority, RequiredGPUsPerTask: gpus}
	for _, node := range nodes {
		task := &tasks_fake.TestTaskBasic{State: pod_status.Pending}
		if node != "" {
			task.State, task.NodeName = pod_status.Running, node
		}
		j.Tasks = append(j.Tasks, task)
	}
	return j
}

// onlyOn restricts the pending pods of a job to nodes.
func onlyOn(j *jobs_fake.TestJobBasic, nodes ...string) *jobs_fake.TestJobBasic {
	for _, task := range j.Tasks {
		task.NodeAffinityNames = nodes
	}
	return j
}

// cacheRecorder applies the scheduler's writes to the cluster.
type cacheRecorder struct {
	cache.Cache
	cluster *cluster
}

func (c *cluster) task(uid common_info.PodID) *tasks_fake.TestTaskBasic {
	for _, j := range c.topology.Jobs {
		for i, task := range j.Tasks {
			if fmt.Sprintf("%s-%d", j.Name, i) == string(uid) {
				return task
			}
		}
	}
	c.t.Fatalf("no pod %s", uid)
	return nil
}

func (r *cacheRecorder) Bind(task *pod_info.PodInfo, node string, _ map[string]string, _ cache.NUMAPrediction) error {
	pod := r.cluster.task(task.UID)
	require.Equal(r.cluster.t, pod_status.Pending, pod.State, "bound pod %s is not pending", task.Name)
	r.cluster.received[task.UID] = fmt.Sprintf("%s %d x %s", task.ResourceReceivedType,
		task.AcceptedGpuRequirement.GetNumOfGpuDevices(), fmt.Sprintf("%.2f", task.AcceptedGpuRequirement.GpuFractionalPortion()))
	pod.State, pod.NodeName, pod.GPUGroups = pod_status.Running, node, task.GPUGroupIDs()
	for _, name := range pod.ResourceClaimTemplates {
		r.cluster.setClaim(name, &resourceapi.ResourceClaimStatus{
			Allocation:  task.ResourceClaimInfo[r.cluster.podClaimName(pod, name)].Allocation.DeepCopy(),
			ReservedFor: []resourceapi.ResourceClaimConsumerReference{{Resource: "pods", Name: task.Name, UID: task.Pod.UID}},
		})
	}
	if extended := task.ExtendedResourceClaimAllocation(); extended != nil {
		claim := dra_fake.NewTestResourceClaim(task.Name+"-extended", task.Namespace, "").GeneratedFor(task.Name)
		claim.ForExtendedResource = true
		claim.ClaimStatus = &resourceapi.ResourceClaimStatus{Allocation: extended.Allocation.DeepCopy()}
		r.cluster.topology.ResourceClaims = append(r.cluster.topology.ResourceClaims, claim)
	}
	return nil
}

func (r *cacheRecorder) Evict(pod *v1.Pod, _ *podgroup_info.PodGroupInfo, _ eviction_info.EvictionMetadata, _ string) error {
	task := r.cluster.task(common_info.PodID(pod.UID))
	require.NotEqual(r.cluster.t, pod_status.Pending, task.State, "pod %s never ran and must not be deleted", pod.Name)
	r.cluster.evictions++
	task.State = pod_status.Releasing
	return nil
}

func (r *cacheRecorder) TaskPipelined(*pod_info.PodInfo, string) { r.cluster.pipelineEvents++ }

func (r *cacheRecorder) SavePipelineRequest(
	task *pod_info.PodInfo, spec schedulingv1alpha2.PipelineRequestSpec,
) (*schedulingv1alpha2.PipelineRequest, error) {
	if r.cluster.saveErr != nil {
		return nil, r.cluster.saveErr
	}
	r.cluster.saves++
	request := &schedulingv1alpha2.PipelineRequest{
		ObjectMeta: metav1.ObjectMeta{Name: task.Name, CreationTimestamp: metav1.Now()}, Spec: *spec.DeepCopy(),
	}
	r.cluster.requests[task.UID] = request
	return request, nil
}

func (r *cacheRecorder) DeletePipelineRequest(request *schedulingv1alpha2.PipelineRequest) error {
	if r.cluster.deleteErr != nil {
		return r.cluster.deleteErr
	}
	delete(r.cluster.requests, common_info.PodID(request.Spec.PodUID))
	return nil
}

func (c *cluster) saveOn(uid, node string) {
	c.requests[common_info.PodID(uid)] = &schedulingv1alpha2.PipelineRequest{
		ObjectMeta: metav1.ObjectMeta{Name: uid},
		Spec:       schedulingv1alpha2.PipelineRequestSpec{PodName: uid, PodUID: types.UID(uid), SelectedNode: node},
	}
}

func (c *cluster) openSession() *framework.Session {
	for _, j := range c.topology.Jobs {
		if minAvailable, found := c.minAvailable[j.Name]; found {
			j.RootSubGroupSet = jobs_fake.DefaultSubGroup(minAvailable)
		}
	}
	if c.beforeSession != nil {
		c.beforeSession()
	}
	ssn := test_utils.BuildSession(c.topology, c.controller)
	ssn.Cache = &cacheRecorder{Cache: ssn.Cache, cluster: c}
	ssn.OverridePersistentPipelines(c.persistent)
	ssn.ClusterInfo.PipelineRequests = map[common_info.PodID]*schedulingv1alpha2.PipelineRequest{}
	for uid, request := range c.requests {
		ssn.ClusterInfo.PipelineRequests[uid] = request.DeepCopy()
	}
	return ssn
}

// cycle runs restore and the default actions on a fresh snapshot of the cluster.
func (c *cluster) cycle() *framework.Session {
	ssn := c.openSession()
	restore.Execute(ssn)
	if c.beforeActions != nil {
		c.beforeActions(ssn)
	}
	for _, action := range []framework.Action{
		allocate.New(), consolidation.New(), reclaim.New(), preempt.New(), stalegangeviction.New(),
	} {
		action.Execute(ssn)
	}
	return ssn
}

// finish removes pods that finished terminating, or that were deleted.
func (c *cluster) finish(uids ...common_info.PodID) {
	for _, uid := range uids {
		task := c.task(uid)
		task.State, task.NodeName, task.GPUGroups = pod_status.Deleted, "", nil
		for _, name := range task.ResourceClaimTemplates {
			c.setClaim(name, nil)
		}
		c.topology.ResourceClaims = slices.DeleteFunc(c.topology.ResourceClaims, func(claim *dra_fake.TestResourceClaim) bool {
			return claim.ForExtendedResource && claim.OwnerPodName == string(uid)
		})
	}
	var jobs []*jobs_fake.TestJobBasic
	for _, j := range c.topology.Jobs {
		for _, task := range j.Tasks {
			if task.State != pod_status.Deleted {
				jobs = append(jobs, j)
				break
			}
		}
	}
	c.topology.Jobs = jobs
}

func (c *cluster) setClaim(name string, status *resourceapi.ResourceClaimStatus) {
	for _, claim := range c.topology.ResourceClaims {
		if claim.Name == name {
			claim.ClaimStatus = status
			return
		}
	}
	c.t.Fatalf("no claim %s", name)
}

func (c *cluster) podClaimName(task *tasks_fake.TestTaskBasic, claim string) string {
	for podClaim, name := range task.ResourceClaimTemplates {
		if name == claim {
			return podClaim
		}
	}
	c.t.Fatalf("no pod claim for %s", claim)
	return ""
}

// state describes a pod as "running@node", "terminating@node", "saved@node" or "pending".
func (c *cluster) state(uid common_info.PodID) string {
	task := c.task(uid)
	switch task.State {
	case pod_status.Running:
		return "running@" + task.NodeName
	case pod_status.Releasing:
		return "terminating@" + task.NodeName
	}
	if request, found := c.requests[uid]; found {
		return "saved@" + request.Spec.SelectedNode
	}
	return "pending"
}

func (c *cluster) expect(message string, states map[common_info.PodID]string) {
	c.t.Helper()
	actual := map[common_info.PodID]string{}
	for uid := range states {
		actual[uid] = c.state(uid)
	}
	require.Equal(c.t, states, actual, message)
}

func inSession(ssn *framework.Session, jobName string, uid common_info.PodID) *pod_info.PodInfo {
	return ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("", jobName)].GetAllPodsMap()[uid]
}

// heldDevice is the DRA device that the only pod of the job holds in the session.
func heldDevice(ssn *framework.Session, jobName string) string {
	task := ssn.ClusterInfo.PodGroupInfos[common_info.NewPodGroupID("test", jobName)].GetAllPodsMap()[common_info.PodID(jobName+"-0")]
	return task.ResourceClaimInfo["gpu"].Allocation.Devices.Results[0].Device
}

type states = map[common_info.PodID]string

var errAPI = errors.New("the API server is unavailable")
