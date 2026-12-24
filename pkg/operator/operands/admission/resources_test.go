// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package admission

import (
	"context"
	"testing"

	nvidiav1 "github.com/kai-scheduler/KAI-scheduler/third_party/nvidia/gpu-operator/api/nvidia/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/kai-scheduler/api/constants"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	"github.com/kai-scheduler/api/kai/v1/admission"
	kaiv1binder "github.com/kai-scheduler/api/kai/v1/binder"
	"github.com/kai-scheduler/api/kai/v1/common"
	kaiv1qc "github.com/kai-scheduler/api/kai/v1/queue_controller"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestDeploymentForKAIConfig(t *testing.T) {
	tests := []struct {
		name            string
		config          *kaiv1.Config
		clusterPolicy   *nvidiav1.ClusterPolicy
		expectedArgs    []string
		notExpectedArgs []string
	}{
		{
			name: "basic configuration without GPU sharing",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(1)),
						GPUSharing: ptr.To(false),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			expectedArgs: []string{
				"--scheduler-name", constants.DefaultSchedulerName,
				"--webhook-addr", "9443",
				"--health-probe-bind-address", ":8081",
				"--metrics-bind-address", ":8080",
				"--qps", "20",
				"--burst", "100",
			},
			notExpectedArgs: []string{
				"--gpu-sharing-enabled=true",
				"--metrics-namespace",
			},
		},
		{
			name: "configuration with metrics namespace from queue controller",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					QueueController: &kaiv1qc.QueueController{
						MetricsNamespace: ptr.To("monitoring"),
					},
					Admission: &admission.Admission{
						Replicas: ptr.To(int32(1)),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			expectedArgs: []string{
				"--metrics-bind-address", ":8080",
				"--metrics-namespace", "monitoring",
			},
		},
		{
			name: "configuration with GPU sharing enabled",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(1)),
						GPUSharing: ptr.To(true),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			expectedArgs: []string{
				"--scheduler-name", constants.DefaultSchedulerName,
				"--webhook-addr", "9443",
				"--health-probe-bind-address", ":8081",
				"--metrics-bind-address", ":8080",
				"--gpu-sharing-enabled=true",
			},
		},
		{
			name: "nri plugin enabled from gpu-operator cluster-policy",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:                    ptr.To(int32(1)),
						GPUSharing:                  ptr.To(true),
						GPUFractionRuntimeClassName: ptr.To("custom-runtime-class"),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			clusterPolicy: &nvidiav1.ClusterPolicy{
				ObjectMeta: metav1.ObjectMeta{Name: "cluster-policy"},
				Spec: nvidiav1.ClusterPolicySpec{
					CDI: nvidiav1.CDIConfigSpec{NRIPluginEnabled: ptr.To(true)},
				},
			},
			expectedArgs: []string{
				"--gpu-sharing-enabled=true",
				"--nri-plugin-enabled=true",
				"--gpu-fraction-runtime-class-name",
				"",
			},
			notExpectedArgs: []string{
				"custom-runtime-class",
			},
		},
		{
			name: "configuration with leader election",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(2)),
						GPUSharing: ptr.To(false),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			expectedArgs: []string{
				"--scheduler-name", constants.DefaultSchedulerName,
				"--webhook-addr", "9443",
				"--health-probe-bind-address", ":8081",
				"--metrics-bind-address", ":8080",
				"--leader-elect",
			},
		},
		{
			name: "configuration with default gpu pod runtime class",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(2)),
						GPUSharing: ptr.To(false),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			expectedArgs: []string{
				"--scheduler-name", constants.DefaultSchedulerName,
				"--webhook-addr", "9443",
				"--health-probe-bind-address", ":8081",
				"--metrics-bind-address", ":8080",
				"--leader-elect",
				"--gpu-fraction-runtime-class-name", constants.DefaultRuntimeClassName,
			},
		},
		{
			name: "configuration with custom gpu fraction runtime class",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(2)),
						GPUSharing: ptr.To(false),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
						GPUFractionRuntimeClassName: ptr.To("custom-runtime-class"),
					},
				},
			},
			expectedArgs: []string{
				"--scheduler-name", constants.DefaultSchedulerName,
				"--webhook-addr", "9443",
				"--health-probe-bind-address", ":8081",
				"--metrics-bind-address", ":8080",
				"--leader-elect",
				"--gpu-fraction-runtime-class-name", "custom-runtime-class",
			},
		},
		{
			name: "configuration with deprecated gpu pod runtime class falls back",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(2)),
						GPUSharing: ptr.To(false),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
						GPUPodRuntimeClassName: ptr.To("legacy-runtime-class"),
					},
				},
			},
			expectedArgs: []string{
				"--scheduler-name", constants.DefaultSchedulerName,
				"--webhook-addr", "9443",
				"--health-probe-bind-address", ":8081",
				"--metrics-bind-address", ":8080",
				"--leader-elect",
				"--gpu-pod-runtime-class-name", "legacy-runtime-class",
			},
			notExpectedArgs: []string{
				"--gpu-fraction-runtime-class-name", constants.DefaultRuntimeClassName,
			},
		},
		{
			name: "configuration with no gpu fraction runtime class",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(2)),
						GPUSharing: ptr.To(false),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
						GPUFractionRuntimeClassName: ptr.To(""),
					},
				},
			},
			expectedArgs: []string{
				"--scheduler-name", constants.DefaultSchedulerName,
				"--webhook-addr", "9443",
				"--health-probe-bind-address", ":8081",
				"--metrics-bind-address", ":8080",
				"--leader-elect",
				"--gpu-fraction-runtime-class-name", "",
			},
		},
		{
			name: "hami-core enabled via binder plugin config",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(1)),
						GPUSharing: ptr.To(true),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
					Binder: &kaiv1binder.Binder{
						Plugins: map[string]kaiv1binder.PluginConfig{
							kaiv1binder.HamiCorePluginName: {
								Enabled: ptr.To(true),
							},
						},
					},
				},
			},
			expectedArgs: []string{
				"--gpu-sharing-enabled=true",
				"--hami-core-enabled=true",
			},
		},
		{
			name: "hami-core disabled by default",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(1)),
						GPUSharing: ptr.To(true),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			expectedArgs: []string{
				"--gpu-sharing-enabled=true",
			},
			notExpectedArgs: []string{
				"--hami-core-enabled=true",
				"--block-nvidia-visible-devices=true",
				"--nv-fractions-enabled=true",
			},
		},
		{
			name: "nv-fractions enabled emits flag",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName:  ptr.To(constants.DefaultSchedulerName),
						GpuSharingMode: ptr.To(common.GpuSharingModeNvFractions),
					},
					Admission: &admission.Admission{
						Replicas: ptr.To(int32(1)),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			expectedArgs: []string{
				"--nv-fractions-enabled=true",
				"--binder-service-account-username",
				"system:serviceaccount:kai-scheduler:binder",
			},
			notExpectedArgs: []string{
				"--gpu-sharing-enabled=true",
				"--hami-core-enabled=true",
			},
		},
		{
			name: "block-nvidia-visible-devices enabled",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:                  ptr.To(int32(1)),
						GPUSharing:                ptr.To(true),
						BlockNvidiaVisibleDevices: ptr.To(true),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			expectedArgs: []string{
				"--block-nvidia-visible-devices=true",
			},
		},
		{
			name: "block-nvidia-visible-devices disabled by default",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						SchedulerName: ptr.To(constants.DefaultSchedulerName),
					},
					Admission: &admission.Admission{
						Replicas:   ptr.To(int32(1)),
						GPUSharing: ptr.To(true),
						Webhook: &admission.Webhook{
							TargetPort:  ptr.To(9443),
							ProbePort:   ptr.To(8081),
							MetricsPort: ptr.To(8080),
						},
					},
				},
			},
			notExpectedArgs: []string{
				"--block-nvidia-visible-devices=true",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			testScheme := scheme.Scheme
			utilruntime.Must(nvidiav1.AddToScheme(testScheme))
			clientBuilder := fake.NewClientBuilder().WithScheme(testScheme)
			if tt.clusterPolicy != nil {
				clientBuilder.WithObjects(tt.clusterPolicy)
			}
			client := clientBuilder.Build()

			tt.config.Spec.SetDefaultsWhereNeeded()
			a := &Admission{BaseResourceName: defaultResourceName}
			objects, err := a.deploymentForKAIConfig(ctx, client, tt.config)
			require.NoError(t, err)
			require.Len(t, objects, 1)

			deploymentObj := objects[0]
			assert.Equal(t, "admission", deploymentObj.GetName())
			assert.Equal(t, constants.DefaultKAINamespace, deploymentObj.GetNamespace())

			deployment := deploymentObj.(*appsv1.Deployment)
			assert.Equal(t, appsv1.RollingUpdateDeploymentStrategyType, deployment.Spec.Strategy.Type)
			require.NotNil(t, deployment.Spec.Strategy.RollingUpdate)
			assert.Equal(t, intstr.FromInt32(0), *deployment.Spec.Strategy.RollingUpdate.MaxUnavailable)
			assert.Equal(t, intstr.FromInt32(1), *deployment.Spec.Strategy.RollingUpdate.MaxSurge)

			container := deployment.Spec.Template.Spec.Containers[0]
			args := container.Args

			// Check expected args
			for _, expectedArg := range tt.expectedArgs {
				assert.Contains(t, args, expectedArg)
			}

			// Check not expected args
			for _, notExpectedArg := range tt.notExpectedArgs {
				assert.NotContains(t, args, notExpectedArg)
			}
		})
	}
}

