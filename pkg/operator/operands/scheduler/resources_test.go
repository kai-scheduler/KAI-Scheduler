// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/spf13/pflag"

	"github.com/kai-scheduler/KAI-scheduler/cmd/scheduler/app/options"
	operatorcommon "github.com/kai-scheduler/KAI-scheduler/pkg/operator/operands/common"
	usagedbapi "github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/cache/usagedb/api"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/api/constants"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"
	kaiprometheus "github.com/kai-scheduler/api/kai/v1/prometheus"
	kaiv1qc "github.com/kai-scheduler/api/kai/v1/queue_controller"
	kaiv1scheduler "github.com/kai-scheduler/api/kai/v1/scheduler"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"
)

func TestDeploymentForShard(t *testing.T) {
	tests := []struct {
		name        string
		config      *kaiv1.Config
		shard       *kaiv1.SchedulingShard
		expected    []string
		notExpected []string
	}{
		{
			name: "basic configuration",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName:    ptr.To("other-kai-scheduler"),
						NodePoolLabelKey: ptr.To("nodepool"),
					},
					Namespace: "default",
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					PartitionLabelValue: "partition-1",
				},
			},
			expected: []string{
				fmt.Sprintf("--scheduler-conf=%s", configMountPath),
				"--scheduler-name=other-kai-scheduler",
				"--namespace=default",
				"--nodepool-label-key=nodepool",
				"--partition-label-value=partition-1",
			},
			notExpected: []string{"--leader-elect"},
		},
		{
			name: "with custom shard args",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To("other-kai-scheduler"),
					},
					Namespace: "default",
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					Args: map[string]string{
						"v":                       "5",
						"enable-profiler":         "true",
						"full-hierarchy-fairness": "false",
					},
				},
			},
			expected: []string{
				fmt.Sprintf("--scheduler-conf=%s", configMountPath),
				"--scheduler-name=other-kai-scheduler",
				"--namespace=default",
				"--v=5",
				"--enable-profiler=true",
				"--full-hierarchy-fairness=false",
			},
		},
		{
			name: "with leader election enabled",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To("other-kai-scheduler"),
					},
					Namespace: "default",
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(2)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{},
			expected: []string{
				fmt.Sprintf("--scheduler-conf=%s", configMountPath),
				"--scheduler-name=other-kai-scheduler",
				"--namespace=default",
				"--leader-elect=true",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := fake.NewClientBuilder().Build()
			tt.config.Spec.SetDefaultsWhereNeeded()

			s := NewSchedulerForShard(tt.shard)
			deployment, err := s.deploymentForShard(ctx, client, tt.config, tt.shard)
			require.NoError(t, err)
			assert.NotNil(t, deployment)

			deploy, ok := deployment.(*appsv1.Deployment)
			require.True(t, ok, "Expected *appsv1.Deployment")

			assert.Equal(t, DeploymentName(tt.config, tt.shard), deploy.Name)
			assert.Equal(t, tt.config.Spec.Namespace, deploy.Namespace)
			assert.Equal(t, operatorcommon.OperatorManagedByLabelValue,
				deploy.Labels[operatorcommon.OperatorManagedByLabelKey])

			container := deploy.Spec.Template.Spec.Containers[0]
			args := container.Args

			// Check expected args
			for _, expected := range tt.expected {
				assert.Contains(t, args, expected)
			}

			// Check not expected args
			for _, notExpected := range tt.notExpected {
				assert.NotContains(t, args, notExpected)
			}
		})
	}
}

func TestDeploymentForShardGoMemLimit(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientBuilder().Build()
	config := &kaiv1.Config{Spec: kaiv1.ConfigSpec{
		Global:    &kaiv1.GlobalConfig{},
		Namespace: "default",
		Scheduler: &kaiv1scheduler.Scheduler{},
	}}
	config.Spec.SetDefaultsWhereNeeded()
	shard := &kaiv1.SchedulingShard{Spec: kaiv1.SchedulingShardSpec{
		GoMemLimitRatio: ptr.To(0.85),
		GoMemLimit:      ptr.To(resource.MustParse("6Gi")),
	}}

	deployment, err := NewSchedulerForShard(shard).deploymentForShard(ctx, client, config, shard)
	require.NoError(t, err)
	container := deployment.(*appsv1.Deployment).Spec.Template.Spec.Containers[0]
	assert.Equal(t, []corev1.EnvVar{
		{Name: "GOGC", Value: "400"},
		{Name: goMemLimitRatioEnv, Value: "0.85"},
		{
			Name: "NAMESPACE",
			ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{
				FieldPath: "metadata.namespace",
			}},
		},
		{Name: "GOMEMLIMIT", Value: "6442450944"},
	}, container.Env)
}

