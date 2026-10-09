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

package cache

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	nrtclientset "github.com/k8stopologyawareschedwg/noderesourcetopology-api/pkg/generated/clientset/versioned"
	nrtinformers "github.com/k8stopologyawareschedwg/noderesourcetopology-api/pkg/generated/informers/externalversions"
	"go.uber.org/multierr"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/informers"
	corev1informers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/kubernetes"
	corev1 "k8s.io/client-go/kubernetes/typed/core/v1"
	listv1 "k8s.io/client-go/listers/core/v1"
	k8scache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/record"
	ksf "k8s.io/kube-scheduler/framework"

	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/bindrequest_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/eviction_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/cluster_info/data_lister"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/evictor"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/status_updater"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb"
	usageapi "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/constants/status"
	k8splugins "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/k8s_internal/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/utils"
	kubeaischedulerver "github.com/kai-scheduler/api/client/clientset/versioned"
	kubeaischedulerschema "github.com/kai-scheduler/api/client/clientset/versioned/scheme"
	kubeaischedulerinfo "github.com/kai-scheduler/api/client/informers/externalversions"
	enginelisters "github.com/kai-scheduler/api/client/listers/scheduling/v2alpha2"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	enginev2alpha2 "github.com/kai-scheduler/api/scheduling/v2alpha2"
	draversionawareclient "github.com/kai-scheduler/api/utilities/resources/dra_version_aware_client"
)

func init() {
	schemeBuilder := runtime.SchemeBuilder{
		v1.AddToScheme,
	}

	utilruntime.Must(schemeBuilder.AddToScheme(kubeaischedulerschema.Scheme))
}

var terminalPodPhases = []v1.PodPhase{
	v1.PodSucceeded,
	v1.PodFailed,
}

var watchFilteredPodPhases = []v1.PodPhase{
	v1.PodFailed,
}

func filterFailedPods(options *metav1.ListOptions) {
	selectors := make([]string, 0, len(watchFilteredPodPhases))
	for _, phase := range watchFilteredPodPhases {
		selectors = append(selectors, fmt.Sprintf("status.phase!=%s", phase))
	}
	selector := strings.Join(selectors, ",")
	if options.FieldSelector == "" {
		options.FieldSelector = selector
		return
	}
	options.FieldSelector = fmt.Sprintf("%s,%s", options.FieldSelector, selector)
}

func registerSchedulerPodInformer(informerFactory informers.SharedInformerFactory) {
	informerFactory.InformerFor(&v1.Pod{}, func(client kubernetes.Interface, resyncPeriod time.Duration) k8scache.SharedIndexInformer {
		return corev1informers.NewFilteredPodInformer(
			client,
			metav1.NamespaceAll,
			resyncPeriod,
			k8scache.Indexers{k8scache.NamespaceIndex: k8scache.MetaNamespaceIndexFunc},
			filterFailedPods,
		)
	})
}

func registerPodGroupEvictionMetricHandlers(
	informer k8scache.SharedIndexInformer,
	partitionSelector labels.Selector,
	nodePoolLabelKey string,
	evictionActionNames []string,
) error {
	_, err := informer.AddEventHandler(k8scache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			if podGroup, ok := obj.(*enginev2alpha2.PodGroup); ok {
				metrics.InitPodGroupEvictionMetrics(podGroup, partitionSelector, nodePoolLabelKey, evictionActionNames)
			}
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			oldPodGroup, oldOK := oldObj.(*enginev2alpha2.PodGroup)
			newPodGroup, newOK := newObj.(*enginev2alpha2.PodGroup)
			if oldOK && newOK {
				metrics.InitPodGroupEvictionMetricsOnUpdate(
					oldPodGroup, newPodGroup, partitionSelector, nodePoolLabelKey, evictionActionNames,
				)
			}
		},
		DeleteFunc: func(obj interface{}) {
			podGroup, ok := obj.(*enginev2alpha2.PodGroup)
			if !ok {
				tombstone, tombstoneOK := obj.(k8scache.DeletedFinalStateUnknown)
				if !tombstoneOK {
					return
				}
				podGroup, ok = tombstone.Obj.(*enginev2alpha2.PodGroup)
				if !ok {
					return
				}
			}
			metrics.DeletePodGroupEvictionMetrics(podGroup, partitionSelector, nodePoolLabelKey, evictionActionNames)
		},
	})
	return err
}