func TestMutatingWCForKAIConfig(t *testing.T) {
	tests := []struct {
		name                     string
		config                   *kaiv1.Config
		expectQueueLabelSelector bool
	}{
		{
			name: "with queue label selector enabled",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						QueueLabelKey: ptr.To(constants.DefaultQueueLabel),
						NamespaceLabelSelector: map[string]string{
							"environment": "production",
						},
						PodLabelSelector: map[string]string{
							"app": "training",
						},
					},
					Admission: &admission.Admission{
						QueueLabelSelector: ptr.To(true),
						Webhook: &admission.Webhook{
							Port:       ptr.To(443),
							TargetPort: ptr.To(9443),
						},
					},
				},
			},
			expectQueueLabelSelector: true,
		},
		{
			name: "with queue label selector disabled",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						QueueLabelKey: ptr.To(constants.DefaultQueueLabel),
						NamespaceLabelSelector: map[string]string{
							"environment": "production",
						},
						PodLabelSelector: map[string]string{
							"app": "training",
						},
					},
					Admission: &admission.Admission{
						QueueLabelSelector: ptr.To(false),
						Webhook: &admission.Webhook{
							Port:       ptr.To(443),
							TargetPort: ptr.To(9443),
						},
					},
				},
			},
			expectQueueLabelSelector: false,
		},
		{
			name: "with queue label selector not set (defaults to false)",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						QueueLabelKey: ptr.To(constants.DefaultQueueLabel),
						NamespaceLabelSelector: map[string]string{
							"environment": "production",
						},
						PodLabelSelector: map[string]string{
							"app": "training",
						},
					},
					Admission: &admission.Admission{
						Webhook: &admission.Webhook{
							Port:       ptr.To(443),
							TargetPort: ptr.To(9443),
						},
					},
				},
			},
			expectQueueLabelSelector: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := fake.NewClientBuilder().Build()

			tt.config.Spec.SetDefaultsWhereNeeded()

			a := &Admission{BaseResourceName: defaultResourceName}

			// Create a secret first since the function now requires it
			err, secret, webhookName := a.upsertKAIAdmissionCertSecret(ctx, client, tt.config)
			require.NoError(t, err)

			objects, err := a.mutatingWCForKAIConfig(ctx, client, tt.config, secret, webhookName)
			require.NoError(t, err)
			require.Len(t, objects, 1) // webhook only (secret is created separately now)

			// Find the webhook configuration
			var webhook *admissionv1.MutatingWebhookConfiguration
			for _, obj := range objects {
				if w, ok := obj.(*admissionv1.MutatingWebhookConfiguration); ok {
					webhook = w
					break
				}
			}
			require.NotNil(t, webhook, "should have mutating webhook configuration")

			// Check namespace selector
			namespaceSelector := webhook.Webhooks[0].NamespaceSelector
			assert.NotNil(t, namespaceSelector)
			assert.Contains(t, namespaceSelector.MatchLabels, "environment")
			assert.Equal(t, "production", namespaceSelector.MatchLabels["environment"])

			// Check object selector
			objectSelector := webhook.Webhooks[0].ObjectSelector
			assert.NotNil(t, objectSelector)
			assert.Contains(t, objectSelector.MatchLabels, "app")
			assert.Equal(t, "training", objectSelector.MatchLabels["app"])

			// Check queue label selector based on flag
			if tt.expectQueueLabelSelector {
				assert.Len(t, namespaceSelector.MatchExpressions, 2)
				assert.Equal(t, constants.DefaultQueueLabel, namespaceSelector.MatchExpressions[1].Key)
				assert.Equal(t, metav1.LabelSelectorOpExists, namespaceSelector.MatchExpressions[1].Operator)
			} else {
				assert.Len(t, namespaceSelector.MatchExpressions, 1)
			}
		})
	}
}