func TestValidateJobDepthMap(t *testing.T) {
	tests := []struct {
		name        string
		shard       *kaiv1.SchedulingShard
		actions     []string
		expectError bool
	}{
		{
			name: "valid queue depth with allocate and reclaim",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					QueueDepthPerAction: map[string]int{
						"allocate": 10,
						"reclaim":  5,
					},
				},
			},
			actions:     []string{"allocate", "reclaim", "preempt", "stalegangeviction"},
			expectError: false,
		},
		{
			name: "invalid queue depth with unknown action",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					QueueDepthPerAction: map[string]int{
						"allocate": 10,
						"invalid":  5,
					},
				},
			},
			actions:     []string{"allocate", "preempt", "reclaim", "stalegangeviction"},
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			innerConfig := conf.SchedulerConfiguration{
				Actions: strings.Join(tt.actions, ", "),
			}

			err := validateJobDepthMap(tt.shard, innerConfig, tt.actions)
			if tt.expectError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateScenarioSearchBudgets(t *testing.T) {
	tests := []struct {
		name        string
		config      *kaiv1.ScenarioSearchBudgets
		expectError bool
		errorText   []string
	}{
		{
			name:        "nil config",
			config:      nil,
			expectError: false,
		},
		{
			name: "valid config allows defaults for disabled consolidation",
			config: &kaiv1.ScenarioSearchBudgets{
				MaxActionSearchDuration: map[string]metav1.Duration{
					constants.ActionDefault:       scenarioSearchDuration("1s"),
					constants.ActionReclaim:       scenarioSearchDuration("2s"),
					constants.ActionPreempt:       scenarioSearchDuration("1s"),
					constants.ActionConsolidation: scenarioSearchDuration("1s"),
				},
				MaxJobSearchDuration: scenarioSearchDurationPtr("250ms"),
				MinJobSearchDuration: scenarioSearchDurationPtr("0s"),
				MaxGeneratorSearchDuration: map[string]metav1.Duration{
					constants.ActionDefault:                scenarioSearchDuration("250ms"),
					constants.GeneratorNodeLocalGreedy:     scenarioSearchDuration("50ms"),
					constants.GeneratorMultiNodeGang:       scenarioSearchDuration("250ms"),
					"PluginProvidedGeneratorFromScheduler": scenarioSearchDuration("1s"),
				},
			},
			expectError: false,
		},
		{
			name: "invalid action budget key",
			config: &kaiv1.ScenarioSearchBudgets{
				MaxActionSearchDuration: map[string]metav1.Duration{"allocate": scenarioSearchDuration("1s")},
			},
			expectError: true,
			errorText: []string{
				"maxActionSearchDuration",
				"allocate",
				"valid action keys: default, reclaim, preempt, consolidation",
			},
		},
		{
			name: "negative duration",
			config: &kaiv1.ScenarioSearchBudgets{
				MaxGeneratorSearchDuration: map[string]metav1.Duration{
					constants.GeneratorNodeLocalGreedy: scenarioSearchDuration("-1s"),
				},
			},
			expectError: true,
		},
		{
			name: "min job budget must be less than max job budget",
			config: &kaiv1.ScenarioSearchBudgets{
				MaxJobSearchDuration: scenarioSearchDurationPtr("100ms"),
				MinJobSearchDuration: scenarioSearchDurationPtr("100ms"),
			},
			expectError: true,
		},
		{
			name: "zero max job budget disables min max ordering",
			config: &kaiv1.ScenarioSearchBudgets{
				MaxJobSearchDuration: scenarioSearchDurationPtr("0s"),
				MinJobSearchDuration: scenarioSearchDurationPtr("1s"),
			},
			expectError: false,
		},
		{
			name: "zero duration map values are valid explicit budgets",
			config: &kaiv1.ScenarioSearchBudgets{
				MaxActionSearchDuration: map[string]metav1.Duration{
					constants.ActionReclaim: scenarioSearchDuration("0s"),
				},
				MaxGeneratorSearchDuration: map[string]metav1.Duration{
					constants.GeneratorNodeLocalGreedy: scenarioSearchDuration("0s"),
				},
			},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateScenarioSearchBudgets(tt.config)
			if tt.expectError {
				require.Error(t, err)
				for _, expectedText := range tt.errorText {
					assert.Contains(t, err.Error(), expectedText)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestBuildArgsList(t *testing.T) {
	tests := []struct {
		name        string
		config      *kaiv1.Config
		shard       *kaiv1.SchedulingShard
		expected    map[string]string
		notExpected []string
	}{
		{
			name: "basic args from config",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName:    ptr.To("test-scheduler"),
						NodePoolLabelKey: ptr.To("nodepool"),
					},
					Namespace: "kai-system",
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(2)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				ObjectMeta: metav1.ObjectMeta{Name: "prod-shard"},
				Spec: kaiv1.SchedulingShardSpec{
					PartitionLabelValue: "prod",
				},
			},
			expected: map[string]string{
				"scheduler-conf":        "config.yaml",
				"scheduler-name":        "test-scheduler",
				"namespace":             "kai-system",
				"nodepool-label-key":    "nodepool",
				"partition-label-value": "prod",
				"shard-name":            "prod-shard",
				"leader-elect":          "true",
			},
			notExpected: []string{"metrics-namespace"},
		},
		{
			name: "with custom shard args overriding config",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To("test-scheduler"),
					},
					Namespace: "kai-system",
					QueueController: &kaiv1qc.QueueController{
						MetricsNamespace: ptr.To("monitoring"),
					},
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					Args: map[string]string{
						"qps":                       "100",
						"max-status-update-retries": "2",
						"namespace":                 "override-ns",
					},
				},
			},
			expected: map[string]string{
				"scheduler-conf":            "config.yaml",
				"scheduler-name":            "test-scheduler",
				"namespace":                 "override-ns",
				"qps":                       "100",
				"max-status-update-retries": "2",
				"metrics-namespace":         "monitoring",
			},
			notExpected: []string{"leader-elect"},
		},
		{
			name: "with deferred resize preemption from shard args",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To("test-scheduler"),
					},
					Namespace: "kai-system",
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					Args: map[string]string{
						"deferred-resize-preemption": "true",
					},
				},
			},
			expected: map[string]string{
				"scheduler-conf":             "config.yaml",
				"scheduler-name":             "test-scheduler",
				"namespace":                  "kai-system",
				"deferred-resize-preemption": "true",
			},
		},
		{
			name: "with json logging",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To("test-scheduler"),
						JSONLog:       ptr.To(true),
					},
					Namespace: "kai-system",
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{},
			},
			expected: map[string]string{
				"scheduler-conf": "config.yaml",
				"scheduler-name": "test-scheduler",
				"namespace":      "kai-system",
				"log-json":       "true",
			},
		},
		{
			name: "with gpu sharing mode from global config",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName:  ptr.To("test-scheduler"),
						GpuSharingMode: ptr.To(kaiv1common.GpuSharingModeNvFractions),
					},
					Namespace: "kai-system",
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{},
			},
			expected: map[string]string{
				"scheduler-conf":   "config.yaml",
				"scheduler-name":   "test-scheduler",
				"namespace":        "kai-system",
				"gpu-sharing-mode": "NvFractions",
			},
		},
		{
			name: "listen-address uses scheduler service targetPort",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To("test-scheduler"),
					},
					Namespace: "kai-system",
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(2)),
						SchedulerService: &kaiv1scheduler.Service{
							Port:       ptr.To(9090),
							TargetPort: ptr.To(8080),
						},
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{},
			},
			expected: map[string]string{
				"scheduler-conf": "config.yaml",
				"scheduler-name": "test-scheduler",
				"namespace":      "kai-system",
				"listen-address": ":8080",
				"leader-elect":   "true",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.config.Spec.SetDefaultsWhereNeeded()
			args, err := buildArgsList(tt.shard, tt.config, "config.yaml")
			require.NoError(t, err)

			// Create FlagSet and add server options
			so := options.NewServerOption()
			fs := pflag.NewFlagSet("test-args", pflag.ExitOnError)
			so.AddFlags(fs)

			// Parse the generated args
			err = fs.Parse(args)
			require.NoError(t, err)

			// Verify expected flags
			fs.Visit(func(flag *pflag.Flag) {
				if flag.Changed {
					expectedValue, ok := tt.expected[flag.Name]
					if ok && flag.Value.String() != expectedValue {
						t.Errorf("flag --%s: expected %q, got %q", flag.Name, expectedValue, flag.Value.String())
					}
				}
			})

			// Verify not expected flags
			for _, notFlag := range tt.notExpected {
				flag := fs.Lookup(notFlag)
				if flag != nil && flag.Changed {
					t.Errorf("forbidden flag set: --%s", notFlag)
				}
			}
		})
	}
}