// New returns a Cache implementation.
func New(schedulerCacheParams *SchedulerCacheParams) (Cache, error) {
	return newSchedulerCache(schedulerCacheParams)
}

type SchedulerCacheParams struct {
	SchedulerName               string
	NodePoolParams              *conf.SchedulingNodePoolParams
	RestrictNodeScheduling      bool
	KubeClient                  kubernetes.Interface
	KAISchedulerClient          kubeaischedulerver.Interface
	NRTClient                   nrtclientset.Interface
	UsageDBParams               *usageapi.UsageParams
	UsageDBClient               usageapi.Interface
	DetailedFitErrors           bool
	ScheduleCSIStorage          bool
	FullHierarchyFairness       bool
	AllowConsolidatingReclaim   bool
	NumOfStatusRecordingWorkers int
	UpdatePodEvictionCondition  bool
	StuckInReleasingThreshold   time.Duration
	DiscoveryClient             discovery.DiscoveryInterface
	EvictionActionNames         []string

	NoActions bool
}

type SchedulerCache struct {
	workersWaitGroup               sync.WaitGroup
	kubeClient                     kubernetes.Interface
	kubeAiSchedulerClient          kubeaischedulerver.Interface
	informerFactory                informers.SharedInformerFactory
	kubeAiSchedulerInformerFactory kubeaischedulerinfo.SharedInformerFactory
	nrtInformerFactory             nrtinformers.SharedInformerFactory
	podLister                      listv1.PodLister
	podGroupLister                 enginelisters.PodGroupLister
	clusterInfo                    *cluster_info.ClusterInfo
	usageLister                    *usagedb.UsageLister

	schedulingNodePoolParams *conf.SchedulingNodePoolParams

	Evictor       evictor.Interface
	StatusUpdater status_updater.Interface

	detailedFitErrors         bool
	restrictNodeScheduling    bool
	scheduleCSIStorage        bool
	fullHierarchyFairness     bool
	stuckInReleasingThreshold time.Duration

	noActions bool

	internalPlugins *k8splugins.K8sPlugins

	K8sClusterPodAffinityInfo
}