func TestValidatingWCForKAIConfig(t *testing.T) {
	tests := []struct {
		name                     string
		config                   *kaiv1.Config
		expectQueueLabelSelector bool
	}{
		{
			name: "with queue label selector enabled",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						QueueLabelKey: ptr.To(constants.DefaultQueueLabel),
						NamespaceLabelSelector: map[string]string{
							"environment": "production",
						},
						PodLabelSelector: map[string]string{
							"app": "training",
						},
					},
					Admission: &admission.Admission{
						QueueLabelSelector: ptr.To(true),
						Webhook: &admission.Webhook{
							Port:       ptr.To(443),
							TargetPort: ptr.To(9443),
						},
					},
				},
			},
			expectQueueLabelSelector: true,
		},
		{
			name: "with queue label selector disabled",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						QueueLabelKey: ptr.To(constants.DefaultQueueLabel),
						NamespaceLabelSelector: map[string]string{
							"environment": "production",
						},
						PodLabelSelector: map[string]string{
							"app": "training",
						},
					},
					Admission: &admission.Admission{
						QueueLabelSelector: ptr.To(false),
						Webhook: &admission.Webhook{
							Port:       ptr.To(443),
							TargetPort: ptr.To(9443),
						},
					},
				},
			},
			expectQueueLabelSelector: false,
		},
		{
			name: "with queue label selector not set (defaults to false)",
			config: &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Global: &kaiv1.GlobalConfig{
						QueueLabelKey: ptr.To(constants.DefaultQueueLabel),
						NamespaceLabelSelector: map[string]string{
							"environment": "production",
						},
						PodLabelSelector: map[string]string{
							"app": "training",
						},
					},
					Admission: &admission.Admission{
						Webhook: &admission.Webhook{
							Port:       ptr.To(443),
							TargetPort: ptr.To(9443),
						},
					},
				},
			},
			expectQueueLabelSelector: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := fake.NewClientBuilder().Build()

			tt.config.Spec.SetDefaultsWhereNeeded()
			a := &Admission{BaseResourceName: defaultResourceName}

			// Create a secret first since the function now requires it
			err, secret, webhookName := a.upsertKAIAdmissionCertSecret(ctx, client, tt.config)
			require.NoError(t, err)

			objects, err := a.validatingWCForKAIConfig(ctx, client, tt.config, secret, webhookName)
			require.NoError(t, err)
			require.Len(t, objects, 1) // webhook only (secret is created separately now)

			webhook := objects[0].(*admissionv1.ValidatingWebhookConfiguration)
			require.NotNil(t, webhook, "should have validating webhook configuration")
			require.Len(t, webhook.Webhooks, 3, "expected pods, pods/resize, and topology webhooks")

			// pods/resize webhook is second; verify it uses failurePolicy=Ignore.
			resizeWebhook := webhook.Webhooks[1]
			require.NotNil(t, resizeWebhook.FailurePolicy)
			assert.Equal(t, admissionv1.Ignore, *resizeWebhook.FailurePolicy)
			assert.Equal(t, []string{"pods/resize"}, resizeWebhook.Rules[0].Resources)

			// Check namespace selector
			namespaceSelector := webhook.Webhooks[0].NamespaceSelector
			assert.NotNil(t, namespaceSelector)
			assert.Contains(t, namespaceSelector.MatchLabels, "environment")
			assert.Equal(t, "production", namespaceSelector.MatchLabels["environment"])

			// Check object selector
			objectSelector := webhook.Webhooks[0].ObjectSelector
			assert.NotNil(t, objectSelector)
			assert.Contains(t, objectSelector.MatchLabels, "app")
			assert.Equal(t, "training", objectSelector.MatchLabels["app"])

			// Check queue label selector based on flag
			if tt.expectQueueLabelSelector {
				assert.Len(t, namespaceSelector.MatchExpressions, 2)
				assert.Equal(t, constants.DefaultQueueLabel, namespaceSelector.MatchExpressions[1].Key)
				assert.Equal(t, metav1.LabelSelectorOpExists, namespaceSelector.MatchExpressions[1].Operator)
			} else {
				assert.Len(t, namespaceSelector.MatchExpressions, 1)
			}
		})
	}
}