func TestBuildArgsListIncludesShardName(t *testing.T) {
	config := &kaiv1.Config{
		Spec: kaiv1.ConfigSpec{
			Global: &kaiv1.GlobalConfig{
				SchedulerName: ptr.To("kai-scheduler"),
			},
			Namespace: "kai-system",
			Scheduler: &kaiv1scheduler.Scheduler{
				Replicas: ptr.To(int32(2)),
			},
		},
	}
	config.Spec.SetDefaultsWhereNeeded()
	shard := &kaiv1.SchedulingShard{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec:       kaiv1.SchedulingShardSpec{PartitionLabelValue: ""},
	}

	args, err := buildArgsList(shard, config, "config.yaml")
	require.NoError(t, err)
	assert.Contains(t, args, "--shard-name=default")
	assert.Contains(t, args, "--partition-label-value=")
}

func TestConfigMapForShard(t *testing.T) {
	tests := []struct {
		name        string
		config      *kaiv1.Config
		shard       *kaiv1.SchedulingShard
		expected    map[string]string // Only "config.yaml" key should be present
		expectedErr bool
	}{
		{
			name: "basic binpack strategy",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					PlacementStrategy: &kaiv1.PlacementStrategy{
						GPU: ptr.To(binpackStrategy),
						CPU: ptr.To(binpackStrategy),
					},
				},
			},
			expected: map[string]string{
				"config.yaml": `actions: allocate,consolidation,reclaim,preempt,stalegangeviction
tiers:
- plugins:
  - name: predicates
  - name: proportion
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: elastic
  - name: kubeflow
  - name: ray
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpupack
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: binpack
  - name: gpusharingorder
  - name: backgroundpods`,
			},
		},
		{
			name: "spread strategy with queue depth configuration",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					PlacementStrategy: &kaiv1.PlacementStrategy{
						GPU: ptr.To(spreadStrategy),
						CPU: ptr.To(binpackStrategy),
					},
					QueueDepthPerAction: map[string]int{
						"allocate": 20,
						"reclaim":  10,
					},
				},
			},
			expected: map[string]string{
				"config.yaml": `actions: allocate,reclaim,preempt,stalegangeviction
queueDepthPerAction:
  allocate: 20
  reclaim: 10
tiers:
- plugins:
  - name: predicates
  - name: proportion
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: elastic
  - name: kubeflow
  - name: ray
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpuspread
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: spread
  - name: backgroundpods`,
			},
		},
		{
			name: "invalid queue depth configuration",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					QueueDepthPerAction: map[string]int{
						"invalid-action": 5,
					},
				},
			},
			expectedErr: true,
		},
		{
			name: "scenario search budget configuration",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					PlacementStrategy: &kaiv1.PlacementStrategy{
						GPU: ptr.To(binpackStrategy),
						CPU: ptr.To(binpackStrategy),
					},
					ScenarioSearchBudgets: &kaiv1.ScenarioSearchBudgets{
						MaxActionSearchDuration: map[string]metav1.Duration{
							constants.ActionReclaim: scenarioSearchDuration("3s"),
						},
						MaxJobSearchDuration: scenarioSearchDurationPtr("500ms"),
						MinJobSearchDuration: scenarioSearchDurationPtr("50ms"),
						MaxGeneratorSearchDuration: map[string]metav1.Duration{
							constants.GeneratorNodeLocalGreedy: scenarioSearchDuration("75ms"),
						},
					},
				},
			},
			expected: map[string]string{
				"config.yaml": `actions: allocate,consolidation,reclaim,preempt,stalegangeviction
scenarioSearchBudgets:
  maxActionSearchDuration:
    default: 5m
    reclaim: 3s
  maxGeneratorSearchDuration:
    MultiNodeGang: 2m
    NodeLocalGreedy: 75ms
    default: 2m
  maxJobSearchDuration: 500ms
  minJobSearchDuration: 50ms
tiers:
- plugins:
  - name: predicates
  - name: proportion
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: elastic
  - name: kubeflow
  - name: ray
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpupack
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: binpack
  - name: gpusharingorder
  - name: backgroundpods`,
			},
		},
		{
			name: "plugin disable: elastic disabled via override",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					PlacementStrategy: &kaiv1.PlacementStrategy{
						GPU: ptr.To(binpackStrategy),
						CPU: ptr.To(binpackStrategy),
					},
					Plugins: map[string]kaiv1.PluginConfig{
						"elastic": {Enabled: ptr.To(false)},
					},
				},
			},
			expected: map[string]string{
				"config.yaml": `actions: allocate,consolidation,reclaim,preempt,stalegangeviction
tiers:
- plugins:
  - name: predicates
  - name: proportion
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: kubeflow
  - name: ray
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpupack
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: binpack
  - name: gpusharingorder
  - name: backgroundpods`,
			},
		},
		{
			name: "action disable: consolidation disabled via override",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					PlacementStrategy: &kaiv1.PlacementStrategy{
						GPU: ptr.To(binpackStrategy),
						CPU: ptr.To(binpackStrategy),
					},
					Actions: map[string]kaiv1.ActionConfig{
						"consolidation": {Enabled: ptr.To(false)},
					},
				},
			},
			expected: map[string]string{
				"config.yaml": `actions: allocate,reclaim,preempt,stalegangeviction
tiers:
- plugins:
  - name: predicates
  - name: proportion
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: elastic
  - name: kubeflow
  - name: ray
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpupack
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: binpack
  - name: gpusharingorder
  - name: backgroundpods`,
			},
		},
		{
			name: "plugin argument override: user kValue overrides spec kValue",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					PlacementStrategy: &kaiv1.PlacementStrategy{
						GPU: ptr.To(binpackStrategy),
						CPU: ptr.To(binpackStrategy),
					},
					KValue: ptr.To(1.5),
					Plugins: map[string]kaiv1.PluginConfig{
						"proportion": {Arguments: map[string]string{"kValue": "3.0"}},
					},
				},
			},
			expected: map[string]string{
				"config.yaml": `actions: allocate,consolidation,reclaim,preempt,stalegangeviction
tiers:
- plugins:
  - name: predicates
  - name: proportion
    arguments:
      kValue: "3.0"
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: elastic
  - name: kubeflow
  - name: ray
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpupack
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: binpack
  - name: gpusharingorder
  - name: backgroundpods`,
			},
		},
		{
			name: "custom plugin: added via override with priority and arguments",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					PlacementStrategy: &kaiv1.PlacementStrategy{
						GPU: ptr.To(binpackStrategy),
						CPU: ptr.To(binpackStrategy),
					},
					Plugins: map[string]kaiv1.PluginConfig{
						"myplugin": {Priority: ptr.To(1050), Arguments: map[string]string{"key": "val"}},
					},
				},
			},
			expected: map[string]string{
				"config.yaml": `actions: allocate,consolidation,reclaim,preempt,stalegangeviction
tiers:
- plugins:
  - name: predicates
  - name: proportion
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: elastic
  - name: kubeflow
  - name: ray
  - name: myplugin
    arguments:
      key: val
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpupack
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: binpack
  - name: gpusharingorder
  - name: backgroundpods`,
			},
		},
		{
			name: "spread nodes with pack devices via plugin override",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						Replicas: ptr.To(int32(1)),
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					PlacementStrategy: &kaiv1.PlacementStrategy{
						GPU: ptr.To(spreadStrategy),
						CPU: ptr.To(binpackStrategy),
					},
					Plugins: map[string]kaiv1.PluginConfig{
						"gpuspread": {Enabled: ptr.To(false)},
						"gpupack":   {Enabled: ptr.To(true)},
					},
				},
			},
			expected: map[string]string{
				"config.yaml": `actions: allocate,reclaim,preempt,stalegangeviction
tiers:
- plugins:
  - name: predicates
  - name: proportion
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: elastic
  - name: kubeflow
  - name: ray
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpupack
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: spread
  - name: backgroundpods`,
			},
		},
		{
			name: "usage DB configuration",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{},
			},
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType:       "prometheus",
						ConnectionString: "http://prometheus-operated.kai-scheduler.svc.cluster.local:9090",
						UsageParams: &usagedbapi.UsageParams{
							HalfLifePeriod: &metav1.Duration{Duration: 10 * time.Minute},
							WindowSize:     monitoringv1.DurationPointer("10m"),
							WindowType:     ptr.To(usagedbapi.SlidingWindow),
						},
					},
				},
			},
			expected: map[string]string{
				"config.yaml": `actions: allocate,consolidation,reclaim,preempt,stalegangeviction
tiers:
- plugins:
  - name: predicates
  - name: proportion
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: elastic
  - name: kubeflow
  - name: ray
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpupack
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: binpack
  - name: gpusharingorder
  - name: backgroundpods
usageDBConfig:
  clientType: prometheus
  connectionString: http://prometheus-operated.kai-scheduler.svc.cluster.local:9090
  usageParams:
    halfLifePeriod: 10m
    windowSize: 10m
    windowType: sliding`,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := fake.NewClientBuilder().Build()
			tt.config.Spec.SetDefaultsWhereNeeded()
			tt.shard.Spec.SetDefaultsWhereNeeded()

			s := NewSchedulerForShard(tt.shard)
			cm, err := s.configMapForShard(ctx, client, tt.config, tt.shard)
			if !tt.expectedErr {
				require.NoError(t, err)
				assert.NotNil(t, cm)

				configMap, ok := cm.(*corev1.ConfigMap)
				require.True(t, ok, "Expected *corev1.ConfigMap")

				// Extract and verify config.yaml
				actualYAML, found := configMap.Data["config.yaml"]
				require.True(t, found, "ConfigMap missing config.yaml")

				// Unmarshal expected YAML from test case
				var expectedConfig conf.SchedulerConfiguration
				if _, ok := tt.expected["config.yaml"]; !ok {
					t.Fatal("Test case must provide expected YAML for config.yaml")
				}
				err = yaml.Unmarshal([]byte(tt.expected["config.yaml"]), &expectedConfig)
				require.NoError(t, err, "Failed to unmarshal expected config")

				// Unmarshal actual YAML from ConfigMap
				var actualConfig conf.SchedulerConfiguration
				err = yaml.Unmarshal([]byte(actualYAML), &actualConfig)
				require.NoError(t, err, "Failed to unmarshal actual config")

				// Compare the configuration structs
				assert.Equal(t, expectedConfig.Tiers, actualConfig.Tiers, "ConfigMap Tiers content mismatch")
				assert.Equal(t, expectedConfig.QueueDepthPerAction, actualConfig.QueueDepthPerAction, "ConfigMap QueueDepthPerAction content mismatch")
				if expectedConfig.ScenarioSearchBudgets != nil {
					assert.Equal(t, expectedConfig.ScenarioSearchBudgets, actualConfig.ScenarioSearchBudgets, "ConfigMap ScenarioSearchBudgets content mismatch")
				}
				assert.Equal(t, expectedConfig.ActionNames(), actualConfig.ActionNames(), "ConfigMap actions content mismatch")

			} else {
				require.Error(t, err)
			}
		})
	}
}