func newSchedulerCache(schedulerCacheParams *SchedulerCacheParams) (*SchedulerCache, error) {
	sc := &SchedulerCache{
		schedulingNodePoolParams:  schedulerCacheParams.NodePoolParams,
		restrictNodeScheduling:    schedulerCacheParams.RestrictNodeScheduling,
		detailedFitErrors:         schedulerCacheParams.DetailedFitErrors,
		scheduleCSIStorage:        schedulerCacheParams.ScheduleCSIStorage,
		fullHierarchyFairness:     schedulerCacheParams.FullHierarchyFairness,
		stuckInReleasingThreshold: schedulerCacheParams.StuckInReleasingThreshold,
		kubeClient:                draversionawareclient.NewDRAAwareClient(schedulerCacheParams.KubeClient),
		kubeAiSchedulerClient:     schedulerCacheParams.KAISchedulerClient,
	}
	sc.noActions = schedulerCacheParams.NoActions

	schedulerName := schedulerCacheParams.SchedulerName

	// Prepare event clients.
	broadcaster := newEventBroadcaster()
	// The new broadcaster objects uses watch.NewLongQueueBroadcaster(maxQueuedEvents, watch.DropIfChannelFull) under the hood.
	// This means that we need to be careful when writing events using the recorder.
	// If the broadcaster will have more then maxQueuedEvents waiting to be published, he will drop all incoming recording requests.
	if !schedulerCacheParams.NoActions {
		broadcaster.StartRecordingToSink(&corev1.EventSinkImpl{Interface: sc.kubeClient.CoreV1().Events("")})
	}
	recorder := broadcaster.NewRecorder(kubeaischedulerschema.Scheme, v1.EventSource{Component: schedulerName})

	sc.Evictor = evictor.New(sc.kubeClient, schedulerCacheParams.UpdatePodEvictionCondition)

	sc.StatusUpdater = status_updater.New(
		sc.kubeClient, sc.kubeAiSchedulerClient, recorder, schedulerCacheParams.NumOfStatusRecordingWorkers,
		sc.detailedFitErrors, sc.schedulingNodePoolParams.NodePoolLabelKey,
	)
	if schedulerCacheParams.NoActions {
		sc.StatusUpdater = status_updater.NewNoop()
	}

	sc.informerFactory = informers.NewSharedInformerFactory(sc.kubeClient, 0)
	registerSchedulerPodInformer(sc.informerFactory)
	if err := setSchedulerPodTransform(sc.informerFactory.Core().V1().Pods().Informer()); err != nil {
		return nil, fmt.Errorf("failed to set scheduler pod transform: %w", err)
	}
	if err := setSchedulerConfigMapTransform(sc.informerFactory.Core().V1().ConfigMaps().Informer()); err != nil {
		return nil, fmt.Errorf("failed to set scheduler configmap transform: %w", err)
	}
	sc.kubeAiSchedulerInformerFactory = kubeaischedulerinfo.NewSharedInformerFactory(sc.kubeAiSchedulerClient, 0)
	partitionSelector, err := sc.schedulingNodePoolParams.GetLabelSelector()
	if err != nil {
		return nil, fmt.Errorf("failed to create scheduling partition selector: %w", err)
	}
	if err := registerPodGroupEvictionMetricHandlers(
		sc.kubeAiSchedulerInformerFactory.Scheduling().V2alpha2().PodGroups().Informer(),
		partitionSelector,
		sc.schedulingNodePoolParams.NodePoolLabelKey,
		schedulerCacheParams.EvictionActionNames,
	); err != nil {
		return nil, fmt.Errorf("failed to register PodGroup eviction metric handlers: %w", err)
	}

	if err := featuregates.SetDRAFeatureGate(schedulerCacheParams.DiscoveryClient); err != nil {
		return nil, fmt.Errorf("failed to determine dynamic resource allocation availability: %w", err)
	}
	if err := featuregates.SetNodeResourceTopologyFeatureGate(schedulerCacheParams.DiscoveryClient); err != nil {
		return nil, fmt.Errorf("failed to determine node resource topology availability: %w", err)
	}
	if featuregates.NodeResourceTopologyEnabled() && schedulerCacheParams.NRTClient != nil {
		sc.nrtInformerFactory = nrtinformers.NewSharedInformerFactory(schedulerCacheParams.NRTClient, 0)
	}

	sc.internalPlugins = k8splugins.InitializeInternalPlugins(sc.kubeClient, sc.informerFactory, sc.SnapshotSharedLister())

	sc.podLister = sc.informerFactory.Core().V1().Pods().Lister()
	sc.podGroupLister = sc.kubeAiSchedulerInformerFactory.Scheduling().V2alpha2().PodGroups().Lister()

	if schedulerCacheParams.UsageDBClient != nil {
		sc.usageLister = usagedb.NewUsageLister(schedulerCacheParams.UsageDBClient,
			&schedulerCacheParams.UsageDBParams.FetchInterval.Duration,
			&schedulerCacheParams.UsageDBParams.StalenessPeriod.Duration,
			&schedulerCacheParams.UsageDBParams.WaitTimeout.Duration)
	}

	clusterInfo, err := cluster_info.New(sc.informerFactory, sc.kubeAiSchedulerInformerFactory, sc.nrtInformerFactory, sc.usageLister, sc.schedulingNodePoolParams,
		sc.restrictNodeScheduling, &sc.K8sClusterPodAffinityInfo, sc.scheduleCSIStorage, sc.fullHierarchyFairness, sc.StatusUpdater, sc.stuckInReleasingThreshold)

	if err != nil {
		return nil, fmt.Errorf("failed to create cluster info object: %w", err)
	}
	sc.clusterInfo = clusterInfo

	return sc, nil
}