func TestServiceAccountForKAIConfig(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientBuilder().Build()

	config := &kaiv1.Config{
		Spec: kaiv1.ConfigSpec{
			Namespace: constants.DefaultKAINamespace,
		},
	}

	a := &Admission{BaseResourceName: defaultResourceName}
	objects, err := a.serviceAccountForKAIConfig(ctx, client, config)
	require.NoError(t, err)
	require.Len(t, objects, 1)

	sa := objects[0]
	assert.Equal(t, "admission", sa.GetName())
	assert.Equal(t, constants.DefaultKAINamespace, sa.GetNamespace())
	assert.Equal(t, "ServiceAccount", sa.GetObjectKind().GroupVersionKind().Kind)
}

func TestServiceForKAIConfig(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientBuilder().Build()

	config := &kaiv1.Config{
		Spec: kaiv1.ConfigSpec{
			Namespace: constants.DefaultKAINamespace,
			Admission: &admission.Admission{
				Webhook: &admission.Webhook{
					Port:        ptr.To(443),
					TargetPort:  ptr.To(9443),
					MetricsPort: ptr.To(8080),
				},
			},
		},
	}

	a := &Admission{BaseResourceName: defaultResourceName}
	objects, err := a.serviceForKAIConfig(ctx, client, config)
	require.NoError(t, err)
	require.Len(t, objects, 1)

	service := objects[0]
	assert.Equal(t, "admission", service.GetName())
	assert.Equal(t, constants.DefaultKAINamespace, service.GetNamespace())
	assert.Equal(t, "Service", service.GetObjectKind().GroupVersionKind().Kind)

	// Type assert to access Spec
	serviceObj, ok := service.(*v1.Service)
	require.True(t, ok, "service should be of type *v1.Service")

	// Check ports
	assert.Len(t, serviceObj.Spec.Ports, 2)

	// Find webhook port
	var webhookPort *v1.ServicePort
	for _, port := range serviceObj.Spec.Ports {
		if port.Name == "webhook" {
			webhookPort = &port
			break
		}
	}
	require.NotNil(t, webhookPort, "should have webhook port")
	assert.Equal(t, int32(443), webhookPort.Port)
	assert.Equal(t, int32(9443), webhookPort.TargetPort.IntVal)

	// Find metrics port
	var metricsPort *v1.ServicePort
	for _, port := range serviceObj.Spec.Ports {
		if port.Name == "http-metrics" {
			metricsPort = &port
			break
		}
	}
	require.NotNil(t, metricsPort, "should have metrics port")
	assert.Equal(t, int32(8080), metricsPort.Port)
	assert.Equal(t, int32(8080), metricsPort.TargetPort.IntVal)
}

