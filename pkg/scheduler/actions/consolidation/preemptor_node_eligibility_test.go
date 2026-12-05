// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package consolidation

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/kubernetes/pkg/scheduler/apis/config"
	k8splfeature "k8s.io/kubernetes/pkg/scheduler/framework/plugins/feature"
	"k8s.io/kubernetes/pkg/scheduler/framework/plugins/nodeaffinity"
	"k8s.io/kubernetes/pkg/scheduler/framework/plugins/tainttoleration"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	schedulingv2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

const (
	zoneLabel     = "topology.kubernetes.io/zone"
	dedicatedKey  = "dedicated"
	dedicatedPool = "training"
)

func TestConsolidationVictimFilterRequiresNodeThePreemptorCanUse(t *testing.T) {
	dedicatedTaint := v1.Taint{Key: dedicatedKey, Value: dedicatedPool, Effect: v1.TaintEffectNoSchedule}
	softTaint := v1.Taint{Key: dedicatedKey, Value: dedicatedPool, Effect: v1.TaintEffectPreferNoSchedule}
	toleration := v1.Toleration{
		Key: dedicatedKey, Operator: v1.TolerationOpEqual, Value: dedicatedPool, Effect: v1.TaintEffectNoSchedule,
	}
	inZone := func(zone string) func(*v1.Pod) {
		return func(pod *v1.Pod) { pod.Spec.NodeSelector = map[string]string{zoneLabel: zone} }
	}
	requiredAffinity := func(zone string) func(*v1.Pod) {
		return func(pod *v1.Pod) {
			pod.Spec.Affinity = &v1.Affinity{NodeAffinity: &v1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &v1.NodeSelector{
					NodeSelectorTerms: []v1.NodeSelectorTerm{{
						MatchExpressions: []v1.NodeSelectorRequirement{{
							Key: zoneLabel, Operator: v1.NodeSelectorOpIn, Values: []string{zone},
						}},
					}},
				},
			}}
		}
	}
	tolerating := func(pod *v1.Pod) { pod.Spec.Tolerations = []v1.Toleration{toleration} }
	unconstrained := func(*v1.Pod) {}

	nodes := map[string]*v1.Node{
		"a1":      testNode("a1", "a"),
		"b1":      testNode("b1", "b"),
		"b2":      testNode("b2", "b"),
		"tainted": testNode("tainted", "a", dedicatedTaint),
		"soft":    testNode("soft", "a", softTaint),
	}

	for _, tc := range []struct {
		name          string
		preemptorPods []func(*v1.Pod)
		victimNodes   []string
		accepted      bool
	}{
		{"node selector excludes every victim node", []func(*v1.Pod){inZone("a")}, []string{"b1", "b2"}, false},
		{"node selector matches the victim node", []func(*v1.Pod){inZone("a")}, []string{"a1"}, true},
		{"node selector matches one of the victim nodes", []func(*v1.Pod){inZone("a")}, []string{"b1", "a1"}, true},
		{"required affinity excludes every victim node", []func(*v1.Pod){requiredAffinity("a")}, []string{"b1"}, false},
		{"required affinity matches the victim node", []func(*v1.Pod){requiredAffinity("b")}, []string{"b1"}, true},
		{"untolerated taint excludes the victim node", []func(*v1.Pod){unconstrained}, []string{"tainted"}, false},
		{"tolerated taint keeps the victim node", []func(*v1.Pod){tolerating}, []string{"tainted"}, true},
		{"soft taint keeps the victim node", []func(*v1.Pod){unconstrained}, []string{"soft"}, true},
		{"any pending pod may use the victim node", []func(*v1.Pod){inZone("a"), inZone("b")}, []string{"b1"}, true},
		{"unconstrained preemptor keeps every victim", []func(*v1.Pod){unconstrained}, []string{"b1"}, true},
		{"victim on an unknown node is kept", []func(*v1.Pod){inZone("a")}, []string{"missing"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ssn := newNodeEligibilityTestSession(t, nodes)
			preemptor := newNodeEligibilityTestJob("preemptor", v1.PodPending, make([]string, len(tc.preemptorPods)),
				tc.preemptorPods)
			victim := newNodeEligibilityTestJob("victim", v1.PodRunning, tc.victimNodes, nil)

			filter := buildPreemptibleFilterFunc(ssn, preemptor, noConsolidationPreempteesRestrcition)

			require.Equal(t, tc.accepted, filter(victim))
		})
	}
}

