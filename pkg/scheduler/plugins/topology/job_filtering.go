// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package topology

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"k8s.io/dynamic-resource-allocation/deviceclass/extendedresourcecache"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_status"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info/subgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
)

const (
	requiredResourceNotInDomainRatio = 1000.0
	maxAllocatableTasksRatio         = 1.0
)

type jobAllocationMetaData struct {
	maxPodResourcesVector resource_info.ResourceVector
	tasksToAllocate       []*pod_info.PodInfo
}

func (t *topologyPlugin) subSetNodesFn(
	job *podgroup_info.PodGroupInfo, subGroup *subgroup_info.SubGroupInfo, _ map[string]*subgroup_info.PodSet,
	tasks []*pod_info.PodInfo, nodeSet node_info.NodeSet,
) ([]node_info.NodeSet, error) {
	topologyTree, found := t.getJobTopology(subGroup)
	if !found {
		job.AddSimpleJobFitError(
			podgroup_info.PodSchedulingErrors,
			fmt.Sprintf("Requested topology %s does not exist", subGroup.GetTopologyConstraint().Topology))
		return []node_info.NodeSet{}, nil
	}
	if topologyTree == nil || len(tasks) == 0 {
		return []node_info.NodeSet{nodeSet}, nil
	}

	id, level, validNodes := lowestCommonDomainID(nodeSet, topologyTree.TopologyResource.Spec.Levels, subGroup.GetTopologyConstraint())
	domain, ok := topologyTree.DomainsByLevel[level][id]
	if !ok {
		return nil, fmt.Errorf("domain not found for node set in topology %s", topologyTree.Name)
	}

	relevantLevels, err := t.calculateRelevantDomainLevels(subGroup, topologyTree, domain.Level)
	if err != nil {
		return nil, err
	}

	t.treeAllocatableCleanup(topologyTree)
	calcTreeCapacity(tasks, domain)

	tasksResources, tasksCount := getTasksAllocationMetadata(tasks)

	var dbc *extendedresourcecache.ExtendedResourceCache
	if t.session != nil {
		dbc = t.session.ClusterInfo.DeviceClassByResource
	}
	if !jobFitsDomain(tasksResources, tasksCount, domain, topologyTree.VectorMap, dbc) {
		if domain.ID == rootDomainId {
			job.AddSimpleJobFitError(
				podgroup_info.PodSchedulingErrors,
				getNoTopologyMatchError(job, subGroup, topologyTree, "not enough resources in the cluster to allocate the job").Error())

		} else {
			job.AddSimpleJobFitError(
				podgroup_info.PodSchedulingErrors,
				getNoTopologyMatchError(job, subGroup, topologyTree,
					fmt.Sprintf("not enough resources in %s to allocate the job", string(domain.ID))).Error())
		}
		addSkippedNodesFitError(job, subGroup, topologyTree, nodeSet)
		return []node_info.NodeSet{}, nil
	}

	// Sorting the tree for both packing and closest preferred level domain scoring
	effectivePreferredLevel := relevantLevels[0]
	sortTree(tasksResources, domain, effectivePreferredLevel, topologyTree.VectorMap, dbc)
	if subGroup.GetTopologyConstraint().PreferredLevel != "" {
		t.subGroupNodeScores[subGroup.GetName()] = calculateNodeScores(domain, effectivePreferredLevel)
	}

	jobAllocatableDomains, err := t.getJobAllocatableDomains(job, subGroup, tasksResources, tasksCount, topologyTree, relevantLevels, dbc)
	if err != nil {
		return nil, err
	}

	if len(jobAllocatableDomains) == 0 {
		addSkippedNodesFitError(job, subGroup, topologyTree, nodeSet)
		return []node_info.NodeSet{}, nil
	}

	jobAllocatableDomains = sortDomainInfos(topologyTree, jobAllocatableDomains)

	var domainNodeSets []node_info.NodeSet
	for _, jobAllocatableDomain := range jobAllocatableDomains {
		var domainNodeSet node_info.NodeSet
		for _, node := range jobAllocatableDomain.Nodes {
			if _, ok := validNodes[node.Name]; !ok {
				continue
			}
			domainNodeSet = append(domainNodeSet, node)
		}
		domainNodeSets = append(domainNodeSets, domainNodeSet)
	}

	return domainNodeSets, nil
}

