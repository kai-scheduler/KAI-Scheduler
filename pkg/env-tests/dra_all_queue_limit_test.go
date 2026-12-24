// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package env_tests

import (
	"context"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/xyproto/randomstring"
	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/env-tests/dynamicresource"
	"github.com/kai-scheduler/KAI-scheduler/pkg/env-tests/scheduler"
	"github.com/kai-scheduler/KAI-scheduler/pkg/env-tests/utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins"
	kaiv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	schedulingv2 "github.com/kai-scheduler/api/scheduling/v2"
	schedulingv2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
)

// A DRA request with AllocationMode All gets every matching device on the node it is allocated on.
// These tests check that queue GPU limits hold for such requests, whatever node they land on.
var _ = Describe("DRA AllocationMode All and queue GPU limits", func() {
	const (
		interval        = 10 * time.Millisecond
		scheduleTimeout = 3 * time.Second
		deviceClassName = "gpu.nvidia.com"
		driverName      = "gpu.nvidia.com"
		allDevices      = -1
	)

	var (
		namespace   *corev1.Namespace
		queue       *schedulingv2.Queue
		otherQueue  *schedulingv2.Queue
		deviceClass *resourceapi.DeviceClass
		cleanup     []client.Object
		stopCh      chan struct{}
	)

	createQueue := func(ctx context.Context, name, parent string, gpuLimit float64) *schedulingv2.Queue {
		q := utils.CreateQueueObject(name, parent)
		q.Spec.Resources.GPU.Limit = gpuLimit
		Expect(ctrlClient.Create(ctx, q)).To(Succeed())
		cleanup = append([]client.Object{q}, cleanup...)
		return q
	}

	// setup creates a queue (under a department with the same limit), an unlimited second queue,
	// and one DRA-only node per entry of devicesPerNode, named dra-node-0, dra-node-1, ...
	setup := func(ctx context.Context, schedulerConf *conf.SchedulerConfiguration, gpuLimit float64, devicesPerNode ...int) {
		namespace = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "test-" + randomstring.HumanFriendlyEnglishString(10)}}
		Expect(ctrlClient.Create(ctx, namespace)).To(Succeed())

		department := createQueue(ctx, "dra-all-department", "", gpuLimit)
		queue = createQueue(ctx, "dra-all-queue", department.Name, gpuLimit)
		otherDepartment := createQueue(ctx, "dra-all-other-department", "", -1)
		otherQueue = createQueue(ctx, "dra-all-other-queue", otherDepartment.Name, -1)

		deviceClass = dynamicresource.CreateDeviceClass(deviceClassName)
		Expect(ctrlClient.Create(ctx, deviceClass)).To(Succeed())
		cleanup = append(cleanup, deviceClass)

		for i, devices := range devicesPerNode {
			nodeConfig := utils.DefaultNodeConfig(fmt.Sprintf("dra-node-%d", i))
			nodeConfig.GPUs = 0
			node := utils.CreateNodeObject(ctx, ctrlClient, nodeConfig)
			Expect(ctrlClient.Create(ctx, node)).To(Succeed())
			slice := dynamicresource.CreateNodeResourceSlice(fmt.Sprintf("dra-node-%d-slice", i), driverName, node.Name, devices)
			Expect(ctrlClient.Create(ctx, slice)).To(Succeed())
			cleanup = append(cleanup, slice, node)
		}

		stopCh = make(chan struct{})
		Expect(scheduler.RunScheduler(cfg, schedulerConf, stopCh)).To(Succeed())
	}

	AfterEach(func(ctx context.Context) {
		close(stopCh)
		Expect(utils.DeleteAllInNamespace(ctx, ctrlClient, namespace.Name,
			&corev1.Pod{}, &schedulingv2alpha2.PodGroup{}, &resourceapi.ResourceClaim{}, &kaiv1alpha2.BindRequest{},
		)).To(Succeed())
		Expect(utils.WaitForNoObjectsInNamespace(ctx, ctrlClient, namespace.Name, scheduleTimeout, interval,
			&corev1.PodList{}, &schedulingv2alpha2.PodGroupList{}, &resourceapi.ResourceClaimList{}, &kaiv1alpha2.BindRequestList{},
		)).To(Succeed())
		for _, object := range cleanup {
			Expect(ctrlClient.Delete(ctx, object)).To(Succeed())
			Expect(utils.WaitForObjectDeletion(ctx, ctrlClient, object, scheduleTimeout, interval)).To(Succeed())
		}
		cleanup = nil
	})

	// submit creates a podgroup in q with one pod per entry of devicesPerPod, each with its own
	// claim for that many devices (allDevices for AllocationMode All). Pods are named <name>-0, <name>-1, ...
	submit := func(ctx context.Context, q *schedulingv2.Queue, name string, devicesPerPod ...int) {
		var pods []*corev1.Pod
		for i, devices := range devicesPerPod {
			podName := fmt.Sprintf("%s-%d", name, i)
			claim := dynamicresource.CreateResourceClaim(podName, namespace.Name, q.Name,
				dynamicresource.DeviceRequest{Class: deviceClassName, Count: devices})
			Expect(ctrlClient.Create(ctx, claim)).To(Succeed())
			pod := utils.CreatePodObject(namespace.Name, podName, corev1.ResourceRequirements{})
			dynamicresource.UseClaim(pod, claim)
			Expect(ctrlClient.Create(ctx, pod)).To(Succeed())
			pods = append(pods, pod)
		}
		Expect(utils.GroupPods(ctx, ctrlClient, utils.PodGroupConfig{
			QueueName: q.Name, PodgroupName: name, MinMember: int32(len(pods)),
		}, pods)).To(Succeed())
	}

	type binding struct {
		Node    string
		Devices int
	}

	// boundTo returns the node and the number of devices of the pod's bind request, or nil if it has none.
	boundTo := func(ctx context.Context, podName string) *binding {
		var bindRequests kaiv1alpha2.BindRequestList
		Expect(ctrlClient.List(ctx, &bindRequests, client.InNamespace(namespace.Name))).To(Succeed())
		for _, bindRequest := range bindRequests.Items {
			if bindRequest.Spec.PodName != podName {
				continue
			}
			devices := 0
			for _, claimAllocation := range bindRequest.Spec.ResourceClaimAllocations {
				if claimAllocation.Allocation != nil {
					devices += len(claimAllocation.Allocation.Devices.Results)
				}
			}
			return &binding{Node: bindRequest.Spec.SelectedNode, Devices: devices}
		}
		return nil
	}

	expectBound := func(ctx context.Context, podName, node string, devices int) {
		GinkgoHelper()
		Eventually(func() *binding { return boundTo(ctx, podName) }).WithTimeout(scheduleTimeout).WithPolling(interval).
			Should(Equal(&binding{Node: node, Devices: devices}))
	}

	expectNotBound := func(ctx context.Context, podNames ...string) {
		GinkgoHelper()
		for _, podName := range podNames {
			Consistently(func() *binding { return boundTo(ctx, podName) }).WithTimeout(scheduleTimeout).WithPolling(interval).
				Should(BeNil(), "pod %s", podName)
		}
	}

	// expectControlBound submits a 1-device pod to the queue and expects it to be bound. This shows the
	// scheduler is running and the queue has room for it, so pods it leaves unbound were held back by
	// the queue limit.
	expectControlBound := func(ctx context.Context) {
		GinkgoHelper()
		submit(ctx, queue, "control", 1)
		Eventually(func() *binding { return boundTo(ctx, "control-0") }).WithTimeout(scheduleTimeout).WithPolling(interval).
			Should(HaveField("Devices", 1))
	}

	defaultConf := func() *conf.SchedulerConfiguration {
		// Actions and plugins are registered before the configuration is resolved.
		actions.InitDefaultActions()
		plugins.InitDefaultPlugins()
		schedulerConf, err := conf_util.GetDefaultSchedulerConf()
		Expect(err).NotTo(HaveOccurred())
		return schedulerConf
	}

	allocateOnlyConf := func() *conf.SchedulerConfiguration {
		schedulerConf := defaultConf()
		schedulerConf.Actions = "allocate"
		return schedulerConf
	}

	gpuSpreadConf := func() *conf.SchedulerConfiguration {
		schedulerConf := defaultConf()
		for _, tier := range schedulerConf.Tiers {
			for _, plugin := range tier.Plugins {
				if plugin.Name == "nodeplacement" {
					plugin.Arguments["gpu"] = "spread"
				}
			}
		}
		return schedulerConf
	}

	It("does not bind an All claim to a node with more devices than the queue limit", func(ctx context.Context) {
		setup(ctx, nil, 2, 8)
		submit(ctx, queue, "all", allDevices)
		expectNotBound(ctx, "all-0")
		expectControlBound(ctx)
	})

	It("binds an All claim only to a node whose devices fit the queue limit", func(ctx context.Context) {
		// With gpu spread placement both empty nodes score the same, and dra-node-0 (8 devices) sorts first.
		setup(ctx, gpuSpreadConf(), 2, 8, 2)
		submit(ctx, queue, "all", allDevices)
		expectBound(ctx, "all-0", "dra-node-1", 2)
	})

	It("does not fall back to a larger node when the node that fits the queue limit is partly used", func(ctx context.Context) {
		// Without consolidation the pod on dra-node-0 stays, so no node fits the All claim within the limit.
		setup(ctx, allocateOnlyConf(), 2, 2, 8)
		submit(ctx, otherQueue, "other", 1)
		expectBound(ctx, "other-0", "dra-node-0", 1)

		submit(ctx, queue, "all", allDevices)
		expectNotBound(ctx, "all-0")
		expectControlBound(ctx)
	})

	It("consolidates the node that fits the queue limit instead of falling back to a larger node", func(ctx context.Context) {
		setup(ctx, nil, 2, 2, 8)
		submit(ctx, otherQueue, "other", 1)
		expectBound(ctx, "other-0", "dra-node-0", 1)

		// Consolidation moves other-0 to dra-node-1, which frees both devices of dra-node-0.
		submit(ctx, queue, "all", allDevices)
		expectBound(ctx, "all-0", "dra-node-0", 2)
	})

	It("charges the queue for every device an All claim gets", func(ctx context.Context) {
		setup(ctx, nil, 9, 8, 8)
		submit(ctx, queue, "all", allDevices)
		expectBound(ctx, "all-0", "dra-node-0", 8)

		// 8 of 9 GPUs are in use: 2 more do not fit the limit, 1 does.
		submit(ctx, queue, "two", 2)
		expectNotBound(ctx, "two-0")
		submit(ctx, queue, "one", 1)
		Eventually(func() *binding { return boundTo(ctx, "one-0") }).WithTimeout(scheduleTimeout).WithPolling(interval).
			Should(HaveField("Devices", 1))
	})

	It("does not bind a gang whose All claims need more devices than the queue limit", func(ctx context.Context) {
		setup(ctx, nil, 12, 8, 8)
		submit(ctx, queue, "gang", allDevices, allDevices)
		expectNotBound(ctx, "gang-0", "gang-1")
		expectControlBound(ctx)
	})

	It("does not bind a gang of an All pod and an ExactCount pod that only fits past the queue limit", func(ctx context.Context) {
		// The All pod gets 3 or 4 devices, so together with the 2-device pod the gang needs at least 5 GPUs.
		setup(ctx, nil, 4, 3, 4)
		submit(ctx, queue, "gang", allDevices, 2)
		expectNotBound(ctx, "gang-0", "gang-1")
		expectControlBound(ctx)
	})

	It("binds a gang whose All claims fit the queue limit", func(ctx context.Context) {
		setup(ctx, nil, 16, 8, 8)
		submit(ctx, queue, "gang", allDevices, allDevices)
		Eventually(func() []*binding { return []*binding{boundTo(ctx, "gang-0"), boundTo(ctx, "gang-1")} }).
			WithTimeout(scheduleTimeout).WithPolling(interval).
			Should(ConsistOf(&binding{Node: "dra-node-0", Devices: 8}, &binding{Node: "dra-node-1", Devices: 8}))
	})
})