func scenarioSearchDuration(value string) metav1.Duration {
	duration, err := time.ParseDuration(value)
	if err != nil {
		panic(err)
	}
	return metav1.Duration{Duration: duration}
}

func scenarioSearchDurationPtr(value string) *metav1.Duration {
	return ptr.To(scenarioSearchDuration(value))
}

func TestServiceForShard(t *testing.T) {
	tests := []struct {
		name         string
		config       *kaiv1.Config
		shard        *kaiv1.SchedulingShard
		expectedPort int32
	}{
		{
			name: "default port configuration",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						SchedulerService: &kaiv1scheduler.Service{
							Port:       ptr.To(8080),
							TargetPort: ptr.To(8080),
							Type:       ptr.To(corev1.ServiceTypeClusterIP),
						},
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				ObjectMeta: metav1.ObjectMeta{
					Name: "test-shard",
				},
			},
			expectedPort: 8080,
		},
		{
			name: "custom metrics port configuration",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						SchedulerService: &kaiv1scheduler.Service{
							Port:       ptr.To(80),
							TargetPort: ptr.To(80),
							Type:       ptr.To(corev1.ServiceTypeLoadBalancer),
						},
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				ObjectMeta: metav1.ObjectMeta{
					Name: "custom-shard",
				},
			},
			expectedPort: 80,
		},
		{
			name: "service port and targetPort may differ",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Scheduler: &kaiv1scheduler.Scheduler{
						SchedulerService: &kaiv1scheduler.Service{
							Port:       ptr.To(9090),
							TargetPort: ptr.To(8080),
							Type:       ptr.To(corev1.ServiceTypeClusterIP),
						},
					},
				},
			},
			shard: &kaiv1.SchedulingShard{
				ObjectMeta: metav1.ObjectMeta{
					Name: "metrics-shard",
				},
			},
			expectedPort: 9090,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := fake.NewClientBuilder().Build()
			tt.config.Spec.SetDefaultsWhereNeeded()
			tt.shard.Spec.SetDefaultsWhereNeeded()

			s := NewSchedulerForShard(tt.shard)
			service, err := s.serviceForShard(ctx, client, tt.config, tt.shard)
			require.NoError(t, err)
			assert.NotNil(t, service)

			svc, ok := service.(*corev1.Service)
			require.True(t, ok, "Expected *v1core.Service")

			assert.Equal(t, fmt.Sprintf("%s-%s", *tt.config.Spec.Global.SchedulerName, tt.shard.Name), svc.Name)
			assert.Equal(t, tt.config.Spec.Namespace, svc.Namespace)

			assert.Equal(t, tt.expectedPort, svc.Spec.Ports[0].Port)
			if tt.name == "service port and targetPort may differ" {
				assert.Equal(t, int32(8080), svc.Spec.Ports[0].TargetPort.IntVal)
			} else {
				assert.Equal(t, tt.expectedPort, svc.Spec.Ports[0].TargetPort.IntVal)
			}
		})
	}
}