func getTasksAllocationMetadata(tasks []*pod_info.PodInfo) (resource_info.ResourceVector, int) {
	var tasksResources resource_info.ResourceVector
	for _, task := range tasks {
		if tasksResources == nil {
			tasksResources = task.ResReqVector.Clone()
		} else {
			tasksResources.Add(task.ResReqVector)
		}
	}
	tasksCount := len(tasks)
	return tasksResources, tasksCount
}

func (t *topologyPlugin) getJobTopology(subGroup *subgroup_info.SubGroupInfo) (*Info, bool) {
	if subGroup.GetTopologyConstraint() == nil {
		return nil, true
	}
	jobTopologyName := subGroup.GetTopologyConstraint().Topology
	if jobTopologyName == "" {
		return nil, true
	}
	topologyTree := t.TopologyTrees[jobTopologyName]
	if topologyTree == nil {
		return nil, false
	}
	return topologyTree, true
}

func calcTreeCapacity(tasks []*pod_info.PodInfo, domain *DomainInfo) {
	var representor *jobAllocationMetaData
	if useRepresentorPodsAccounting(tasks) {
		representor = initTasksRepresentorMetadataStruct(tasks)
	}
	includeSharedFractions := slices.ContainsFunc(tasks, func(task *pod_info.PodInfo) bool {
		return task.GpuRequirement.IsFractionalRequest()
	})
	calcSubTreeCapacity(domain, representor, includeSharedFractions)
}

func initTasksRepresentorMetadataStruct(tasksToAllocate []*pod_info.PodInfo) *jobAllocationMetaData {
	var maxPodVector resource_info.ResourceVector
	for _, podInfo := range tasksToAllocate {
		if maxPodVector == nil {
			maxPodVector = podInfo.ResReqVector.Clone()
		} else {
			maxPodVector.SetMax(podInfo.ResReqVector)
		}
	}
	return &jobAllocationMetaData{
		maxPodResourcesVector: maxPodVector,
		tasksToAllocate:       tasksToAllocate,
	}
}

func calcSubTreeCapacity(domain *DomainInfo, representor *jobAllocationMetaData, includeSharedFractions bool) {
	if representor != nil {
		domain.AllocatablePods = 0
	}

	if len(domain.Children) == 0 {
		for _, node := range domain.Nodes {
			domain.IdleOrReleasingVector.Add(node.IdleVector)
			domain.IdleOrReleasingVector.Add(node.ReleasingVector)

			var sharedGPUFractions float64
			if includeSharedFractions {
				sharedGPUFractions = node.AvailableSharedGPUFractions()
				domain.IdleOrReleasingVector.Set(resource_info.GPUIndex,
					domain.IdleOrReleasingVector.Get(resource_info.GPUIndex)+sharedGPUFractions)
			}
			if representor != nil {
				domain.AllocatablePods += calcNodeAccommodation(representor, node, sharedGPUFractions)
			}
		}
		return
	}

	for _, child := range domain.Children {
		calcSubTreeCapacity(child, representor, includeSharedFractions)
		domain.IdleOrReleasingVector.Add(child.IdleOrReleasingVector)
		if representor != nil {
			domain.AllocatablePods += child.AllocatablePods
		}
	}
}

func calcNodeAccommodation(jobAllocationMetaData *jobAllocationMetaData, node *node_info.NodeInfo, sharedGPUFractions float64) int {
	maxPodVector := jobAllocationMetaData.maxPodResourcesVector.Clone()

	onePodOnlyVector := resource_info.NewResourceVector(node.VectorMap)
	onePodOnlyVector.Set(resource_info.PodsIndex, 1)
	if maxPodVector.LessEqual(onePodOnlyVector) {
		return len(jobAllocationMetaData.tasksToAllocate)
	}

	nonAllocated := node.IdleVector.Clone()
	nonAllocated.Add(node.ReleasingVector)

	// Approximate available GPUs for topology pre-filtering. A job may request multiple
	// fractions or whole GPUs, and accounting for fragmentation precisely is not worth it
	// here — the goal is to quickly identify which topology domains could possibly fit
	// the job. Sum all available fractions from partially-used devices together with idle
	// whole GPUs and compare against the total requested GPUs. This may overcount
	// multi-device requests, but overestimation is acceptable since binding checks are exact.
	if sharedGPUFractions > 0 {
		nonAllocated.Set(resource_info.GPUIndex, nonAllocated.Get(resource_info.GPUIndex)+sharedGPUFractions)
	}

	// Zero non-GPU DRA-backed dims: they are not tracked in node vectors, so leaving
	// them in would always fail the check even when DRA can satisfy the request.
	if node.DeviceClassByResource != nil {
		for i := 0; i < len(maxPodVector); i++ {
			if i != resource_info.GPUIndex && node.DeviceClassByResource.GetDeviceClass(node.VectorMap.ResourceAt(i)) != nil {
				maxPodVector.Set(i, 0)
				nonAllocated.Set(i, 0)
			}
		}
	}
	if !maxPodVector.LessEqual(nonAllocated) {
		return 0
	}

	minPods := math.MaxInt
	for i := 0; i < len(maxPodVector); i++ {
		if maxPodVector[i] <= 0 {
			continue
		}
		pods := int(nonAllocated[i] / maxPodVector[i])
		if pods < minPods {
			minPods = pods
		}
	}

	if minPods == math.MaxInt {
		return len(jobAllocationMetaData.tasksToAllocate)
	}
	return minPods
}

