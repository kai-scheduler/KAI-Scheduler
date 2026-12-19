/*
Copyright 2019 The Kubernetes Authors.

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

package plugins

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/backgroundpods"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/dynamicresources"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/elastic"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/gangcascadeorder"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/gpujoborder"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/gpupack"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/gpusharingorder"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/gpuspread"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/kubeflow"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/minruntime"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/multinodegang"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nodeaffinity"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nodeassignment"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nodeavailability"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nodelocalgreedy"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nodeplacement"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/nominatednode"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/numa"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/podaffinity"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/predicates"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/priority"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/proportion"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/ray"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/reflectjoborder"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/resourcetype"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/snapshot"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/subgrouporder"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/tainttoleration"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/taskorder"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins/topology"
)

func InitDefaultPlugins() {
	// Plugins for PodGroupInfos
	framework.RegisterPluginBuilder("predicates", predicates.New)
	framework.RegisterPluginBuilder("priority", priority.New)
	framework.RegisterPluginBuilder("gpujoborder", gpujoborder.New)
	framework.RegisterPluginBuilder("gangcascadeorder", gangcascadeorder.New)
	framework.RegisterPluginBuilder("nodeplacement", nodeplacement.New)
	framework.RegisterPluginBuilder("nominatednode", nominatednode.New)
	framework.RegisterPluginBuilder("numa", numa.New)
	framework.RegisterPluginBuilder("nodeavailability", nodeavailability.New)
	framework.RegisterPluginBuilder("gpusharingorder", gpusharingorder.New)
	framework.RegisterPluginBuilder("gpupack", gpupack.New)
	framework.RegisterPluginBuilder("gpuspread", gpuspread.New)
	framework.RegisterPluginBuilder("resourcetype", resourcetype.New)
	framework.RegisterPluginBuilder("podaffinity", podaffinity.New)
	framework.RegisterPluginBuilder("nodeaffinity", nodeaffinity.New)
	framework.RegisterPluginBuilder("tainttoleration", tainttoleration.New)
	framework.RegisterPluginBuilder("elastic", elastic.New)
	framework.RegisterPluginBuilder("kubeflow", kubeflow.New)
	framework.RegisterPluginBuilder("ray", ray.New)
	framework.RegisterPluginBuilder("taskorder", taskorder.New)
	framework.RegisterPluginBuilder("subgrouporder", subgrouporder.New)
	framework.RegisterPluginBuilder("dynamicresources", dynamicresources.New)
	framework.RegisterPluginBuilder("topology", topology.New)
	framework.RegisterPluginBuilder(nodeassignment.Name, nodeassignment.New)

	// Plugins for Queues
	framework.RegisterPluginBuilder("proportion", proportion.New)
	framework.RegisterPluginBuilder("minruntime", minruntime.New)

	// Other Plugins
	framework.RegisterPluginBuilder("snapshot", snapshot.New)
	framework.RegisterPluginBuilder(backgroundpods.Name, backgroundpods.New)
	framework.RegisterPluginBuilder(nodelocalgreedy.Name, nodelocalgreedy.New)
	framework.RegisterPluginBuilder(multinodegang.Name, multinodegang.New)

	// Always register the Job Order Plugin last.
	framework.RegisterPluginBuilder("reflectjoborder", reflectjoborder.New)
}