func (sc *SchedulerCache) Snapshot() (*api.ClusterInfo, error) {
	sc.K8sClusterPodAffinityInfo = *NewK8sClusterPodAffinityInfo()
	snapshot, err := sc.clusterInfo.Snapshot()
	if err != nil {
		log.InfraLogger.Errorf("Error during snapshot: %v", err)
		return nil, err
	}

	// Deleting stale BindRequests is a cluster write, which a NoActions scheduler must not do.
	if !sc.noActions {
		if cleanErr := sc.cleanStaleBindRequest(snapshot.BindRequests, snapshot.FailedBindRequestsForShard); cleanErr != nil {
			log.InfraLogger.V(2).Warnf("Failed to clean stale bind requests: %v", cleanErr)
			err = multierr.Append(err, cleanErr)
		}
	}

	return snapshot, err
}

func (sc *SchedulerCache) Run(stopCh <-chan struct{}) {
	sc.informerFactory.Start(stopCh)
	sc.kubeAiSchedulerInformerFactory.Start(stopCh)
	if sc.nrtInformerFactory != nil {
		sc.nrtInformerFactory.Start(stopCh)
	}
	sc.StatusUpdater.Run(stopCh)

	if sc.usageLister != nil {
		sc.usageLister.Start(stopCh)
	}
}

func (sc *SchedulerCache) WaitForCacheSync(stopCh <-chan struct{}) {
	sc.informerFactory.WaitForCacheSync(stopCh)
	sc.kubeAiSchedulerInformerFactory.WaitForCacheSync(stopCh)
	if sc.nrtInformerFactory != nil {
		sc.nrtInformerFactory.WaitForCacheSync(stopCh)
	}

	if sc.usageLister != nil {
		sc.usageLister.WaitForCacheSync(stopCh)
	}
}

// DeletePod persists an eviction without mutating scheduler state or reporting Events.
func (sc *SchedulerCache) DeletePod(ctx context.Context, evictedPod *v1.Pod) error {
	pod, err := sc.podLister.Pods(evictedPod.Namespace).Get(evictedPod.Name)
	if err != nil {
		return err
	}

	if isTerminated(pod.Status.Phase) {
		return fmt.Errorf("received an eviction attempt for a terminated task: <%v/%v>", pod.Namespace, pod.Name)
	}
	return sc.Evictor.DeletePod(ctx, evictedPod)
}

// FinalizeEviction reports a surviving, accepted Delete request.
func (sc *SchedulerCache) FinalizeEviction(pod *v1.Pod, job *podgroup_info.PodGroupInfo,
	metadata eviction_info.EvictionMetadata, message string) error {
	if err := sc.Evictor.UpdatePodCondition(pod, message); err != nil && !apierrors.IsNotFound(err) {
		log.InfraLogger.Errorf("Failed eviction condition update for %s/%s UID %s: %v", pod.Namespace, pod.Name, pod.UID, err)
	}
	if message != "" {
		sc.StatusUpdater.Evicted(pod, job.PodGroup, metadata, message)
	}
	return nil
}

func (sc *SchedulerCache) RecordPodGroupEvictionEvent(podGroup *podgroup_info.PodGroupInfo, action string) {
	nodepool := utils.GetNodePoolNameFromLabels(
		podGroup.PodGroup.Labels,
		sc.schedulingNodePoolParams.NodePoolLabelKey,
	)
	metrics.IncPodGroupEvictionEvents(podGroup.PodGroup, nodepool, action)
}

// FinalizeBindRequest reports scheduler-owned binding results after dispatch.
func (sc *SchedulerCache) FinalizeBindRequest(taskInfo *pod_info.PodInfo, hostname string, bindError error) error {
	sc.StatusUpdater.PreBind(taskInfo.Pod)
	if bindError != nil {
		return sc.StatusUpdater.Bound(taskInfo.Pod, hostname, bindError, sc.getNodPoolName())
	}

	labelsPatch := sc.nodePoolLabelsChange(taskInfo.Pod.Labels)
	if len(labelsPatch) > 0 {
		sc.StatusUpdater.PatchPodLabels(taskInfo.Pod, labelsPatch)
	}

	return sc.StatusUpdater.Bound(taskInfo.Pod, hostname, nil, sc.getNodPoolName())
}