func (t *topologyPlugin) getJobAllocatableDomains(
	job *podgroup_info.PodGroupInfo, subGroup *subgroup_info.SubGroupInfo, tasksResources resource_info.ResourceVector,
	tasksCount int, topologyTree *Info, relevantLevels []DomainLevel,
	dbc *extendedresourcecache.ExtendedResourceCache,
) ([]*DomainInfo, error) {
	// Validate that the domains do not clash with the chosen domain for active pods of the job
	var relevantDomainsByLevel domainsByLevel
	podSetsForAllocatedPodDomains, err := getPodSetsForAllocatedPodDomains(job, subGroup)
	if err != nil {
		return nil, err
	}
	if hasActiveAllocatedTasks(podSetsForAllocatedPodDomains) && hasTopologyRequiredConstraint(subGroup) {
		relevantDomainsByLevel = getRelevantDomainsWithAllocatedPods(podSetsForAllocatedPodDomains, topologyTree,
			DomainLevel(subGroup.GetTopologyConstraint().RequiredLevel))
	} else {
		relevantDomainsByLevel = topologyTree.DomainsByLevel
	}

	var domains []*DomainInfo
	var topLevelUnfitDomains []*DomainInfo
	for levelIndex, level := range relevantLevels {
		for _, domain := range relevantDomainsByLevel[level] {
			if !jobFitsDomain(tasksResources, tasksCount, domain, topologyTree.VectorMap, dbc) {
				if levelIndex == len(relevantLevels)-1 {
					topLevelUnfitDomains = append(topLevelUnfitDomains, domain)
				}
				continue
			}

			domains = append(domains, domain)
		}
	}

	if len(domains) == 0 {
		for _, domain := range topLevelUnfitDomains {
			job.AddJobFitError(newJobDomainFitError(job, subGroup, tasksResources, tasksCount, domain, topologyTree.VectorMap))
		}
		job.AddSimpleJobFitError(
			podgroup_info.PodSchedulingErrors,
			getNoTopologyMatchError(job, subGroup, topologyTree).Error())
		return []*DomainInfo{}, nil
	}

	return domains, nil
}

func getPodSetsForAllocatedPodDomains(
	job *podgroup_info.PodGroupInfo, subGroup *subgroup_info.SubGroupInfo,
) (map[string]*subgroup_info.PodSet, error) {
	if job.RootSubGroupSet == nil {
		return nil, fmt.Errorf("job %s/%s has no subgroup tree", job.Namespace, job.Name)
	}

	if subGroup.GetName() == subgroup_info.RootSubGroupSetName {
		return job.RootSubGroupSet.GetDescendantPodSets(), nil
	}

	if podSet, found := job.GetAllPodSets()[subGroup.GetName()]; found {
		return map[string]*subgroup_info.PodSet{subGroup.GetName(): podSet}, nil
	}

	if subGroupSet := findSubGroupSet(job.RootSubGroupSet, subGroup.GetName()); subGroupSet != nil {
		return subGroupSet.GetDescendantPodSets(), nil
	}

	return nil, fmt.Errorf("subgroup %q not found in job %s/%s", subGroup.GetName(), job.Namespace, job.Name)
}

func findSubGroupSet(root *subgroup_info.SubGroupSet, name string) *subgroup_info.SubGroupSet {
	if root.GetName() == name {
		return root
	}
	for _, child := range root.GetDirectSubgroupsSets() {
		if found := findSubGroupSet(child, name); found != nil {
			return found
		}
	}
	return nil
}

