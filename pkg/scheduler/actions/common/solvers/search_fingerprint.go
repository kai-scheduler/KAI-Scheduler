// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package solvers

import (
	"crypto/sha256"
	"sort"
	"strings"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions/common/solvers/scenario"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/node_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/pod_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
)

// Memoize the simulation plan, not the route used to generate it. The simulator
// combines recorded/potential victims and adds all their nodes before placement.
// Atomic representative partitions remain significant for restoration. Failed
// plans are search hints, never mathematical infeasibility certificates. The
// frozen baseline deliberately retains its original, route-sensitive key.
func fingerprintSearchScenario(sn *scenario.ByNodeScenario, nodes map[string]*node_info.NodeInfo) scenarioFingerprint {
	digest := sha256.New()
	writeString(digest, string(sn.GetPreemptor().UID))
	writeString(digest, fingerprintSectionSeparator)
	writeTaskUIDs(digest, sn.PendingTasks())
	writeString(digest, fingerprintSectionSeparator)
	victims := make([]*pod_info.PodInfo, 0, len(sn.RecordedVictimsTasks())+len(sn.PotentialVictimsTasks()))
	victims = append(victims, sn.RecordedVictimsTasks()...)
	victims = append(victims, sn.PotentialVictimsTasks()...)
	writeTaskUIDs(digest, victims)
	seen := map[*podgroup_info.PodGroupInfo]bool{}
	var partitions []string
	effectiveNodes := make(map[string]bool, len(nodes))
	for name := range nodes {
		effectiveNodes[name] = true
	}
	for _, task := range victims {
		if task.NodeName != "" {
			effectiveNodes[task.NodeName] = true
		}
		representative := sn.GetVictimJobRepresentativeById(task)
		if representative == nil || seen[representative] {
			continue
		}
		seen[representative] = true
		ids := make([]string, 0, len(representative.GetAllPodsMap()))
		for uid := range representative.GetAllPodsMap() {
			ids = append(ids, string(uid))
		}
		sort.Strings(ids)
		partitions = append(partitions, strings.Join(ids, fingerprintElementSeparator))
	}
	sort.Strings(partitions)
	for _, partition := range partitions {
		writeString(digest, partition)
		writeString(digest, fingerprintSectionSeparator)
	}
	names := make([]string, 0, len(effectiveNodes))
	for name := range effectiveNodes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		writeString(digest, name)
		writeString(digest, fingerprintElementSeparator)
	}
	var result scenarioFingerprint
	digest.Sum(result[:0])
	return result
}
