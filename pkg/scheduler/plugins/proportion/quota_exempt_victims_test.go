// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package proportion

import (
	"testing"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/resource_info"
	rec "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/reclaimable"
	rs "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion/resource_share"
	commonconstants "github.com/kai-scheduler/api/constants"
)

func TestCanReclaimQuotaExemptVictims(t *testing.T) {
	vectorMap := resource_info.NewResourceVectorMap()
	tests := []struct {
		name      string
		queue     common_info.QueueID
		allocated float64
		want      bool
	}{
		{name: "reclaimer stays within deserved quota", queue: "owner", allocated: 0, want: true},
		{name: "reclaimer would exceed deserved quota", queue: "owner", allocated: 1, want: false},
		{name: "reclaimer queue is unknown", queue: "missing", allocated: 0, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			queues := map[common_info.QueueID]*rs.QueueAttributes{
				"owner": {
					UID: "owner",
					QueueResourceShare: rs.QueueResourceShare{
						GPU: rs.ResourceShare{
							Deserved:   2,
							FairShare:  3,
							Allocated:  tt.allocated,
							MaxAllowed: commonconstants.UnlimitedResourceQuantity,
						},
					},
				},
			}
			reclaimer := &rec.ReclaimerInfo{
				Queue:             tt.queue,
				RequiredResources: resource_info.NewResource(0, 0, 2).ToVector(vectorMap),
				VectorMap:         vectorMap,
			}

			if got := (&proportionPlugin{}).canReclaimQuotaExemptVictims(queues, reclaimer); got != tt.want {
				t.Fatalf("canReclaimQuotaExemptVictims() = %v, want %v", got, tt.want)
			}
		})
	}
}
