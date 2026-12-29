// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package framework

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/common_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/api/podgroup_info"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
)

type lifecyclePlugin struct {
	name   string
	events *[]string
}

func (p *lifecyclePlugin) Name() string { return p.name }
func (p *lifecyclePlugin) OnSessionOpen(*Session) {
	*p.events = append(*p.events, p.name+":open")
}
func (p *lifecyclePlugin) OnSessionClose(*Session) {
	*p.events = append(*p.events, p.name+":close")
}

type lifecycleHookPlugin struct{ lifecyclePlugin }

func (p *lifecycleHookPlugin) AfterSessionOpen(*Session) {
	*p.events = append(*p.events, p.name+":after-open")
}
func (p *lifecycleHookPlugin) BeforeSessionClose(*Session) {
	*p.events = append(*p.events, p.name+":before-close")
}

func TestSessionLifecycleHooks(t *testing.T) {
	var events []string
	for _, plugin := range []Plugin{
		&lifecycleHookPlugin{lifecyclePlugin{name: "first", events: &events}},
		&lifecyclePlugin{name: "legacy", events: &events},
		&lifecycleHookPlugin{lifecyclePlugin{name: "last", events: &events}},
	} {
		RegisterPluginBuilder(plugin.Name(), func(PluginArguments) Plugin { return plugin })
		t.Cleanup(func() { delete(pluginBuilders, plugin.Name()) })
	}
	schedulerCache := cache.NewMockCache(gomock.NewController(t))
	schedulerCache.EXPECT().Snapshot().Return(&api.ClusterInfo{
		PodGroupInfos: map[common_info.PodGroupID]*podgroup_info.PodGroupInfo{"job": {Name: "job"}},
	}, nil)
	schedulerCache.EXPECT().RecordJobStatusEvent(gomock.Any(), gomock.Any()).Do(func(any, any) {
		events = append(events, "record-status")
	})
	schedulerCache.EXPECT().WaitForWorkers(gomock.Any())
	config := &conf.SchedulerConfiguration{Actions: "allocate", Tiers: []conf.Tier{
		{Plugins: []conf.PluginOption{{Name: "first"}, {Name: "legacy"}}},
		{Plugins: []conf.PluginOption{{Name: "last"}}},
	}}
	ssn, err := OpenSession(schedulerCache, config, &conf.SchedulerParams{}, t.Name(), http.NewServeMux())
	require.NoError(t, err)
	events = append(events, "actions")
	CloseSession(ssn)

	require.Equal(t, []string{
		"first:open", "legacy:open", "last:open",
		"first:after-open", "last:after-open",
		"actions",
		"last:before-close", "first:before-close",
		"record-status",
		"last:close", "legacy:close", "first:close",
	}, events)
	require.Nil(t, ssn.ClusterInfo)
}