func TestEndpointSliceForShard_usesTargetPort(t *testing.T) {
	ctx := context.Background()
	config := &kaiv1.Config{
		Spec: kaiv1.ConfigSpec{
			Global: &kaiv1.GlobalConfig{
				SchedulerName: ptr.To("kai-scheduler"),
			},
			Namespace: "kai-system",
			Scheduler: &kaiv1scheduler.Scheduler{
				Replicas: ptr.To(int32(2)),
				SchedulerService: &kaiv1scheduler.Service{
					Port:       ptr.To(9090),
					TargetPort: ptr.To(8080),
					Type:       ptr.To(corev1.ServiceTypeClusterIP),
				},
			},
		},
	}
	shard := &kaiv1.SchedulingShard{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
	}
	config.Spec.SetDefaultsWhereNeeded()

	s := NewSchedulerForShard(shard)
	esObj, err := s.endpointSliceForShard(ctx, fake.NewClientBuilder().Build(), config, shard)
	require.NoError(t, err)
	require.NotNil(t, esObj)

	es, ok := esObj.(*discoveryv1.EndpointSlice)
	require.True(t, ok)
	require.Len(t, es.Ports, 1)
	require.NotNil(t, es.Ports[0].Port)
	assert.Equal(t, int32(8080), *es.Ports[0].Port)
}

