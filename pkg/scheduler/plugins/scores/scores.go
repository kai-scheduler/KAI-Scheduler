// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scores

const (
	MaxHighDensity   = 9
	ResourceType     = 10
	Numa             = 100
	NodeAffinity     = 200
	Availability     = 1000
	GpuSharing       = 10000
	PreferNoSchedule = 15000
	NodeAssignment   = 30000
	Topology         = 100000
	K8sPlugins       = 1000000
	NominatedNode    = 10000000
)