// +kubebuilder:rbac:groups="scheduling.run.ai",resources=bindrequests,verbs=create;update;patch
// +kubebuilder:rbac:groups="",resources=pods/finalizers,verbs=create;delete;update;patch;get;list

// PrepareBindRequest freezes plugin-selected placement for external workers.
func (sc *SchedulerCache) PrepareBindRequest(podInfo *pod_info.PodInfo, nodeName string, bindRequestAnnotations map[string]string, numa NUMAPrediction) *schedulingv1alpha2.BindRequest {
	labels := map[string]string{
		"selected-node": nodeName,
	}

	// Merge with node pool params labels
	for k, v := range sc.schedulingNodePoolParams.GetLabels() {
		labels[k] = v
	}

	bindRequest := &schedulingv1alpha2.BindRequest{
		ObjectMeta: metav1.ObjectMeta{
			Name:      podInfo.Pod.Name,
			Namespace: podInfo.Namespace,
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "v1",
				Kind:       "Pod",
				Name:       podInfo.Pod.Name,
				UID:        podInfo.Pod.UID,
			}},
			Annotations: bindRequestAnnotations,
			Labels:      labels,
		},
		Spec: schedulingv1alpha2.BindRequestSpec{
			PodName:                     podInfo.Name,
			SelectedNode:                nodeName,
			SelectedGPUGroups:           podInfo.GPUGroupIDs(),
			SelectedFractionalGpuGroups: podInfo.FractionalGpuGroupsOrDefault(),
			ReceivedResourceType:        string(podInfo.ResourceReceivedType),
			ReceivedGPU: &schedulingv1alpha2.ReceivedGPU{
				Count:   int(podInfo.AcceptedGpuRequirement.GetNumOfGpuDevices()),
				Portion: fmt.Sprintf("%.2f", podInfo.AcceptedGpuRequirement.GpuFractionalPortion()),
			},
			ResourceClaimAllocations:        podInfo.ResourceClaimInfo.ToSlice(),
			ExtendedResourceClaimAllocation: podInfo.ExtendedResourceClaimAllocation(),
			PredictedNUMAZones:              numa.Zones,
			PredictedNUMAMemoryGroups:       numa.MemoryGroups,
		},
	}

	return bindRequest.DeepCopy()
}

// CreateBindRequest performs only the API operation.
func (sc *SchedulerCache) CreateBindRequest(ctx context.Context, request *schedulingv1alpha2.BindRequest) (*schedulingv1alpha2.BindRequest, error) {
	return sc.kubeAiSchedulerClient.SchedulingV1alpha2().BindRequests(request.Namespace).Create(ctx, request, metav1.CreateOptions{})
}

// GetBindRequest bypasses informer lag when a Create already exists.
func (sc *SchedulerCache) GetBindRequest(ctx context.Context, namespace, name string) (*schedulingv1alpha2.BindRequest, error) {
	return sc.kubeAiSchedulerClient.SchedulingV1alpha2().BindRequests(namespace).Get(ctx, name, metav1.GetOptions{})
}

// PublishBindRequest exposes accepted reservations before the next snapshot.
func (sc *SchedulerCache) PublishBindRequest(request *schedulingv1alpha2.BindRequest) error {
	return sc.kubeAiSchedulerInformerFactory.Scheduling().V1alpha2().BindRequests().Informer().GetStore().Add(request.DeepCopy())
}

func (sc *SchedulerCache) getNodPoolName() string {
	if sc.schedulingNodePoolParams.NodePoolLabelValue != "" {
		return sc.schedulingNodePoolParams.NodePoolLabelValue
	}
	return "default"
}

func (sc *SchedulerCache) nodePoolLabelsChange(currentLabels map[string]string) map[string]any {
	labels := map[string]any{}
	if sc.schedulingNodePoolParams.NodePoolLabelKey == "" {
		return labels
	}
	if sc.schedulingNodePoolParams.NodePoolLabelValue == "" {
		return labels
	}
	if value, found := currentLabels[sc.schedulingNodePoolParams.NodePoolLabelKey]; found && value == sc.schedulingNodePoolParams.NodePoolLabelValue {
		return labels
	}
	labels[sc.schedulingNodePoolParams.NodePoolLabelKey] = sc.schedulingNodePoolParams.NodePoolLabelValue
	return labels
}