func TestLeaseName(t *testing.T) {
	config := &kaiv1.Config{
		Spec: kaiv1.ConfigSpec{
			Global: &kaiv1.GlobalConfig{
				SchedulerName: ptr.To("kai-scheduler"),
			},
		},
	}

	tests := []struct {
		name     string
		shard    *kaiv1.SchedulingShard
		expected string
	}{
		{
			name: "empty partition uses shard name",
			shard: &kaiv1.SchedulingShard{
				ObjectMeta: metav1.ObjectMeta{Name: "default"},
				Spec:       kaiv1.SchedulingShardSpec{PartitionLabelValue: ""},
			},
			expected: "kai-scheduler-default",
		},
		{
			name: "second empty-partition shard stays unique",
			shard: &kaiv1.SchedulingShard{
				ObjectMeta: metav1.ObjectMeta{Name: "catch-all"},
				Spec:       kaiv1.SchedulingShardSpec{PartitionLabelValue: ""},
			},
			expected: "kai-scheduler-catch-all",
		},
		{
			name: "partitioned shard uses shard name rather than partition",
			shard: &kaiv1.SchedulingShard{
				ObjectMeta: metav1.ObjectMeta{Name: "gpu-shard"},
				Spec:       kaiv1.SchedulingShardSpec{PartitionLabelValue: "gpu-nodes"},
			},
			expected: "kai-scheduler-gpu-shard",
		},
	}

	seen := map[string]string{}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := LeaseName(config, tt.shard)
			assert.Equal(t, tt.expected, got)
			if other, exists := seen[got]; exists {
				t.Fatalf("lease name %q collided between shards %q and %q", got, other, tt.shard.Name)
			}
			seen[got] = tt.shard.Name
		})
	}

	defaultShard := &kaiv1.SchedulingShard{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec:       kaiv1.SchedulingShardSpec{PartitionLabelValue: ""},
	}
	otherEmpty := &kaiv1.SchedulingShard{
		ObjectMeta: metav1.ObjectMeta{Name: "catch-all"},
		Spec:       kaiv1.SchedulingShardSpec{PartitionLabelValue: ""},
	}
	assert.NotEqual(t, LeaseName(config, defaultShard), LeaseName(config, otherEmpty),
		"two shards with empty partitionLabelValue must not share a Lease")
}

func TestEndpointSliceForShard_isolatesEmptyPartitionLeases(t *testing.T) {
	ctx := context.Background()
	config := &kaiv1.Config{
		Spec: kaiv1.ConfigSpec{
			Global: &kaiv1.GlobalConfig{
				SchedulerName: ptr.To("kai-scheduler"),
			},
			Namespace: "kai-system",
			Scheduler: &kaiv1scheduler.Scheduler{
				Replicas: ptr.To(int32(2)),
				SchedulerService: &kaiv1scheduler.Service{
					Port:       ptr.To(8080),
					TargetPort: ptr.To(8080),
					Type:       ptr.To(corev1.ServiceTypeClusterIP),
				},
			},
		},
	}
	config.Spec.SetDefaultsWhereNeeded()

	defaultShard := &kaiv1.SchedulingShard{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec:       kaiv1.SchedulingShardSpec{PartitionLabelValue: ""},
	}
	otherShard := &kaiv1.SchedulingShard{
		ObjectMeta: metav1.ObjectMeta{Name: "catch-all"},
		Spec:       kaiv1.SchedulingShardSpec{PartitionLabelValue: ""},
	}

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	require.NoError(t, discoveryv1.AddToScheme(scheme))

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{Name: LeaseName(config, defaultShard), Namespace: "kai-system"},
			Spec:       coordinationv1.LeaseSpec{HolderIdentity: ptr.To("kai-scheduler-default-abc_uuid")},
		},
		&coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{Name: LeaseName(config, otherShard), Namespace: "kai-system"},
			Spec:       coordinationv1.LeaseSpec{HolderIdentity: ptr.To("kai-scheduler-catch-all-xyz_uuid")},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "kai-scheduler-default-abc", Namespace: "kai-system"},
			Status:     corev1.PodStatus{PodIP: "10.0.0.1"},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "kai-scheduler-catch-all-xyz", Namespace: "kai-system"},
			Status:     corev1.PodStatus{PodIP: "10.0.0.2"},
		},
	).Build()

	defaultES, err := NewSchedulerForShard(defaultShard).endpointSliceForShard(ctx, fakeClient, config, defaultShard)
	require.NoError(t, err)
	otherES, err := NewSchedulerForShard(otherShard).endpointSliceForShard(ctx, fakeClient, config, otherShard)
	require.NoError(t, err)

	defaultSlice, ok := defaultES.(*discoveryv1.EndpointSlice)
	require.True(t, ok)
	otherSlice, ok := otherES.(*discoveryv1.EndpointSlice)
	require.True(t, ok)

	require.Len(t, defaultSlice.Endpoints, 1)
	require.Len(t, otherSlice.Endpoints, 1)
	assert.Equal(t, []string{"10.0.0.1"}, defaultSlice.Endpoints[0].Addresses)
	assert.Equal(t, []string{"10.0.0.2"}, otherSlice.Endpoints[0].Addresses)
	assert.Equal(t, "kai-scheduler-default-abc", defaultSlice.Endpoints[0].TargetRef.Name)
	assert.Equal(t, "kai-scheduler-catch-all-xyz", otherSlice.Endpoints[0].TargetRef.Name)
}

func TestServiceAccountForScheduler(t *testing.T) {
	tests := []struct {
		name         string
		config       *kaiv1.Config
		expectedName string
	}{
		{
			name: "default scheduler name",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To("other-kai-scheduler"),
					},
				},
			},
			expectedName: "scheduler",
		},
		{
			name: "custom scheduler name",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To("custom-scheduler"),
					},
				},
			},
			expectedName: "scheduler",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := fake.NewClientBuilder().Build()
			tt.config.Spec.SetDefaultsWhereNeeded()

			s := &SchedulerForConfig{BaseResourceName: defaultResourceName}
			sa, err := s.serviceAccountForKAIConfig(ctx, client, tt.config)
			require.NoError(t, err)
			assert.NotNil(t, sa)

			assert.Equal(t, tt.expectedName, sa.GetName())
			assert.Equal(t, tt.config.Spec.Namespace, sa.GetNamespace())
		})
	}
}

