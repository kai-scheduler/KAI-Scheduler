// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package multinodegang

import (
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/framework"
	"github.com/kai-scheduler/api/constants"
)

const (
	Name                  = "sg-multinodegang"
	AssignedName          = "sg-assignednodereclaim"
	AssignedGeneratorName = "AssignedNodeReclaim"
)

type multiNodeGangPlugin struct {
	name      string
	generator string
	factory   framework.ScenarioGeneratorFactory
}

func New(_ framework.PluginArguments) framework.Plugin {
	return &multiNodeGangPlugin{Name, constants.GeneratorMultiNodeGang, NewMultiNodeGangGenerator}
}

func NewAssigned(_ framework.PluginArguments) framework.Plugin {
	return &multiNodeGangPlugin{AssignedName, AssignedGeneratorName, newAssignedGenerator}
}

func (p *multiNodeGangPlugin) Name() string {
	return p.name
}

func (p *multiNodeGangPlugin) OnSessionOpen(ssn *framework.Session) {
	addScenarioGenerator(ssn, p.generator, p.factory)
}

func (p *multiNodeGangPlugin) OnSessionClose(_ *framework.Session) {}

func addScenarioGenerator(
	ssn *framework.Session, name string, factory framework.ScenarioGeneratorFactory,
) {
	for _, registration := range ssn.ScenarioGeneratorRegistrations {
		if registration.Name == name {
			return
		}
	}
	ssn.AddScenarioGenerator(name, factory)
}