func TestVictimsOnUnusableNodesDoNotUsePreempteeBudget(t *testing.T) {
	ssn := newNodeEligibilityTestSession(t, map[string]*v1.Node{
		"a1": testNode("a1", "a"),
		"b1": testNode("b1", "b"),
	})
	preemptor := newNodeEligibilityTestJob("preemptor", v1.PodPending, []string{""}, []func(*v1.Pod){
		func(pod *v1.Pod) { pod.Spec.NodeSelector = map[string]string{zoneLabel: "a"} },
	})
	var unusable, usable []*podgroup_info.PodGroupInfo
	for i := range 3 {
		unusable = append(unusable,
			newNodeEligibilityTestJob(fmt.Sprintf("unusable-%d", i), v1.PodRunning, []string{"b1"}, nil))
		usable = append(usable,
			newNodeEligibilityTestJob(fmt.Sprintf("usable-%d", i), v1.PodRunning, []string{"a1"}, nil))
	}

	admitted := func(jobs []*podgroup_info.PodGroupInfo) []*podgroup_info.PodGroupInfo {
		filter := buildPreemptibleFilterFunc(ssn, preemptor, 1)
		var result []*podgroup_info.PodGroupInfo
		for _, job := range jobs {
			if filter(job) {
				result = append(result, job)
			}
		}
		return result
	}

	withoutUnusable := admitted(usable)
	require.Less(t, len(withoutUnusable), len(usable), "the preemptee limit must bind")
	require.Equal(t, withoutUnusable, admitted(append(unusable, usable...)))
}

func newNodeEligibilityTestSession(t *testing.T, nodes map[string]*v1.Node) *framework.Session {
	nodeAffinityPlugin, err := nodeaffinity.New(
		context.Background(), &config.NodeAffinityArgs{}, nil, k8splfeature.Features{})
	require.NoError(t, err)
	taintTolerationPlugin, err := tainttoleration.New(context.Background(), nil, nil, k8splfeature.Features{})
	require.NoError(t, err)

	cacheMock := cache.NewMockCache(gomock.NewController(t))
	cacheMock.EXPECT().InternalK8sPlugins().AnyTimes().Return(&k8splugins.K8sPlugins{
		NodeAffinity:    nodeAffinityPlugin,
		TaintToleration: taintTolerationPlugin,
	})

	nodeInfos := map[string]*node_info.NodeInfo{}
	for name, node := range nodes {
		nodeInfos[name] = &node_info.NodeInfo{Name: name, Node: node}
	}
	return &framework.Session{
		Cache:       cacheMock,
		ClusterInfo: &api.ClusterInfo{Nodes: nodeInfos},
	}
}

func testNode(name, zone string, taints ...v1.Taint) *v1.Node {
	return &v1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{zoneLabel: zone}},
		Spec:       v1.NodeSpec{Taints: taints},
	}
}

// newNodeEligibilityTestJob builds one pod per entry of nodeNames; mutatePods[i], when set, edits pod i.
func newNodeEligibilityTestJob(
	name string, phase v1.PodPhase, nodeNames []string, mutatePods []func(*v1.Pod),
) *podgroup_info.PodGroupInfo {
	vectorMap := resource_info.NewResourceVectorMap()
	var tasks []*pod_info.PodInfo
	for i, nodeName := range nodeNames {
		pod := common_info.BuildPod("node-eligibility-test", fmt.Sprintf("%s-%d", name, i), nodeName, phase,
			common_info.BuildResourceList("1", "1Gi"), nil, nil, nil)
		if i < len(mutatePods) {
			mutatePods[i](pod)
		}
		tasks = append(tasks, pod_info.NewTaskInfo(pod, vectorMap))
	}
	job := podgroup_info.NewPodGroupInfo(common_info.PodGroupID(name), tasks...)
	job.Name = name
	job.Preemptibility = schedulingv2alpha2.Preemptible
	return job
}