func (sc *SchedulerCache) String() string {
	str := "Cache:\n"

	return str
}

// RecordJobStatusEvent records related events according to job status.
func (sc *SchedulerCache) RecordJobStatusEvent(
	job *podgroup_info.PodGroupInfo,
	resolveDetailedFitErrors func(
		*podgroup_info.PodGroupInfo,
		*pod_info.PodInfo,
	) ([]*common_info.TasksFitError, error),
) error {
	return sc.StatusUpdater.RecordJobStatusEvent(job, resolveDetailedFitErrors)
}

func (sc *SchedulerCache) TaskPipelined(task *pod_info.PodInfo, message string) {
	sc.StatusUpdater.Pipelined(task.Pod, message)
}

// +kubebuilder:rbac:groups="scheduling.run.ai",resources=bindrequests,verbs=delete

// Clean Stale BindRequest
func (sc *SchedulerCache) cleanStaleBindRequest(
	snapshotBindRequests bindrequest_info.BindRequestMap,
	failedBindRequestsForShard []*bindrequest_info.BindRequestInfo,
) error {
	var err error

	deletionsCompleted := sync.WaitGroup{}
	errChan := make(chan error, len(failedBindRequestsForShard)+len(snapshotBindRequests))

	deleteBindRequest := func(bri *bindrequest_info.BindRequestInfo) {
		if deleteError := sc.kubeAiSchedulerClient.SchedulingV1alpha2().BindRequests(
			bri.Namespace).Delete(context.Background(), bri.Name, metav1.DeleteOptions{}); deleteError != nil {
			errChan <- fmt.Errorf(
				"failed to delete stale bind request <%v/%v>: %v",
				bri.Namespace, bri.Name, deleteError)
		}
		deletionsCompleted.Done()
	}

	for _, bindRequest := range failedBindRequestsForShard {
		deletionsCompleted.Add(1)
		go deleteBindRequest(bindRequest)
	}

	for _, bindRequest := range snapshotBindRequests {
		if bindRequest.IsFailed() {
			deletionsCompleted.Add(1)
			go deleteBindRequest(bindRequest)
		}
	}

	deletionsCompleted.Wait()
	close(errChan)
	for errFromChannel := range errChan {
		if errFromChannel != nil {
			err = multierr.Append(err, errFromChannel)
		}
	}

	return err
}

func isTerminated(phase v1.PodPhase) bool {
	for _, terminalPhase := range terminalPodPhases {
		if phase == terminalPhase {
			return true
		}
	}
	return false
}

func (sc *SchedulerCache) KubeClient() kubernetes.Interface {
	return sc.kubeClient
}

func (sc *SchedulerCache) KubeInformerFactory() informers.SharedInformerFactory {
	return sc.informerFactory
}

func (sc *SchedulerCache) SnapshotSharedLister() ksf.NodeInfoLister {
	return &sc.K8sClusterPodAffinityInfo
}

func (sc *SchedulerCache) InternalK8sPlugins() *k8splugins.K8sPlugins {
	return sc.internalPlugins
}

// GetDataLister returns the DataLister from the cluster info
func (sc *SchedulerCache) GetDataLister() data_lister.DataLister {
	selector, err := sc.schedulingNodePoolParams.GetLabelSelector()
	if err != nil {
		log.InfraLogger.Errorf("Failed to get label selector: %v", err)
		return nil
	}
	return data_lister.New(sc.informerFactory, sc.kubeAiSchedulerInformerFactory, sc.nrtInformerFactory, sc.usageLister, selector)
}

// newEventBroadcaster keys client-go's per-object event budget on reason too, so status events
// re-sent every cycle cannot starve Evict events.
func newEventBroadcaster() record.EventBroadcaster {
	return record.NewBroadcaster(record.WithCorrelatorOptions(record.CorrelatorOptions{
		SpamKeyFunc: func(e *v1.Event) string {
			return string(e.InvolvedObject.UID) + "/" + e.Type + "/" + e.Reason
		},
	}))
}

