// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/utils/ptr"

	"github.com/kai-scheduler/KAI-scheduler/test/e2e/scale/topology"
)

func TestFillerJobsReady(t *testing.T) {
	check := fillerJobsReady(2)
	a := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "a"}}
	b := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "b"}}
	observe := func(eventType watch.EventType, job *batchv1.Job, want bool) {
		t.Helper()
		got, err := check(watch.Event{Type: eventType, Object: job})
		if err != nil || got != want {
			t.Fatalf("after %s for %s, ready = %t, err = %v, want %t", eventType, job.Name, got, err, want)
		}
	}
	a.Status.Ready = ptr.To(int32(1))
	observe(watch.Added, a, false)
	observe(watch.Modified, a, false)
	observe(watch.Added, b, false)
	a.Status.Ready = ptr.To(int32(0))
	observe(watch.Modified, a, false)
	b.Status.Ready = ptr.To(int32(1))
	observe(watch.Modified, b, false)
	a.Status.Ready = ptr.To(int32(1))
	observe(watch.Modified, a, true)
	observe(watch.Deleted, b, false)
	now := metav1.Now()
	b.DeletionTimestamp = &now
	observe(watch.Added, b, false)
}

func TestFirstPodCreationTime(t *testing.T) {
	first := time.Unix(100, 0)
	pods := []v1.Pod{
		{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(first.Add(5 * time.Second))}},
		{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(first)}},
		{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(first.Add(time.Second))}},
	}
	got, err := firstPodCreationTime(pods)
	if err != nil || !got.Equal(first) {
		t.Fatalf("firstPodCreationTime() = %v, %v, want %v", got, err, first)
	}
	if _, err := firstPodCreationTime(nil); err == nil {
		t.Fatal("expected an error for an empty batch")
	}
	pods[2].CreationTimestamp = metav1.Time{}
	if _, err := firstPodCreationTime(pods); err == nil {
		t.Fatal("expected an error for a missing timestamp")
	}
}

func TestTopologyNodeCount(t *testing.T) {
	testCases := []struct {
		name      string
		requested int
		expected  int
	}{
		{name: "below minimum", requested: 100, expected: 512},
		{name: "default scale", requested: 500, expected: 512},
		{name: "exact power", requested: 512, expected: 512},
		{name: "one thousand nodes", requested: 1000, expected: 1024},
		{name: "two thousand nodes", requested: 2000, expected: 2048},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			actual, err := topologyNodeCount(testCase.requested)
			if err != nil {
				t.Fatalf("topologyNodeCount(%d): %v", testCase.requested, err)
			}
			if actual != testCase.expected {
				t.Fatalf("topologyNodeCount(%d): got %d, want %d", testCase.requested, actual, testCase.expected)
			}
		})
	}

	if _, err := topologyNodeCount(0); err == nil {
		t.Fatal("expected non-positive node count to fail")
	}
	if _, err := topologyNodeCount(int(^uint(0) >> 1)); err == nil {
		t.Fatal("expected node count overflow to fail")
	}
}

func TestTopologyConfigForNodeCount(t *testing.T) {
	testCases := []struct {
		nodes         int
		racksPerBlock int
		nodePoolCount int
		nodesPerZone  int
	}{
		{nodes: 512, racksPerBlock: 16, nodePoolCount: 256, nodesPerZone: 256},
		{nodes: 1024, racksPerBlock: 32, nodePoolCount: 512, nodesPerZone: 512},
		{nodes: 2048, racksPerBlock: 64, nodePoolCount: 1024, nodesPerZone: 1024},
	}

	for _, testCase := range testCases {
		config, err := topologyConfigForNodeCount(testCase.nodes)
		if err != nil {
			t.Fatalf("topologyConfigForNodeCount(%d): %v", testCase.nodes, err)
		}
		if config.totalNodes() != testCase.nodes {
			t.Errorf("total nodes for %d: got %d", testCase.nodes, config.totalNodes())
		}
		if config.racksPerBlock != testCase.racksPerBlock {
			t.Errorf("racks per block for %d: got %d, want %d", testCase.nodes, config.racksPerBlock, testCase.racksPerBlock)
		}
		if config.nodePoolCount() != testCase.nodePoolCount {
			t.Errorf("node pools for %d: got %d, want %d", testCase.nodes, config.nodePoolCount(), testCase.nodePoolCount)
		}
		nodePools := topology.GenerateNodePools(config.levels(), config.nodesPerRack, map[string]string{})
		if len(nodePools) != testCase.nodePoolCount {
			t.Errorf("generated node pools for %d: got %d, want %d", testCase.nodes, len(nodePools), testCase.nodePoolCount)
		}
		if config.nodesPerZone() != testCase.nodesPerZone {
			t.Errorf("nodes per zone for %d: got %d, want %d", testCase.nodes, config.nodesPerZone(), testCase.nodesPerZone)
		}
	}

	if _, err := topologyConfigForNodeCount(500); err == nil {
		t.Fatal("expected unsupported topology node count to fail")
	}
}