func hasActiveAllocatedTasks(podSets map[string]*subgroup_info.PodSet) bool {
	for _, podSet := range podSets {
		if podSet.GetNumActiveAllocatedTasks() > 0 {
			return true
		}
	}
	return false
}

func getRelevantDomainsWithAllocatedPods(
	podSets map[string]*subgroup_info.PodSet, topologyTree *Info, requiredLevel DomainLevel,
) domainsByLevel {
	relevantDomainsByLevel := domainsByLevel{}
	for _, domainAtRequiredLevel := range topologyTree.DomainsByLevel[requiredLevel] {
		if !hasActiveJobPodInDomain(podSets, domainAtRequiredLevel) {
			continue // if the domain at the top level does not have any active pods, then any domains under the subtree cannot satisfy the required constraint for both active and pending pods
		}
		addSubTreeToDomainMap(domainAtRequiredLevel, relevantDomainsByLevel)
	}
	return relevantDomainsByLevel
}

func hasActiveJobPodInDomain(podSets map[string]*subgroup_info.PodSet, domain *DomainInfo) bool {
	for _, podSet := range podSets {
		for _, pod := range podSet.GetPodInfos() {
			if pod_status.IsActiveAllocatedStatus(pod.Status) {
				podInDomain := domain.Nodes[pod.NodeName] != nil
				if podInDomain {
					return true
				}
			}
		}
	}
	return false
}

func addSubTreeToDomainMap(domain *DomainInfo, domainsMap domainsByLevel) {
	if domainsMap[domain.Level] == nil {
		domainsMap[domain.Level] = map[DomainID]*DomainInfo{}
	}
	for _, childDomain := range domain.Children {
		addSubTreeToDomainMap(childDomain, domainsMap)
	}
	domainsMap[domain.Level][domain.ID] = domain
}

func hasTopologyRequiredConstraint(subGroup *subgroup_info.SubGroupInfo) bool {
	return subGroup.GetTopologyConstraint().RequiredLevel != ""
}

func jobFitsDomain(tasksResources resource_info.ResourceVector, tasksCount int, domain *DomainInfo,
	vectorMap *resource_info.ResourceVectorMap, dbc *extendedresourcecache.ExtendedResourceCache) bool {
	if domain.AllocatablePods != allocatablePodsNotSet {
		return domain.AllocatablePods >= tasksCount
	}
	jobRatio := getJobRatioToFreeResources(tasksResources, domain, vectorMap, dbc)
	return resource_info.LessOrEqualWithTolerance(jobRatio, maxAllocatableTasksRatio)
}

// newJobDomainFitError explains why jobFitsDomain returned false for the domain.
func newJobDomainFitError(job *podgroup_info.PodGroupInfo, subGroup *subgroup_info.SubGroupInfo,
	tasksResources resource_info.ResourceVector, tasksCount int, domain *DomainInfo,
	vectorMap *resource_info.ResourceVectorMap) *common_info.TopologyFitError {
	if domain.AllocatablePods != allocatablePodsNotSet {
		return common_info.NewTopologyFitError(
			job.Name, subGroup.GetName(), job.Namespace, string(domain.ID), common_info.UnschedulableWorkloadReason,
			[]string{fmt.Sprintf("node-group %s can allocate only %d of %d required pods", domain.ID, domain.AllocatablePods, tasksCount)})
	}
	return common_info.NewTopologyInsufficientResourcesError(
		job.Name, subGroup.GetName(), job.Namespace, string(domain.ID), tasksResources, domain.IdleOrReleasingVector, vectorMap)
}