func TestMarshalingShardVsConfig(t *testing.T) {
	shardSpecString := `
spec:
  partitionLabelValue: ""
  placementStrategy:
    cpu: binpack
    gpu: binpack
  usageDBConfig:
    clientType: prometheus
    connectionString: http://prometheus-operated.kai-scheduler.svc.cluster.local:9090
    usageParams:
      halfLifePeriod: 10m
      windowSize: 10m
      windowType: sliding
`

	shardSpec := &kaiv1.SchedulingShardSpec{}
	err := yaml.Unmarshal([]byte(shardSpecString), shardSpec)
	assert.NoError(t, err)

	configString := `actions: allocate,consolidation,reclaim,preempt,stalegangeviction
tiers:
- plugins:
  - name: predicates
  - name: proportion
  - name: priority
  - name: nodeavailability
  - name: resourcetype
  - name: podaffinity
  - name: elastic
  - name: kubeflow
  - name: ray
  - name: subgrouporder
  - name: taskorder
  - name: nominatednode
  - name: dynamicresources
  - name: minruntime
  - name: topology
  - name: snapshot
  - name: sg-nodelocalgreedy
  - name: sg-multinodegang
  - name: gpupack
  - name: nodeplacement
    arguments:
      cpu: binpack
      gpu: binpack
  - name: gpusharingorder
  - name: backgroundpods
usageDBConfig:
  clientType: prometheus
  connectionString: http://prometheus-operated.kai-scheduler.svc.cluster.local:9090
  usageParams:
    halfLifePeriod: 10m
    windowSize: 10m
    windowType: sliding
`
	config := &conf.SchedulerConfiguration{}
	err = yaml.Unmarshal([]byte(configString), config)
	assert.NoError(t, err)
}

func TestGetUsageDBConfig(t *testing.T) {
	tests := []struct {
		name        string
		shard       *kaiv1.SchedulingShard
		kaiConfig   *kaiv1.Config
		expectError bool
		errorMsg    string
		validate    func(t *testing.T, result *usagedbapi.UsageDBConfig)
	}{
		{
			name:        "nil shard",
			shard:       nil,
			kaiConfig:   &kaiv1.Config{},
			expectError: true,
			errorMsg:    "shard cannot be nil",
		},
		{
			name:        "nil kaiConfig",
			shard:       &kaiv1.SchedulingShard{},
			kaiConfig:   nil,
			expectError: true,
			errorMsg:    "kaiConfig cannot be nil",
		},
		{
			name: "nil UsageDBConfig",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: nil,
				},
			},
			kaiConfig:   &kaiv1.Config{},
			expectError: false,
			validate: func(t *testing.T, result *usagedbapi.UsageDBConfig) {
				assert.Nil(t, result)
			},
		},
		{
			name: "non-prometheus client type",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType:       "custom",
						ConnectionString: "http://custom-db:9090",
					},
				},
			},
			kaiConfig:   &kaiv1.Config{},
			expectError: false,
			validate: func(t *testing.T, result *usagedbapi.UsageDBConfig) {
				assert.NotNil(t, result)
				assert.Equal(t, "custom", result.ClientType)
				assert.Equal(t, "http://custom-db:9090", result.ConnectionString)
			},
		},
		{
			name: "prometheus with explicit connection string",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType:       "prometheus",
						ConnectionString: "http://external-prometheus:9090",
					},
				},
			},
			kaiConfig:   &kaiv1.Config{},
			expectError: false,
			validate: func(t *testing.T, result *usagedbapi.UsageDBConfig) {
				assert.NotNil(t, result)
				assert.Equal(t, "prometheus", result.ClientType)
				assert.Equal(t, "http://external-prometheus:9090", result.ConnectionString)
			},
		},
		{
			name: "prometheus with internal prometheus enabled",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType: "prometheus",
					},
				},
			},
			kaiConfig: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: "kai-system",
					Prometheus: &kaiprometheus.Prometheus{
						Enabled: ptr.To(true),
					},
				},
			},
			expectError: false,
			validate: func(t *testing.T, result *usagedbapi.UsageDBConfig) {
				assert.NotNil(t, result)
				assert.Equal(t, "prometheus", result.ClientType)
				assert.Equal(t, "http://usage-prometheus.kai-system.svc.cluster.local:9090", result.ConnectionString)
			},
		},
		{
			name: "prometheus with external TSDB connection",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType: "prometheus",
					},
				},
			},
			kaiConfig: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: "kai-system",
					Prometheus: &kaiprometheus.Prometheus{
						ExternalPrometheusUrl: ptr.To("http://external-tsdb:9090"),
					},
				},
			},
			expectError: false,
			validate: func(t *testing.T, result *usagedbapi.UsageDBConfig) {
				assert.NotNil(t, result)
				assert.Equal(t, "prometheus", result.ClientType)
				assert.Equal(t, "http://external-tsdb:9090", result.ConnectionString)
			},
		},
		{
			name: "prometheus with external TSDB connection and internal prometheus enabled",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType: "prometheus",
					},
				},
			},
			kaiConfig: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: "kai-system",
					Prometheus: &kaiprometheus.Prometheus{
						Enabled:               ptr.To(true),
						ExternalPrometheusUrl: ptr.To("http://external-tsdb:9090"),
					},
				},
			},
			expectError: false,
			validate: func(t *testing.T, result *usagedbapi.UsageDBConfig) {
				assert.NotNil(t, result)
				assert.Equal(t, "http://external-tsdb:9090", result.ConnectionString)
			},
		},
		{
			name: "prometheus with empty external TSDB connection and internal prometheus enabled",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType: "prometheus",
					},
				},
			},
			kaiConfig: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: "kai-system",
					Prometheus: &kaiprometheus.Prometheus{
						Enabled:               ptr.To(true),
						ExternalPrometheusUrl: ptr.To(""),
					},
				},
			},
			expectError: false,
			validate: func(t *testing.T, result *usagedbapi.UsageDBConfig) {
				assert.NotNil(t, result)
				assert.Equal(t, "http://usage-prometheus.kai-system.svc.cluster.local:9090", result.ConnectionString)
			},
		},
		{
			name: "prometheus with explicit connection string and external TSDB connection",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType:       "prometheus",
						ConnectionString: "http://shard-prometheus:9090",
					},
				},
			},
			kaiConfig: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: "kai-system",
					Prometheus: &kaiprometheus.Prometheus{
						Enabled:               ptr.To(true),
						ExternalPrometheusUrl: ptr.To("http://external-tsdb:9090"),
					},
				},
			},
			expectError: false,
			validate: func(t *testing.T, result *usagedbapi.UsageDBConfig) {
				assert.NotNil(t, result)
				assert.Equal(t, "http://shard-prometheus:9090", result.ConnectionString)
			},
		},
		{
			name: "prometheus with nil prometheus config",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType: "prometheus",
					},
				},
			},
			kaiConfig: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace:  "kai-system",
					Prometheus: nil,
				},
			},
			expectError: true,
			errorMsg:    "prometheus connection string not configured",
		},
		{
			name: "prometheus with prometheus.enabled = false",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType: "prometheus",
					},
				},
			},
			kaiConfig: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: "kai-system",
					Prometheus: &kaiprometheus.Prometheus{
						Enabled: ptr.To(false),
					},
				},
			},
			expectError: true,
			errorMsg:    "prometheus connection string not configured",
		},
		{
			name: "prometheus with nil global config",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType: "prometheus",
					},
				},
			},
			kaiConfig: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: "kai-system",
					Global:    nil,
				},
			},
			expectError: true,
			errorMsg:    "prometheus connection string not configured",
		},
		{
			name: "deep copy preserves usage params",
			shard: &kaiv1.SchedulingShard{
				Spec: kaiv1.SchedulingShardSpec{
					UsageDBConfig: &usagedbapi.UsageDBConfig{
						ClientType:       "prometheus",
						ConnectionString: "http://prometheus:9090",
						UsageParams: &usagedbapi.UsageParams{
							HalfLifePeriod: &metav1.Duration{Duration: 10 * time.Minute},
							WindowSize:     monitoringv1.DurationPointer("20m"),
						},
					},
				},
			},
			kaiConfig:   &kaiv1.Config{},
			expectError: false,
			validate: func(t *testing.T, result *usagedbapi.UsageDBConfig) {
				assert.NotNil(t, result)
				assert.NotNil(t, result.UsageParams)
				assert.Equal(t, 10*time.Minute, result.UsageParams.HalfLifePeriod.Duration)
				assert.Equal(t, monitoringv1.Duration("20m"), *result.UsageParams.WindowSize)
				assert.Equal(t, "http://prometheus:9090", result.ConnectionString)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := getUsageDBConfig(tt.shard, tt.kaiConfig)

			if tt.expectError {
				require.Error(t, err)
				if tt.errorMsg != "" {
					assert.Contains(t, err.Error(), tt.errorMsg)
				}
			} else {
				require.NoError(t, err)
				if tt.validate != nil {
					tt.validate(t, result)
				}
			}
		})
	}
}