func TestWorkloadScenarioSizing(t *testing.T) {
	if got := inferenceNodesPerDeployment(); got != 4 {
		t.Fatalf("inference nodes per deployment: got %d, want 4", got)
	}
	if got := inferencePodsPerDeployment(); got != 8 {
		t.Fatalf("inference pods per deployment: got %d, want 8", got)
	}
	for _, testCase := range []struct {
		nodes       int
		deployments int
		heroPods    int
	}{
		{nodes: 512, deployments: 128, heroPods: 256},
		{nodes: 2048, deployments: 512, heroPods: 1024},
	} {
		deployments, err := inferenceDeploymentCount(testCase.nodes)
		if err != nil || deployments != testCase.deployments {
			t.Errorf("inference deployments for %d nodes: got %d, want %d, err %v",
				testCase.nodes, deployments, testCase.deployments, err)
		}
		config, err := topologyConfigForNodeCount(testCase.nodes)
		if err != nil || config.nodesPerZone() != testCase.heroPods {
			t.Errorf("hero pods for %d nodes: got %d, want %d, err %v",
				testCase.nodes, config.nodesPerZone(), testCase.heroPods, err)
		}
	}
	if legacyTopologyWorkloadPods != 512 {
		t.Fatalf("legacy topology workload pods: got %d, want 512", legacyTopologyWorkloadPods)
	}
	if _, err := inferenceDeploymentCount(18); err == nil {
		t.Fatal("expected non-divisible inference node count to fail")
	}
	if victimMinMember, reclaimerPods, err := splitClusterForElasticReclaim(500); err != nil || victimMinMember != 250 || reclaimerPods != 250 {
		t.Fatalf("even cluster split: got victim minMember %d and %d reclaimers, err %v", victimMinMember, reclaimerPods, err)
	}
	if victimMinMember, reclaimerPods, err := splitClusterForElasticReclaim(15); err != nil || victimMinMember != 7 || reclaimerPods != 8 {
		t.Fatalf("odd cluster split: got victim minMember %d and %d reclaimers, err %v", victimMinMember, reclaimerPods, err)
	}
	if _, _, err := splitClusterForElasticReclaim(0); err == nil {
		t.Fatal("expected non-positive node count to fail")
	}
}

func TestDomainPathsForPods(t *testing.T) {
	pods := []v1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "pod"}, Spec: v1.PodSpec{NodeName: "node"}}}
	nodes := []v1.Node{{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node",
			Labels: map[string]string{
				topologyZoneLabel:  "zone1",
				topologyBlockLabel: "block1",
				topologyRackLabel:  "rack1",
			},
		},
	}}
	domains, err := domainPathsForPods(pods, nodes, []string{topologyZoneLabel, topologyBlockLabel, topologyRackLabel})
	if err != nil {
		t.Fatalf("domainPathsForPods: %v", err)
	}
	if len(domains) != 1 || domains[0] != topologyZoneLabel+"=zone1/"+topologyBlockLabel+"=block1/"+topologyRackLabel+"=rack1" {
		t.Fatalf("unexpected domains: %v", domains)
	}

	delete(nodes[0].Labels, topologyRackLabel)
	if _, err := domainPathsForPods(pods, nodes, []string{topologyZoneLabel, topologyBlockLabel, topologyRackLabel}); err == nil {
		t.Fatal("expected missing topology label to fail")
	}
	if _, err := domainPathsForPods(pods, nil, []string{topologyZoneLabel}); err == nil {
		t.Fatal("expected missing node to fail")
	}
	if _, err := domainPathsForPods(nil, nodes, []string{topologyZoneLabel}); err == nil {
		t.Fatal("expected missing pods to fail")
	}
	if _, err := domainPathsForPods(pods, nodes, nil); err == nil {
		t.Fatal("expected missing topology domains to fail")
	}
}

func TestCheckFillerLayout(t *testing.T) {
	build := func(node string) v1.Pod {
		return v1.Pod{Spec: v1.PodSpec{NodeName: node}, Status: v1.PodStatus{Phase: v1.PodRunning}}
	}
	pods := []v1.Pod{build("a"), build("b"), build("a"), build("b")}
	if err := checkFillerLayout(pods, 2, 2); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*v1.Pod){
		"scheduled but pending": func(p *v1.Pod) { p.Status.Phase = v1.PodPending },
		"terminating":           func(p *v1.Pod) { now := metav1.Now(); p.DeletionTimestamp = &now },
		"uneven":                func(p *v1.Pod) { p.Spec.NodeName = "b" },
		"wrong node count":      func(p *v1.Pod) { p.Spec.NodeName = "c" },
	} {
		t.Run(name, func(t *testing.T) {
			input := append([]v1.Pod(nil), pods...)
			change(&input[0])
			if err := checkFillerLayout(input, 2, 2); err == nil {
				t.Fatal("expected an invalid filler layout")
			}
		})
	}
}