func (*topologyPlugin) calculateRelevantDomainLevels(
	subGroup *subgroup_info.SubGroupInfo, topologyTree *Info, lowestCommonDomainLevel DomainLevel,
) ([]DomainLevel, error) {
	topologyConstraint := subGroup.GetTopologyConstraint()
	requiredPlacement := DomainLevel(topologyConstraint.RequiredLevel)
	preferredPlacement := DomainLevel(topologyConstraint.PreferredLevel)
	if requiredPlacement == "" && preferredPlacement == "" {
		return nil, fmt.Errorf("no topology constraints were found for subgroup %s, with topology name %s",
			subGroup.GetName(), topologyTree.Name)
	}

	if requiredPlacement == "" {
		requiredPlacement = rootLevel
	}
	if preferredPlacement == "" {
		preferredPlacement = requiredPlacement
	}

	levels := make([]DomainLevel, len(topologyTree.TopologyResource.Spec.Levels)+1)
	levels[len(levels)-1] = rootLevel
	for i, level := range topologyTree.TopologyResource.Spec.Levels {
		levels[len(levels)-2-i] = DomainLevel(level.NodeLabel)
	}

	requiredIndex := slices.Index(levels, requiredPlacement)
	preferredIndex := slices.Index(levels, preferredPlacement)
	if requiredIndex < 0 {
		return nil, newTopologyConstraintConfigError(subGroup, topologyTree, "required", requiredPlacement)
	}
	if preferredIndex < 0 || preferredIndex > requiredIndex {
		return nil, newTopologyConstraintConfigError(subGroup, topologyTree, "preferred", preferredPlacement)
	}
	boundaryIndex := slices.Index(levels, lowestCommonDomainLevel)
	if boundaryIndex < 0 {
		return nil, fmt.Errorf("lowest common domain level %q not found in topology %s", lowestCommonDomainLevel, topologyTree.Name)
	}
	start := min(preferredIndex, boundaryIndex)
	end := min(requiredIndex, boundaryIndex)
	return levels[start : end+1], nil
}

func newTopologyConstraintConfigError(subGroup *subgroup_info.SubGroupInfo, topologyTree *Info, placementType string, placementName DomainLevel) error {
	var topologyConstraintPodGroupSet string
	if subGroup.GetName() == podgroup_info.DefaultSubGroup {
		topologyConstraintPodGroupSet = "workload"
	} else {
		topologyConstraintPodGroupSet = fmt.Sprintf("sub-group %s", subGroup.GetName())
	}
	return fmt.Errorf("topology constraint error: %s specified '%s' as the %s topology constraint level, "+
		"but the topology tree '%s' does not contain a level with this name",
		topologyConstraintPodGroupSet, placementName, placementType, topologyTree.Name)
}

func (*topologyPlugin) treeAllocatableCleanup(topologyTree *Info) {
	for _, levelDomains := range topologyTree.DomainsByLevel {
		for _, domain := range levelDomains {
			domain.AllocatablePods = allocatablePodsNotSet
			domain.IdleOrReleasingVector = resource_info.NewResourceVector(topologyTree.VectorMap)
		}
	}
}

// sortTree recursively sorts the topology tree for bin-packing behavior.
// Domains are sorted by AllocatablePods (ascending) to prioritize filling domains
// with fewer available resources first, implementing a bin-packing strategy.
// Within domains with equal AllocatablePods, sorts by ID for deterministic ordering.
func sortTree(tasksResources resource_info.ResourceVector, root *DomainInfo, maxDepthLevel DomainLevel,
	vectorMap *resource_info.ResourceVectorMap, dbc *extendedresourcecache.ExtendedResourceCache) {
	if root == nil || maxDepthLevel == "" {
		return
	}

	domainRatiosCache := make(map[DomainID]float64, len(root.Children))
	for _, child := range root.Children {
		domainRatiosCache[child.ID] = getJobRatioToFreeResources(tasksResources, child, vectorMap, dbc)
	}

	slices.SortFunc(root.Children, func(i, j *DomainInfo) int {
		iRatio := domainRatiosCache[i.ID]
		jRatio := domainRatiosCache[j.ID]
		if c := cmp.Compare(jRatio, iRatio); c != 0 {
			return c
		}
		return cmp.Compare(i.ID, j.ID) // For deterministic ordering
	})

	if root.Level == maxDepthLevel {
		return
	}

	for _, child := range root.Children {
		sortTree(tasksResources, child, maxDepthLevel, vectorMap, dbc)
	}
}