func TestPodDisruptionBudgetForShard(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientBuilder().Build()

	shard := &kaiv1.SchedulingShard{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
	}
	shard.Spec.SetDefaultsWhereNeeded()

	tests := []struct {
		name              string
		replicas          int32
		pdbEnabled        bool
		maxUnavailable    int32
		expectPDBCreation bool
	}{
		{
			name:              "skip PDB when replicas is one",
			replicas:          1,
			pdbEnabled:        true,
			maxUnavailable:    1,
			expectPDBCreation: false,
		},
		{
			name:              "create PDB when replicas greater than one and enabled",
			replicas:          2,
			pdbEnabled:        true,
			maxUnavailable:    1,
			expectPDBCreation: true,
		},
		{
			name:              "skip PDB when disabled",
			replicas:          3,
			pdbEnabled:        false,
			maxUnavailable:    1,
			expectPDBCreation: false,
		},
		{
			name:              "custom maxUnavailable",
			replicas:          2,
			pdbEnabled:        true,
			maxUnavailable:    2,
			expectPDBCreation: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &kaiv1.Config{}
			config.Spec.SetDefaultsWhereNeeded()
			config.Spec.Scheduler.Replicas = ptr.To(tt.replicas)
			config.Spec.Scheduler.Service.PodDisruptionBudget = &kaiv1common.PodDisruptionBudget{
				Enabled:        ptr.To(tt.pdbEnabled),
				MaxUnavailable: ptr.To(tt.maxUnavailable),
			}

			s := NewSchedulerForShard(shard)
			obj, err := s.podDisruptionBudgetForShard(ctx, client, config, shard)
			require.NoError(t, err)

			if !tt.expectPDBCreation {
				assert.Nil(t, obj)
				return
			}

			require.NotNil(t, obj)
			pdb, ok := obj.(*policyv1.PodDisruptionBudget)
			require.True(t, ok, "object should be PodDisruptionBudget")
			assert.Equal(t, "kai-scheduler-default", pdb.Name)
			assert.Equal(t, constants.DefaultKAINamespace, pdb.Namespace)
			require.NotNil(t, pdb.Spec.MaxUnavailable)
			assert.Equal(t, tt.maxUnavailable, pdb.Spec.MaxUnavailable.IntVal)
			require.NotNil(t, pdb.Spec.Selector)
			assert.Equal(t, "kai-scheduler-default", pdb.Spec.Selector.MatchLabels["app"])
		})
	}
}