func TestPodDisruptionBudgetForKAIConfig(t *testing.T) {
	ctx := context.Background()
	client := fake.NewClientBuilder().Build()

	tests := []struct {
		name              string
		replicas          int32
		pdbEnabled        bool
		maxUnavailable    int32
		expectPDBCreation bool
	}{
		{
			name:              "create PDB when replicas greater than one and enabled",
			replicas:          2,
			pdbEnabled:        true,
			maxUnavailable:    1,
			expectPDBCreation: true,
		},
		{
			name:              "skip PDB when replicas is one",
			replicas:          1,
			pdbEnabled:        true,
			maxUnavailable:    1,
			expectPDBCreation: false,
		},
		{
			name:              "skip PDB when disabled",
			replicas:          3,
			pdbEnabled:        false,
			maxUnavailable:    1,
			expectPDBCreation: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &kaiv1.Config{
				Spec: kaiv1.ConfigSpec{
					Namespace: constants.DefaultKAINamespace,
					Admission: &admission.Admission{
						Replicas: ptr.To(tt.replicas),
						Service: &common.Service{
							PodDisruptionBudget: &common.PodDisruptionBudget{
								Enabled:        ptr.To(tt.pdbEnabled),
								MaxUnavailable: ptr.To(tt.maxUnavailable),
							},
						},
					},
				},
			}

			a := &Admission{BaseResourceName: defaultResourceName}
			objects, err := a.podDisruptionBudgetForKAIConfig(ctx, client, config)
			require.NoError(t, err)

			if !tt.expectPDBCreation {
				assert.Empty(t, objects)
				return
			}

			require.Len(t, objects, 1)
			pdb, ok := objects[0].(*policyv1.PodDisruptionBudget)
			require.True(t, ok, "object should be PodDisruptionBudget")
			assert.Equal(t, "admission", pdb.Name)
			assert.Equal(t, constants.DefaultKAINamespace, pdb.Namespace)
			require.NotNil(t, pdb.Spec.MaxUnavailable)
			assert.Equal(t, tt.maxUnavailable, pdb.Spec.MaxUnavailable.IntVal)
			require.NotNil(t, pdb.Spec.Selector)
			assert.Equal(t, "admission", pdb.Spec.Selector.MatchLabels["app"])
		})
	}
}