// Returns a max ratio for all tasks resources to the free resources in the domain.
// The higher the ratio, the more "packed" the domain will be after the job is allocated.
// If the ratio is higher then 1, the domain will not be able to allocate the job.
func getJobRatioToFreeResources(tasksResources resource_info.ResourceVector, domain *DomainInfo,
	vectorMap *resource_info.ResourceVectorMap, dbc *extendedresourcecache.ExtendedResourceCache) float64 {
	dominantResourceRatio := 0.0

	emptyVec := make(resource_info.ResourceVector, len(tasksResources))
	if tasksResources.LessEqual(emptyVec) {
		return dominantResourceRatio
	}

	for i := 0; i < len(tasksResources); i++ {
		taskVal := tasksResources.Get(i)
		if taskVal <= 0 {
			continue
		}
		if i == resource_info.PodsIndex {
			continue
		}
		// Non-GPU DRA-backed resources are not tracked in domain vectors; the DRA
		// allocator handles fit — skip them to avoid falsely rejecting domains.
		if i != resource_info.GPUIndex && dbc != nil && dbc.GetDeviceClass(vectorMap.ResourceAt(i)) != nil {
			continue
		}
		var resourceRatio float64
		freeVal := domain.IdleOrReleasingVector.Get(i)
		if freeVal <= 0 {
			resourceRatio = requiredResourceNotInDomainRatio
		} else {
			resourceRatio = taskVal / freeVal
		}
		dominantResourceRatio = math.Max(dominantResourceRatio, resourceRatio)
	}

	return dominantResourceRatio
}

// sortDomainInfos orders domains according to the sorted topology tree for consistent allocation.
// Assumes the topology tree is already sorted
func sortDomainInfos(topologyTree *Info, domainInfos []*DomainInfo) []*DomainInfo {
	root := topologyTree.DomainsByLevel[rootLevel][rootDomainId]
	reverseLevelOrderedDomains := reverseLevelOrder(root)

	sortedDomainInfos := make([]*DomainInfo, 0, len(domainInfos))
	for _, domain := range reverseLevelOrderedDomains {
		for _, domainInfo := range domainInfos {
			if domain.ID == domainInfo.ID && domain.Level == domainInfo.Level {
				sortedDomainInfos = append(sortedDomainInfos, domainInfo)
			}
		}
	}

	return sortedDomainInfos
}

// useRepresentorPodsAccounting checks if the tasks are using representor pods accounting.
// If all the tasks are homogeneous, i.e. all the tasks have the same resource types and quantities, then use representor pods accounting (AllocatablePods).
// If the tasks are heterogeneous, i.e. some of the tasks require different resource types or quantities,
// then use the job resources sum to see if a domain can allocate the job.
func useRepresentorPodsAccounting(tasks []*pod_info.PodInfo) bool {
	if len(tasks) == 0 {
		return true
	}
	request := tasks[0].ResReqVector
	for _, task := range tasks[1:] {
		for i := 0; i < max(len(request), len(task.ResReqVector)); i++ {
			if request.Get(i) != task.ResReqVector.Get(i) {
				return false
			}
		}
	}
	return true
}

// addSkippedNodesFitError reports nodes that have the label the job asks for but are left out of the topology because
// they are missing the label of another level. Without it, the missing label looks like a lack of resources.
func addSkippedNodesFitError(
	job *podgroup_info.PodGroupInfo, subGroup *subgroup_info.SubGroupInfo, topologyTree *Info, nodeSet node_info.NodeSet,
) {
	constraint := subGroup.GetTopologyConstraint()
	levelLabel := cmp.Or(constraint.RequiredLevel, constraint.PreferredLevel)
	skippedNodes, missingLabels := partiallyLabeledNodes(nodeSet, topologyTree.TopologyResource.Spec.Levels, levelLabel)
	if skippedNodes == 0 {
		return
	}
	job.AddSimpleJobFitError(
		podgroup_info.PodSchedulingErrors,
		fmt.Sprintf("topology %s skipped %d node(s) that have the label %s but are missing: %s",
			topologyTree.Name, skippedNodes, levelLabel, strings.Join(missingLabels, ", ")))
}

func getNoTopologyMatchError(job *podgroup_info.PodGroupInfo, subGroup *subgroup_info.SubGroupInfo, topologyTree *Info, suffixes ...string) error {
	constrainedObjectDescription := fmt.Sprintf("job <%s/%s>", job.Namespace, job.Name)
	if len(subGroup.GetName()) > 0 && subGroup.GetName() != podgroup_info.DefaultSubGroup {
		constrainedObjectDescription += fmt.Sprintf(", subgroup %s", subGroup.GetName())
	}
	suffix := ""
	if len(suffixes) > 0 {
		suffix = fmt.Sprintf(": %s", strings.Join(suffixes, ", "))
	}
	return fmt.Errorf("topology %s, requirement %s couldn't be satisfied for %s%s",
		topologyTree.Name, subGroup.GetTopologyConstraint().RequiredLevel, constrainedObjectDescription, suffix)
}