func (sc *SchedulerCache) Evict(evictedPod *v1.Pod, evictedPodGroup *podgroup_info.PodGroupInfo,
	evictionMetadata eviction_info.EvictionMetadata, message string) error {
	pod, err := sc.podLister.Pods(evictedPod.Namespace).Get(evictedPod.Name)
	if err != nil {
		return err
	}

	podGroup, err := sc.podGroupLister.PodGroups(evictedPodGroup.Namespace).Get(
		evictedPodGroup.Name)
	if err != nil {
		return err
	}

	if isTerminated(pod.Status.Phase) {
		return fmt.Errorf("received an eviction attempt for a terminated task: <%v/%v>", pod.Namespace, pod.Name)
	}

	sc.evict(pod, podGroup, evictionMetadata, message)
	return nil
}

func (sc *SchedulerCache) evict(evictedPod *v1.Pod, evictedPodGroup *enginev2alpha2.PodGroup, evictionMetadata eviction_info.EvictionMetadata, message string) {
	sc.workersWaitGroup.Add(1)
	go func() {
		defer sc.workersWaitGroup.Done()
		if len(message) > 0 {
			sc.StatusUpdater.Evicted(evictedPod, evictedPodGroup, evictionMetadata, message)
		}

		log.InfraLogger.V(6).Do(func() {
			log.InfraLogger.Infof("Evicting pod %v/%v, reason: %v, message: %v",
				evictedPod.Namespace, evictedPod.Name, status.Preempted, message)
		})
		err := sc.Evictor.Evict(evictedPod, message)
		if err != nil {
			log.InfraLogger.Errorf("Failed to evict pod: %v/%v, error: %v", evictedPod.Namespace, evictedPod.Name, err)
		}
	}()
}

func (sc *SchedulerCache) WaitForWorkers(stopCh <-chan struct{}) {
	done := make(chan struct{})
	go func() {
		sc.workersWaitGroup.Wait()
		close(done)
	}()
	select {
	case <-stopCh:
	case <-done:
	}
}

// Bind binds task to the target host.
func (sc *SchedulerCache) Bind(taskInfo *pod_info.PodInfo, hostname string, bindRequestAnnotations map[string]string, numa NUMAPrediction) error {
	startTime := time.Now()
	defer metrics.UpdateTaskBindDuration(startTime)
	sc.StatusUpdater.PreBind(taskInfo.Pod)

	log.InfraLogger.V(3).Infof(
		"Creating bind request for task <%v/%v> to node <%v> gpuGroup: <%v>, requires: <%v> GPUs",
		taskInfo.Namespace, taskInfo.Name, hostname, taskInfo.GPUGroupIDs(), taskInfo.ResReqVector)
	if bindRequestError := sc.createBindRequest(taskInfo, hostname, bindRequestAnnotations, numa); bindRequestError != nil {
		return sc.StatusUpdater.Bound(taskInfo.Pod, hostname, bindRequestError, sc.getNodPoolName())
	}

	labelsPatch := sc.nodePoolLabelsChange(taskInfo.Pod.Labels)
	if len(labelsPatch) > 0 {
		sc.StatusUpdater.PatchPodLabels(taskInfo.Pod, labelsPatch)
	}

	return sc.StatusUpdater.Bound(taskInfo.Pod, hostname, nil, sc.getNodPoolName())
}

func (sc *SchedulerCache) createBindRequest(task *pod_info.PodInfo, node string, annotations map[string]string, numa NUMAPrediction) error {
	request := sc.PrepareBindRequest(task, node, annotations, numa)
	created, err := sc.CreateBindRequest(context.TODO(), request)
	if err != nil {
		return err
	}
	if err := sc.PublishBindRequest(created); err != nil {
		log.InfraLogger.Warningf("Failed to add BindRequest <%s/%s> to informer store: %v", created.Namespace, created.Name, err)
	}
	return nil
}
