// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	ginkgotypes "github.com/onsi/ginkgo/v2/types"
	. "github.com/onsi/gomega"
	kwok "github.com/run-ai/kwok-operator/api/v1beta1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	runtimeClient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	schedulerconfig "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/configurations"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/constant/labels"
	testcontext "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/context"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/fillers"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd/crd"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/resources/rd/queue"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/testconfig"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/utils"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/wait"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/wait/watcher"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/scale/topology"
	"github.com/kai-scheduler/api/constants"
	"github.com/kai-scheduler/api/kai/v1/common"
	kaiv1alpha1 "github.com/kai-scheduler/api/kai/v1alpha1"
	v2 "github.com/kai-scheduler/api/scheduling/v2"
	"github.com/kai-scheduler/api/scheduling/v2alpha2"
)

var _ = ReportAfterSuite("report failed test suite if needed", func(report Report) {
	for _, specReport := range report.SpecReports {
		if specReport.Failed() {
			name := specReport.FullText()
			if name == "" {
				name = specReport.LeafNodeType.String()
			}
			if err := writeTestResults(name, false, map[string]interface{}{
				"state":   specReport.State.String(),
				"message": specReport.Failure.Message,
			}); err != nil {
				GinkgoLogr.Error(err, "Failed to write test results")
			}
		}
	}
})

const (
	scaleWorkloadTimeout = maxFlowTimeoutMinutes * time.Minute
	scaleCleanupTimeout  = 30 * time.Minute
)

var scaleClusterCleanup func(context.Context)

var _ = AfterSuite(func(ctx context.Context) {
	if scaleClusterCleanup != nil {
		scaleClusterCleanup(ctx)
	}
}, NodeTimeout(scaleCleanupTimeout))

var _ = Describe("Kwok scale test", Ordered, ContinueOnFailure, Label(labels.Scale), func() {
	var (
		testCtx                   *testcontext.TestContext
		parentQueue               *v2.Queue
		sanityTestQueue           *v2.Queue
		noGPUQuotaQueue           *v2.Queue
		reclaimSingleGPUJobsQueue *v2.Queue
		reclaimMultiNodeQueue     *v2.Queue
		fillerQueue               *v2.Queue
		sanityQueueGPU            v2.QueueResource

		priorityClass string

		numberOfNodes int
	)

	BeforeAll(func(ctx context.Context) {
		var err error

		numberOfNodes = defaultNumberOfNodes
		nodeCountEnvValue := os.Getenv("NODE_COUNT")
		if len(nodeCountEnvValue) > 0 {
			if value, err := strconv.Atoi(nodeCountEnvValue); err == nil {
				numberOfNodes = value
			} else {
				GinkgoLogr.Error(err, "failed to read NODE_COUNT environment variable")
			}
		}

		testCtx = testcontext.GetConnectivity(ctx, Default)

		crd.SkipIfCrdIsNotInstalled(ctx, testCtx.KubeConfig, "stages.kwok.x-k8s.io", "v1alpha1")
		crd.SkipIfCrdIsNotInstalled(ctx, testCtx.KubeConfig, "nodepools.kwok.sigs.run-ai.com", "v1beta1")
		originalFlowTimeout := watcher.FlowTimeout
		scaleClusterCleanup = func(ctx context.Context) {
			defer func() { watcher.FlowTimeout = originalFlowTimeout }()
			testCtx.ClusterCleanup(ctx)
			Expect(rd.DeleteAllE2EPriorityClasses(ctx, testCtx.ControllerClient)).To(Succeed())
		}

		queues := v2.QueueList{}
		Expect(testCtx.ControllerClient.List(ctx, &queues)).To(Succeed())
		for _, queueToClean := range queues.Items {
			cleanupTestQueue(ctx, testCtx, &queueToClean)
		}
		schedulerconfig.EnableScheduler(ctx, testCtx)

		parentQueue = queue.CreateQueueObject("parent-"+utils.GenerateRandomK8sName(10), "")
		fillerQueue = queue.CreateQueueObject("filler-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
		sanityTestQueue = queue.CreateQueueObject("sanity-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
		sanityQueueGPU = sanityTestQueue.Spec.Resources.GPU

		noGPUQuotaQueue = queue.CreateQueueObject("no-quota-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
		noGPUQuotaQueue.Spec.Resources.GPU = v2.QueueResource{
			Quota:           0,
			OverQuotaWeight: 0,
			Limit:           0,
		}

		priorityClass, err = rd.CreatePreemptiblePriorityClass(ctx, testCtx.KubeClientset)
		Expect(err).NotTo(HaveOccurred())

		testCtx.InitQueues([]*v2.Queue{
			fillerQueue, sanityTestQueue, parentQueue, noGPUQuotaQueue,
		})

		watcher.FlowTimeout = maxFlowTimeoutMinutes * time.Minute
	}, NodeTimeout(scaleWorkloadTimeout))

	AfterEach(func(ctx context.Context) {
		if scaleClusterCleanup == nil {
			return
		}
		report := CurrentSpecReport()
		if report.Failed() {
			GinkgoLogr.Info("Cleaning up after scale test failure", "spec", report.FullText(), "failure", report.Failure.Message)
		}
		for _, testQueue := range testCtx.Queues {
			// The filler workloads are shared by all specs in the big cluster.
			if fillerQueue == nil || testQueue.Name != fillerQueue.Name {
				cleanupTestQueue(ctx, testCtx, testQueue)
			}
		}
		if report.Failed() {
			// A workload can time out while the scheduler is disabled for submission.
			schedulerconfig.EnableScheduler(ctx, testCtx)
		}
	}, NodeTimeout(scaleCleanupTimeout))

	AfterEach(func() {
		// Abort inside teardown so Ginkgo also runs active container teardown.
		abortOnScaleCleanupFailure(CurrentSpecReport())
	})

	ReportAfterEach(abortOnScaleCleanupFailure)

	Context("Topology", Ordered, func() {
		var (
			originalNodePools []kwok.NodePool
			topologyNodePools []kwok.NodePool

			clusterTopology kaiv1alpha1.Topology

			topologyConfig topologyScaleConfig
			topologyLevels []topology.TopologyLevel
			nodesPerDomain int
			totalNodes     int
			topologyName   string
		)
		BeforeAll(func(ctx context.Context) {
			crd.SkipIfCrdIsNotInstalled(ctx, testCtx.KubeConfig, "topologies.kai.scheduler", "v1alpha1")
			var err error
			totalNodes, err = topologyNodeCount(numberOfNodes)
			Expect(err).NotTo(HaveOccurred())
			topologyConfig, err = topologyConfigForNodeCount(totalNodes)
			Expect(err).NotTo(HaveOccurred())
			topologyLevels = topologyConfig.levels()
			nodesPerDomain = topologyConfig.nodesPerRack
			GinkgoLogr.Info("Configuring topology scale",
				"requestedNodeCount", numberOfNodes,
				"topologyNodeCount", totalNodes,
			)

			updateFakeGPUOperatorGPUsPerNode(ctx, testCtx)

			var nodePools kwok.NodePoolList
			Expect(testCtx.ControllerClient.List(ctx, &nodePools)).To(Succeed())

			originalNodePools = nodePools.DeepCopy().Items
			for _, nodePool := range nodePools.Items {
				baseNodePool := nodePool.DeepCopy()
				nodePool.Spec.NodeCount = 0
				Expect(testCtx.ControllerClient.Patch(ctx, &nodePool, runtimeClient.MergeFrom(baseNodePool))).To(Succeed(), "Failed to scale node pool to 0", "nodePool", nodePool.Name)
			}

			topologyName = "e2e-topology-tree"
			clusterTopology = topology.GenerateTopology(topologyLevels, topologyName)
			Expect(testCtx.ControllerClient.Create(ctx, &clusterTopology)).To(Succeed())

			topologyNodePools = topology.GenerateNodePools(topologyLevels, nodesPerDomain, map[string]string{"test": "topology-e2e"})
			Expect(topologyNodePools).To(HaveLen(topologyConfig.nodePoolCount()))
			Expect(createTopologyNodePools(ctx, testCtx, topologyNodePools)).To(Succeed())

			startTime := time.Now()
			wait.ForExactlyNKWOKOperatorNodePools(ctx, testCtx.ControllerClient, map[string]string{"test": "topology-e2e"}, len(topologyNodePools))
			duration := time.Since(startTime)
			GinkgoLogr.Info("Time to create and wait for topology node pools", "duration", duration)

			startTime = time.Now()
			wait.ForAtLeastNNodes(ctx, testCtx.ControllerClient, map[string]string{"test": "topology-e2e"}, totalNodes)
			duration = time.Since(startTime)
			GinkgoLogr.Info("Time to wait for topology nodes to be ready", "duration", duration)

			startTime = time.Now()
			wait.ForGPUOPeratorUpdateOnKWOKNodes(ctx, testCtx.ControllerClient, totalNodes, gpusPerNode)
			duration = time.Since(startTime)
			GinkgoLogr.Info("Time to wait for GPU operator to update topology nodes", "duration", duration)
		}, NodeTimeout(scaleWorkloadTimeout))

		AfterAll(func(ctx context.Context) {
			if originalNodePools == nil && topologyName == "" {
				return
			}
			if clusterTopology.Name != "" {
				Expect(deleteObjectWithRetries(ctx, testCtx.ControllerClient, &clusterTopology)).
					To(Succeed(), "Failed to delete cluster topology")
			}

			Expect(deleteAllOfWithRetries(ctx, testCtx.ControllerClient, &kwok.NodePool{},
				runtimeClient.MatchingLabels{"test": "topology-e2e"})).
				To(Succeed(), "Failed to delete topology node pools")

			wait.ForExactlyNKWOKOperatorNodePools(ctx, testCtx.ControllerClient, map[string]string{"test": "topology-e2e"}, 0)
			Eventually(ctx, func(g Gomega) {
				var nodes v1.NodeList
				g.Expect(testCtx.ControllerClient.List(ctx, &nodes,
					runtimeClient.MatchingLabels{"test": "topology-e2e"})).To(Succeed())
				g.Expect(nodes.Items).To(BeEmpty())
			}).WithPolling(podsPollIntervalSeconds * time.Second).Should(Succeed())

			originalNodeCount := 0
			for _, nodePool := range originalNodePools {
				originalNodeCount += int(nodePool.Spec.NodeCount)
				baseNodePool := nodePool.DeepCopy()
				baseNodePool.Spec.NodeCount = 0
				Expect(retryScaleWrite(ctx, func() error {
					return testCtx.ControllerClient.Patch(ctx, &nodePool, runtimeClient.MergeFrom(baseNodePool))
				})).To(Succeed(), "Failed to restore node pool %s", nodePool.Name)
				wait.ForKWOKOperatorNodePool(ctx, testCtx.ControllerClient, nodePool.Name)
			}
			wait.ForAtLeastNNodes(ctx, testCtx.ControllerClient, map[string]string{"type": "kwok"}, originalNodeCount)
		}, NodeTimeout(scaleCleanupTimeout))

		It("Allocate single distributed job with preferred topology", func(ctx context.Context) {
			distributedJobsScaleTestInternal(ctx, testCtx, sanityTestQueue,
				1, legacyTopologyWorkloadPods, 2, "Allocate with preferred topology", totalNodes,
				&v2alpha2.TopologyConstraint{
					PreferredTopologyLevel: topologyLevels[2].Name,
					Topology:               topologyName,
				})
		}, NodeTimeout(scaleWorkloadTimeout))

		It("Allocate single distributed job without preferred topology", func(ctx context.Context) {
			distributedJobsScaleTestInternal(ctx, testCtx, sanityTestQueue,
				1, legacyTopologyWorkloadPods, 2, "Allocate without preferred topology", totalNodes,
				nil)
		}, NodeTimeout(scaleWorkloadTimeout))

		Context("Workload scale scenarios", Ordered, func() {
			var topologyReclaimQueue *v2.Queue

			BeforeAll(func(ctx context.Context) {
				Expect(patchQueueGPU(ctx, testCtx, sanityTestQueue, v2.QueueResource{
					Quota: 0, OverQuotaWeight: 1, Limit: -1,
				})).To(Succeed())

				topologyReclaimQueue = queue.CreateQueueObject(
					"topology-reclaim-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
				topologyReclaimQueue.Spec.Resources.GPU.Quota = float64(totalNodes * gpusPerNode / 2)
				testCtx.AddQueues(ctx, []*v2.Queue{topologyReclaimQueue})
			}, NodeTimeout(scaleWorkloadTimeout))

			AfterAll(func(ctx context.Context) {
				Expect(patchQueueGPU(ctx, testCtx, sanityTestQueue, sanityQueueGPU)).To(Succeed())
			}, NodeTimeout(scaleCleanupTimeout))

			It("workload scale scenario: disaggregated inference allocation and reclaim", func(ctx context.Context) {
				victimBatchLabels := disaggregatedInferenceAllocate(
					ctx, testCtx, sanityTestQueue, totalNodes, topologyName)
				disaggregatedInferenceReclaim(
					ctx, testCtx, sanityTestQueue, topologyReclaimQueue,
					totalNodes, topologyName, victimBatchLabels)
			}, NodeTimeout(scaleWorkloadTimeout))

			It("workload scale scenario: zone-constrained hero job reclaim", func(ctx context.Context) {
				_, _, fillerJobs, _ := fillClusterWithJobs(
					ctx, testCtx, sanityTestQueue, true, totalNodes, SingleGPURequirement)
				heroJobReclaim(
					ctx, testCtx, sanityTestQueue, topologyReclaimQueue,
					topologyConfig.nodesPerZone(), fillerJobs, topologyName)
			}, NodeTimeout(scaleWorkloadTimeout))
		})
	})

	Context("Big cluster", Ordered, func() {
		BeforeAll(func(ctx context.Context) {
			GinkgoLogr.Info("Updating fake GPU operator GPUs per node")
			updateFakeGPUOperatorGPUsPerNode(ctx, testCtx)

			GinkgoLogr.Info("Setting up managed node pool to 0 nodes")
			managedNodePool := kwok.NodePool{
				ObjectMeta: metav1.ObjectMeta{
					Name: KWOKOperatorNodePoolName,
				},
			}
			Expect(testCtx.ControllerClient.Get(ctx, runtimeClient.ObjectKeyFromObject(&managedNodePool), &managedNodePool)).To(Succeed())

			originalManagedNodePool := managedNodePool.DeepCopy()
			managedNodePool.Spec.NodeCount = int32(0)

			Expect(testCtx.ControllerClient.Patch(
				ctx, &managedNodePool, runtimeClient.MergeFrom(originalManagedNodePool))).NotTo(HaveOccurred())

			wait.ForKWOKOperatorNodePool(ctx, testCtx.ControllerClient, managedNodePool.Name)
			wait.ForZeroKWOKNodes(ctx, testCtx.ControllerClient) // Wait until all kwok nodes are deleted

			GinkgoLogr.Info("Filling all existing nodes with single GPU jobs to avoid fair share calculation issues")
			_, _, err := fillers.FillAllNodesWithJobs(
				ctx, testCtx, fillerQueue,
				SingleGPURequirement, nil, nil, priorityClass,
			)
			Expect(err).To(Succeed())

			originalManagedNodePool = managedNodePool.DeepCopy()
			managedNodePool.Spec.NodeCount = int32(numberOfNodes)

			GinkgoLogr.Info("Setting up managed node pool. ", "numberOfNodes", numberOfNodes, "gpusPerNode", gpusPerNode)
			Expect(testCtx.ControllerClient.Patch(
				ctx, &managedNodePool, runtimeClient.MergeFrom(originalManagedNodePool))).NotTo(HaveOccurred())

			wait.ForKWOKOperatorNodePool(ctx, testCtx.ControllerClient, managedNodePool.Name)
			wait.ForGPUOPeratorUpdateOnKWOKNodes(ctx, testCtx.ControllerClient, numberOfNodes, gpusPerNode)
		}, NodeTimeout(scaleWorkloadTimeout))

		Context("Sanity Fill Cluster", Ordered, func() {
			Context("scheduler disabled during job creation", func() {
				It("fill cluster with single GPU Jobs", func(ctx context.Context) {
					basicScaleTest(
						ctx, testCtx, "Fill Cluster with single GPU Jobs",
						sanityTestQueue, true, numberOfNodes,
					)
				}, NodeTimeout(scaleWorkloadTimeout))
			})

			Context("all services are running during job creation", func() {
				It("fill cluster with single GPU Jobs", func(ctx context.Context) {
					basicScaleTest(
						ctx, testCtx, "Fill Cluster with single GPU Jobs - scheduler is running while submitting jobs",
						sanityTestQueue, false, numberOfNodes,
					)
				}, NodeTimeout(scaleWorkloadTimeout))
			})
		})

		Context("Whole GPU Tests", Ordered, func() {
			It("schedules jobs with pending tasks in background", func(ctx context.Context) {
				creationErrors := make(chan error, pendingBackgroundTasks)
				var wg sync.WaitGroup
				for range pendingBackgroundTasks {
					wg.Add(1)
					go func() {
						defer wg.Done()
						_, err := createJobObjectForKwok(
							ctx, testCtx, noGPUQuotaQueue,
							SingleGPURequirement, map[string]string{},
						)
						if err != nil {
							creationErrors <- err
						}
					}()
				}
				wg.Wait()
				close(creationErrors)

				var creationError error
				for err := range creationErrors {
					creationError = errors.Join(creationError, err)
				}
				Expect(creationError).NotTo(HaveOccurred(), "Failed to create some pending background jobs")

				wait.ForAtLeastNPodCreation(ctx, testCtx.ControllerClient, metav1.LabelSelector{
					MatchLabels: map[string]string{
						testconfig.GetConfig().QueueLabelKey: noGPUQuotaQueue.Name,
					},
				}, pendingBackgroundTasks)

				basicScaleTest(
					ctx, testCtx, fmt.Sprintf(
						"Fill Cluster with single GPU Jobs with %v pending tasks in background", pendingBackgroundTasks,
					),
					sanityTestQueue, true, numberOfNodes,
				)
			}, NodeTimeout(scaleWorkloadTimeout))

			Context("Reclaim", func() {
				BeforeAll(func(ctx context.Context) {
					Expect(patchQueueGPU(ctx, testCtx, sanityTestQueue, v2.QueueResource{
						Quota:           0,
						OverQuotaWeight: 0,
						Limit:           -1,
					})).To(Succeed())

					reclaimSingleGPUJobsQueue = queue.CreateQueueObject("reclaim-single-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
					testCtx.AddQueues(ctx, []*v2.Queue{reclaimSingleGPUJobsQueue})
				}, NodeTimeout(scaleWorkloadTimeout))

				AfterAll(func(ctx context.Context) {
					Expect(patchQueueGPU(ctx, testCtx, sanityTestQueue, sanityQueueGPU)).To(Succeed())
				}, NodeTimeout(scaleCleanupTimeout))

				Context("Single GPU Reclaimees", func() {
					BeforeEach(func(ctx context.Context) {
						fillClusterWithJobs(ctx, testCtx, sanityTestQueue, true, numberOfNodes, SingleGPURequirement)
					}, NodeTimeout(scaleWorkloadTimeout))

					Context("measure reclaim failure time", func() {
						BeforeAll(func(ctx context.Context) {
							Expect(patchQueueGPU(ctx, testCtx, sanityTestQueue, v2.QueueResource{
								Quota:           float64((numberOfNodes * gpusPerNode) - (defaultPodsPerDistributedJob * gpusPerNode) + 1),
								OverQuotaWeight: 0,
								Limit:           -1,
							})).To(Succeed())
						}, NodeTimeout(scaleWorkloadTimeout))

						AfterAll(func(ctx context.Context) {
							Expect(patchQueueGPU(ctx, testCtx, sanityTestQueue, v2.QueueResource{
								Quota:           0,
								OverQuotaWeight: 0,
								Limit:           -1,
							})).To(Succeed())
						}, NodeTimeout(scaleCleanupTimeout))

						It("measure time for reclaim to fail on distributed job last pod", func(ctx context.Context) {
							averageTimeToUnschedulable, samples := measureUnschedulableDelayInSeconds(
								ctx, testCtx, reclaimSingleGPUJobsQueue,
								func(ctx context.Context, testCtx *testcontext.TestContext, queue *v2.Queue) (*rd.JobResult, error) {
									return createDistributedJobForKwok(
										ctx, testCtx, queue,
										v1.ResourceRequirements{
											Limits: map[v1.ResourceName]resource.Quantity{
												constants.NvidiaGpuResource: *resource.NewQuantity(int64(gpusPerNode), resource.DecimalSI),
											},
										}, defaultPodsPerDistributedJob,
										map[string]string{}, nil,
									)
								},
							)
							Expect(writeTestResults(
								"Average time to unschedulable for distributed job", true,
								mergeDetails(map[string]interface{}{
									"nodes":                numberOfNodes,
									"pods":                 defaultPodsPerDistributedJob,
									"total requested gpus": defaultPodsPerDistributedJob * gpusPerNode,
									"average time to unschedulable (seconds)": averageTimeToUnschedulable,
								}, sampleLatencyDetails(samples)),
							)).To(Succeed())
						}, NodeTimeout(scaleWorkloadTimeout))
					})

					Context("measure reclaim time", func() {
						BeforeEach(func(ctx context.Context) {
							GinkgoLogr.Info("Wait for pods in sanity queue to come back up")
							wait.ForPodCountInNamespace(ctx, testCtx.ControllerClient, sanityTestQueue, numberOfNodes*gpusPerNode, maxFlowTimeoutMinutes*time.Minute)
						}, NodeTimeout(scaleWorkloadTimeout))

						It("reclaims for one very large job", func(ctx context.Context) {
							reclaimForOneLargeJob(ctx, testCtx, reclaimSingleGPUJobsQueue, numberOfNodes/2)
						}, NodeTimeout(scaleWorkloadTimeout))

						It("reclaims single GPU Jobs at intervals to measure latency", func(ctx context.Context) {
							measureReclaimSingleGPUJob(ctx, testCtx, reclaimSingleGPUJobsQueue, numberOfNodes)
						}, NodeTimeout(scaleWorkloadTimeout))
					})

					It("reclaims many single GPU Jobs", func(ctx context.Context) {
						GinkgoLogr.Info("Wait for pods in sanity queue to come back up")
						wait.ForPodCountInNamespace(ctx, testCtx.ControllerClient, sanityTestQueue, numberOfNodes*gpusPerNode, maxFlowTimeoutMinutes*time.Minute)

						basicScaleTest(
							ctx, testCtx, fmt.Sprintf(
								"Reclaim %d single GPU Jobs", numberOfNodes*gpusPerNode,
							),
							reclaimSingleGPUJobsQueue, true, numberOfNodes,
						)
					}, NodeTimeout(scaleWorkloadTimeout))

					Context("distributed jobs", func() {
						BeforeAll(func(ctx context.Context) {
							reclaimMultiNodeQueue = queue.CreateQueueObject("reclaim-distributed-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
							testCtx.AddQueues(ctx, []*v2.Queue{reclaimMultiNodeQueue})
						}, NodeTimeout(scaleWorkloadTimeout))

						It("reclaims with distributed jobs", func(ctx context.Context) {
							distributedJobsScaleTest(ctx, testCtx, reclaimMultiNodeQueue, "Multi Node Reclaim for distributed jobs", numberOfNodes)
						}, NodeTimeout(scaleWorkloadTimeout))

						It("consolidates for many large jobs", func(ctx context.Context) {
							GinkgoLogr.Info("delete jobs from each node.", "queue", sanityTestQueue.Name)
							deleteJobsFromAllNodes(ctx, testCtx, sanityTestQueue, numberOfNodes)

							GinkgoLogr.Info("running consolidate test")
							consolidateScaleTest(ctx, testCtx, reclaimMultiNodeQueue, numberOfNodes)
						}, NodeTimeout(scaleWorkloadTimeout))
					})
				})

				Context("Full Node GPU Reclaimees", func() {
					BeforeEach(func(ctx context.Context) {
						fillClusterWithJobs(ctx, testCtx, sanityTestQueue, true, numberOfNodes, FullNodeGPURequirement)
					}, NodeTimeout(scaleWorkloadTimeout))

					Context("measure reclaim time", func() {
						BeforeEach(func(ctx context.Context) {
							GinkgoLogr.Info("Wait for pods in sanity queue to come back up")
							wait.ForPodCountInNamespace(ctx, testCtx.ControllerClient, sanityTestQueue, numberOfNodes, maxFlowTimeoutMinutes*time.Minute)
						}, NodeTimeout(scaleWorkloadTimeout))

						It("reclaims for one very large job", func(ctx context.Context) {
							reclaimForOneLargeJob(ctx, testCtx, reclaimSingleGPUJobsQueue, numberOfNodes)
						}, NodeTimeout(scaleWorkloadTimeout))
					})
				})
			})

			Context("Burst Jobs", func() {
				BeforeAll(func(ctx context.Context) {
					Expect(createPodCompletionStage(
						ctx, testCtx.ControllerClient,
						time.Second*20, time.Second*40,
					)).To(Succeed())
				}, NodeTimeout(scaleWorkloadTimeout))
				AfterAll(func(ctx context.Context) {
					Expect(runtimeClient.IgnoreNotFound(deletePodCompletionStage(ctx, testCtx.ControllerClient))).To(Succeed())
				}, NodeTimeout(scaleCleanupTimeout))

				It("Runs NCCL Simulation on empty cluster", Label(labels.NCCL), func(ctx context.Context) {
					testSucceeded, totalPods, completedPods, pendingPods, startTime := runNCCLSimulation(ctx, testCtx, sanityTestQueue, numberOfNodes)
					writeTestResults(
						"NCCL Simulation on empty cluster", testSucceeded,
						map[string]interface{}{
							"nodes":          numberOfNodes,
							"total pods":     totalPods,
							"completed pods": completedPods,
							"pending pods":   pendingPods,
							"time(seconds)":  time.Since(startTime).Seconds(),
						},
					)
				}, NodeTimeout(scaleWorkloadTimeout))

				// TODO: This can't complete in time yet, will have to wait for scale tests to run in cluster instead of from github action
				// It("Runs NCCL Simulation when cluster is initially full", func(ctx context.Context) {
				// 	sanityTestQueue.Spec.Resources.GPU = v2.QueueResource{
				// 		Quota:           0,
				// 		OverQuotaWeight: 0,
				// 		Limit:           -1,
				// 	}
				// 	Expect(testCtx.ControllerClient.Patch(ctx, sanityTestQueue, runtimeClient.MergeFrom(&v2.Queue{}))).To(Succeed())

				// 	ncclTestJobsQueue := queue.CreateQueueObject("nccl-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
				// 	testCtx.AddQueues(ctx, []*v2.Queue{ncclTestJobsQueue})
				// 	fillClusterWithJobs(ctx, testCtx, sanityTestQueue, false, numberOfNodes)
				// 	runNCCLSimulation(ctx, testCtx, ncclTestJobsQueue)
				// })
			})
		})

		Context("Workload scale scenarios", Ordered, func() {
			var elasticVictimQueue, elasticReclaimQueue *v2.Queue

			BeforeAll(func(ctx context.Context) {
				_, reclaimerPods, err := splitClusterForElasticReclaim(numberOfNodes)
				Expect(err).NotTo(HaveOccurred())

				elasticVictimQueue = queue.CreateQueueObject(
					"elastic-victim-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
				elasticVictimQueue.Spec.Resources.GPU = v2.QueueResource{
					Quota: 0, OverQuotaWeight: 1, Limit: -1,
				}
				elasticReclaimQueue = queue.CreateQueueObject(
					"elastic-reclaim-"+utils.GenerateRandomK8sName(10), parentQueue.Name)
				elasticReclaimQueue.Spec.Resources.GPU.Quota = float64(reclaimerPods * gpusPerNode)
				testCtx.AddQueues(ctx, []*v2.Queue{elasticVictimQueue, elasticReclaimQueue})
			}, NodeTimeout(scaleWorkloadTimeout))

			It("workload scale scenario: elastic distributed job reclaim", func(ctx context.Context) {
				elasticJobReclaim(ctx, testCtx, elasticVictimQueue, elasticReclaimQueue, numberOfNodes)
			}, NodeTimeout(scaleWorkloadTimeout))
		})

		Context("Fraction scale scenarios", Ordered, func() {
			var (
				fractionTiers []fractionTier
				gpuMemoryMiB  int64
			)

			BeforeAll(func(ctx context.Context) {
				originalSharingMode := currentGpuSharingMode(ctx, testCtx)
				DeferCleanup(setGpuSharingMode, testCtx, originalSharingMode, NodeTimeout(scaleCleanupTimeout))
				setGpuSharingMode(ctx, testCtx, ptr.To(common.GpuSharingModeNvFractions))
				gpuMemoryMiB = stampNvFractionsNodes(ctx, testCtx)

				fractionTiers = []fractionTier{{fractionsPerGPU: 2}, {fractionsPerGPU: 8}}
				fractionQueues := make([]*v2.Queue, 0, len(fractionTiers))
				for i := range fractionTiers {
					fractionTiers[i].queue = queue.CreateQueueObject(
						fmt.Sprintf("fractions-1-of-%d-%s", fractionTiers[i].fractionsPerGPU, utils.GenerateRandomK8sName(10)),
						parentQueue.Name)
					fractionTiers[i].queue.Spec.Resources.GPU.Quota = float64(numberOfNodes * gpusPerNode / len(fractionTiers))
					fractionQueues = append(fractionQueues, fractionTiers[i].queue)
				}
				testCtx.AddQueues(ctx, fractionQueues)

				Expect(createReservationGpuIndexStage(ctx, testCtx.ControllerClient)).To(Succeed())
			}, NodeTimeout(scaleWorkloadTimeout))

			AfterAll(func(ctx context.Context) {
				wait.ForNoReservationPods(ctx, testCtx.ControllerClient)
				Expect(runtimeClient.IgnoreNotFound(deleteReservationGpuIndexStage(ctx, testCtx.ControllerClient))).To(Succeed())
			}, NodeTimeout(scaleCleanupTimeout))

			// Two equal-priority queues, one requesting 0.5 GPU per pod and one 0.125, together filling the cluster.
			// Reports allocation time, scheduling time, bind lag and GPU utilization, and checks that no GPU is
			// over-committed. Pods are created in batches that back off if the API server throttles.
			// Simulation: a KWOK stage stands in for the reservation container. Real NvFractions requires its own
			// operator, https://github.com/kai-scheduler/gpu-fractioning.
			It("fraction scale scenario: mixed saturation", func(ctx context.Context) {
				fractionsSaturation(ctx, testCtx, fractionTiers, numberOfNodes, gpuMemoryMiB)
			}, NodeTimeout(scaleWorkloadTimeout))
		})

		Context("Research scale scenarios", Ordered, func() {
			var (
				researchQueues []*v2.Queue
				cpuNodes       int
			)

			BeforeAll(func(ctx context.Context) {
				cpuNodes = researchCPUNodeCount(numberOfNodes)
				createResearchCPUNodePool(ctx, testCtx, cpuNodes)

				queueCount := researchQueueCount(numberOfNodes)
				researchQueues = make([]*v2.Queue, queueCount)
				for i := range researchQueues {
					researchQueues[i] = queue.CreateQueueObject(
						fmt.Sprintf("research-%d-%s", i, utils.GenerateRandomK8sName(10)), parentQueue.Name)
					researchQueues[i].Spec.Resources.GPU.Quota = float64(numberOfNodes * gpusPerNode / queueCount)
				}
				testCtx.AddQueues(ctx, researchQueues)
			}, NodeTimeout(scaleWorkloadTimeout))

			AfterAll(func(ctx context.Context) {
				deleteResearchCPUNodePool(ctx, testCtx)
			}, NodeTimeout(scaleCleanupTimeout))

			// Equal-priority queues submitting GPU experiments, hierarchical RL pipelines (GPU trainer plus a rollout of
			// GPU generators and CPU environments) and CPU-only preprocessing jobs, each 5-10% of the cluster, together
			// requesting ~150% of GPU and CPU capacity. Reports p50/p95/max time to each workload's first decision,
			// allocated or unschedulable, and checks gang integrity and CPU/GPU node placement.
			// Simulation: all workloads arrive in one burst and none complete. CPU-only nodes are a test-created KWOK
			// node pool without GPUs.
			It("research scale scenario: mixed workload decision latency", func(ctx context.Context) {
				researchWorkloads(ctx, testCtx, researchQueues, numberOfNodes, cpuNodes)
			}, NodeTimeout(scaleWorkloadTimeout))
		})
	})
})

func abortOnScaleCleanupFailure(report SpecReport) {
	if !report.Failed() || report.State == ginkgotypes.SpecStateAborted {
		return
	}
	if report.Failure.FailureNodeType.Is(ginkgotypes.NodeTypesAllowedDuringCleanupInterrupt) {
		AbortSuite("Scale test cleanup failed: " + report.Failure.Message)
	}
	for _, additional := range report.AdditionalFailures {
		if additional.Failure.FailureNodeType.Is(ginkgotypes.NodeTypesAllowedDuringCleanupInterrupt) {
			AbortSuite(fmt.Sprintf("Scale test cleanup failed: %s (original failure: %s)",
				additional.Failure.Message, report.Failure.Message))
		}
	}
}

func createTopologyNodePools(
	ctx context.Context, testCtx *testcontext.TestContext, nodePools []kwok.NodePool,
) error {
	if len(nodePools) == 0 {
		return nil
	}

	workerCount := min(topologyNodePoolCreateConcurrency, len(nodePools))
	nodePoolJobs := make(chan kwok.NodePool)
	var wg sync.WaitGroup
	var lock sync.Mutex
	var creationError error
	for range workerCount {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for nodePool := range nodePoolJobs {
				if err := testCtx.ControllerClient.Create(ctx, &nodePool); err != nil {
					lock.Lock()
					creationError = errors.Join(creationError,
						fmt.Errorf("create topology node pool %s: %w", nodePool.Name, err))
					lock.Unlock()
				}
			}
		}()
	}

	for _, nodePool := range nodePools {
		nodePoolJobs <- nodePool
	}
	close(nodePoolJobs)
	wg.Wait()
	return creationError
}

func patchQueueGPU(ctx context.Context, testCtx *testcontext.TestContext, queue *v2.Queue, gpu v2.QueueResource) error {
	patch, err := json.Marshal(map[string]interface{}{
		"spec": map[string]interface{}{
			"resources": map[string]interface{}{
				"gpu": gpu,
			},
		},
	})
	if err != nil {
		return err
	}
	return retryScaleWrite(ctx, func() error {
		return testCtx.ControllerClient.Patch(ctx, queue, runtimeClient.RawPatch(types.MergePatchType, patch))
	})
}

func updateFakeGPUOperatorGPUsPerNode(ctx context.Context, testCtx *testcontext.TestContext) {
	topologyConfig := &v1.ConfigMap{}

	Expect(testCtx.ControllerClient.Get(ctx, runtimeClient.ObjectKey{
		Namespace: gpuOperatorNamespace,
		Name:      "topology",
	}, topologyConfig)).To(Succeed())

	var config interface{}
	Expect(yaml.Unmarshal([]byte(topologyConfig.Data["topology.yml"]), &config)).NotTo(HaveOccurred())

	config.(map[string]interface{})["nodePools"].(map[string]interface{})["default"].(map[string]interface{})["gpuCount"] = gpusPerNode

	bytes, err := yaml.Marshal(config)
	Expect(err).NotTo(HaveOccurred())

	topologyConfig.Data["topology.yml"] = string(bytes)
	Expect(testCtx.ControllerClient.Update(ctx, topologyConfig)).NotTo(HaveOccurred())
}
