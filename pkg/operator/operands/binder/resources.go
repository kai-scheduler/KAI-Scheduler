// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package binder

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	binderplugins "github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"
	kaiConfigUtils "github.com/kai-scheduler/KAI-scheduler/pkg/operator/config"
	"github.com/kai-scheduler/KAI-scheduler/pkg/operator/operands/common"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	kaiv1binder "github.com/kai-scheduler/api/kai/v1/binder"
)

const (
	defaultResourceName = "binder"
	versionLabelName    = "app.kubernetes.io/version"
)

func (b *Binder) deploymentForKAIConfig(
	ctx context.Context, runtimeClient client.Reader, kaiConfig *kaiv1.Config,
) ([]client.Object, error) {

	config := kaiConfig.Spec.Binder
	deployment, err := common.DeploymentForKAIConfig(ctx, runtimeClient, kaiConfig, config.Service, b.BaseResourceName)
	if err != nil {
		return nil, err
	}

	fakeGPU, err := hasFakeGPUNodes(ctx, runtimeClient)
	if err != nil {
		return nil, err
	}

	if err := resolveCDIEnabled(ctx, runtimeClient, config); err != nil {
		return nil, err
	}
	if err := resolveNRIPluginEnabled(ctx, runtimeClient, config); err != nil {
		return nil, err
	}

	common.MountBindingCredentials(deployment, true)
	deployment.Spec.Strategy.Type = appsv1.RecreateDeploymentStrategyType
	deployment.Spec.Strategy.RollingUpdate = nil
	deployment.Spec.Replicas = config.Replicas
	binderArgs, err := buildArgsList(kaiConfig, config, fakeGPU)
	if err != nil {
		return nil, fmt.Errorf("failed to build binder args: %w", err)
	}
	deployment.Spec.Template.Spec.Containers[0].Args = binderArgs

	return []client.Object{deployment}, nil
}

func (b *Binder) serviceAccountForKAIConfig(
	ctx context.Context, runtimeClient client.Reader, kaiConfig *kaiv1.Config,
) ([]client.Object, error) {
	sa, err := common.ObjectForKAIConfig(ctx, runtimeClient, &v1.ServiceAccount{}, b.BaseResourceName,
		kaiConfig.Spec.Namespace)
	if err != nil {
		return nil, err
	}
	sa.(*v1.ServiceAccount).TypeMeta = metav1.TypeMeta{
		Kind:       "ServiceAccount",
		APIVersion: "v1",
	}
	return []client.Object{sa}, err
}

func (b *Binder) podDisruptionBudgetForKAIConfig(
	ctx context.Context, runtimeClient client.Reader, kaiConfig *kaiv1.Config,
) ([]client.Object, error) {
	config := kaiConfig.Spec.Binder
	pdbObj, err := common.PodDisruptionBudgetForKAIConfig(
		ctx,
		runtimeClient,
		kaiConfig.Spec.Namespace,
		b.BaseResourceName,
		config.Replicas,
		config.Service,
	)
	if err != nil {
		return nil, err
	}
	if pdbObj == nil {
		return nil, nil
	}

	return []client.Object{pdbObj}, nil
}

func (b *Binder) serviceForKAIConfig(
	ctx context.Context, runtimeClient client.Reader, kaiConfig *kaiv1.Config,
) ([]client.Object, error) {
	serviceObj, err := common.ObjectForKAIConfig(ctx, runtimeClient, &v1.Service{}, b.BaseResourceName,
		kaiConfig.Spec.Namespace)
	if err != nil {
		return nil, err
	}

	service := serviceObj.(*v1.Service)
	service.TypeMeta = metav1.TypeMeta{
		Kind:       "Service",
		APIVersion: "v1",
	}
	config := kaiConfig.Spec.Binder

	service.Spec.Ports = []v1.ServicePort{
		{Name: "grpc-binding", Port: bindings.Port, TargetPort: intstr.FromInt(bindings.Port), Protocol: v1.ProtocolTCP},
		{
			Name:       "http-metrics",
			Port:       int32(*config.MetricsPort),
			Protocol:   v1.ProtocolTCP,
			TargetPort: intstr.FromInt(*config.MetricsPort),
		},
	}
	service.Spec.Selector = map[string]string{
		"app": b.BaseResourceName,
	}

	service.Spec.SessionAffinity = v1.ServiceAffinityNone
	service.Spec.Type = v1.ServiceTypeClusterIP

	return []client.Object{service}, nil
}

func hasFakeGPUNodes(ctx context.Context, k8sClient client.Reader) (bool, error) {
	var nodes v1.NodeList

	err := k8sClient.List(
		ctx, &nodes,
		client.MatchingLabels{
			"run.ai/fake.gpu": "true",
		})
	if err != nil {
		return false, err
	}

	if len(nodes.Items) > 0 {
		return true, nil
	}

	return false, nil
}

func resourceReservationServiceAccount(
	ctx context.Context, readerClient client.Reader,
	kaiConfig *kaiv1.Config,
) ([]client.Object, error) {
	sa := &v1.ServiceAccount{}

	err := readerClient.Get(ctx, client.ObjectKey{
		Namespace: *kaiConfig.Spec.Binder.ResourceReservation.Namespace,
		Name:      *kaiConfig.Spec.Binder.ResourceReservation.ServiceAccountName,
	}, sa)
	if client.IgnoreNotFound(err) != nil {
		return nil, err
	}

	sa.Name = *kaiConfig.Spec.Binder.ResourceReservation.ServiceAccountName
	sa.Namespace = *kaiConfig.Spec.Binder.ResourceReservation.Namespace

	imagePullSecrets := make(map[string]bool)
	for _, secret := range sa.ImagePullSecrets {
		imagePullSecrets[secret.Name] = true
	}

	for _, secret := range kaiConfigUtils.GetGlobalImagePullSecrets(kaiConfig.Spec.Global) {
		if !imagePullSecrets[secret.Name] {
			imagePullSecrets[secret.Name] = true
		}
	}

	sa.ImagePullSecrets = make([]v1.LocalObjectReference, 0, len(imagePullSecrets))
	for secretName := range imagePullSecrets {
		sa.ImagePullSecrets = append(sa.ImagePullSecrets, v1.LocalObjectReference{Name: secretName})
	}

	return []client.Object{sa}, nil
}

func buildArgsList(kaiConfig *kaiv1.Config, config *kaiv1binder.Binder, fakeGPU bool) ([]string, error) {
	args := []string{
		"--scheduler-name",
		*kaiConfig.Spec.Global.SchedulerName,
		"--resource-reservation-namespace",
		*config.ResourceReservation.Namespace,
		"--resource-reservation-service-account",
		*config.ResourceReservation.ServiceAccountName,
		"--resource-reservation-app-label",
		*config.ResourceReservation.AppLabel,
		"--resource-reservation-pod-image",
		config.ResourceReservation.Image.Url(),
		"--scale-adjust-namespace",
		*kaiConfig.Spec.NodeScaleAdjuster.Args.NodeScaleNamespace,
		"--health-probe-bind-address",
		fmt.Sprintf(":%d", *config.ProbePort),
		"--metrics-bind-address",
		fmt.Sprintf(":%d", *config.MetricsPort),
	}
	if config.MaxConcurrentReconciles != nil {
		args = append(args, fmt.Sprintf("--max-concurrent-reconciles=%d",
			*config.MaxConcurrentReconciles))
	}

	if config.ResourceReservation.AllocationTimeout != nil {
		args = append(args, fmt.Sprintf("--resource-reservation-allocation-timeout=%d",
			*config.ResourceReservation.AllocationTimeout))
	}

	pluginsConfig := binderplugins.FromAPIConfig(config.Plugins)
	pluginsJSON, err := json.Marshal(pluginsConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal binder plugins: %w", err)
	}
	args = append(args, "--plugins", string(pluginsJSON))

	if fakeGPU {
		args = append(args, "--fake-gpu-nodes")
	}

	if common.IsFIPSOnly(kaiConfig.Spec.Global) {
		args = append(args, "--fips-only")
	}

	if config.Replicas != nil && *config.Replicas > 1 {
		args = append(args, "--leader-elect")
	}

	if config.Service.K8sClientConfig.QPS != nil {
		args = append(args, []string{"--qps", fmt.Sprintf("%d", *config.Service.K8sClientConfig.QPS)}...)
	}
	if config.Service.K8sClientConfig.Burst != nil {
		args = append(args, []string{"--burst", fmt.Sprintf("%d", *config.Service.K8sClientConfig.Burst)}...)
	}

	if kaiConfig.Spec.QueueController.MetricsNamespace != nil {
		args = append(args, "--metrics-namespace", *kaiConfig.Spec.QueueController.MetricsNamespace)
	}

	args = common.AddControllerRuntimeJSONLogArg(kaiConfig.Spec.Global.JSONLog, args)

	if config.ResourceReservation.RuntimeClassName != nil && len(*config.ResourceReservation.RuntimeClassName) > 0 {
		args = append(args, fmt.Sprintf("--runtime-class-name=%s", *config.ResourceReservation.RuntimeClassName))
	}

	// Serialize and add GPU reservation pod resource configurations
	if config.ResourceReservation.PodResources != nil {
		resourceRequirements := v1.ResourceRequirements{
			Requests: config.ResourceReservation.PodResources.Requests,
			Limits:   config.ResourceReservation.PodResources.Limits,
		}
		resourcesJSON, err := json.Marshal(resourceRequirements)
		if err == nil {
			args = append(args, "--resource-reservation-pod-resources", string(resourcesJSON))
		}
	}

	if config.ResourceReservation.ReservationPodSecurityContext != nil {
		secJSON, err := json.Marshal(config.ResourceReservation.ReservationPodSecurityContext)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal pod security context: %w", err)
		}
		args = append(args, "--resource-reservation-pod-security-context", string(secJSON))
	}

	containerSecCtx := config.ResourceReservation.ReservationContainerSecurityContext
	if containerSecCtx == nil {
		containerSecCtx = kaiConfig.Spec.Global.GetSecurityContext()
	}
	if containerSecCtx != nil {
		secJSON, err := json.Marshal(containerSecCtx)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal container security context: %w", err)
		}
		args = append(args, "--resource-reservation-container-security-context", string(secJSON))
	}

	return args, nil
}

// resolveCDIEnabled fills the cdiEnabled plugin argument on the CDI-aware plugins
// (gpusharing, nvfractions) when it has not been explicitly supplied. Resolution
// order (highest priority first): explicit plugin arg, explicit Binder.CDIEnabled,
// ClusterPolicy auto-detect. The auto-detected value is resolved at most once and
// shared by both plugins so they agree.
func resolveCDIEnabled(ctx context.Context, runtimeClient client.Reader, config *kaiv1binder.Binder) error {
	cdiAwarePlugins := []string{kaiv1binder.GPUSharingPluginName, kaiv1binder.NvFractionsPluginName}

	// Nothing to do unless at least one CDI-aware plugin is present without an
	// explicit cdiEnabled argument; avoid the ClusterPolicy lookup otherwise.
	if !needsCDIEnabledResolution(config, cdiAwarePlugins) {
		return nil
	}

	cdiEnabled, err := detectCDIEnabled(ctx, runtimeClient, config)
	if err != nil {
		return err
	}

	for _, name := range cdiAwarePlugins {
		pluginConfig, ok := config.Plugins[name]
		if !ok {
			continue
		}
		if _, set := pluginConfig.Arguments[kaiv1binder.CDIEnabledArgument]; set {
			continue
		}
		if pluginConfig.Arguments == nil {
			pluginConfig.Arguments = map[string]string{}
		}
		pluginConfig.Arguments[kaiv1binder.CDIEnabledArgument] = strconv.FormatBool(cdiEnabled)
		config.Plugins[name] = pluginConfig
	}
	return nil
}

func resolveNRIPluginEnabled(ctx context.Context, runtimeClient client.Reader, config *kaiv1binder.Binder) error {
	pluginConfig, ok := config.Plugins[kaiv1binder.GPUSharingPluginName]
	if !ok {
		return nil
	}
	if _, set := pluginConfig.Arguments[kaiv1binder.NRIPluginEnabledArgument]; set {
		return nil
	}

	nriPluginEnabled, err := common.IsGPUOperatorNRIPluginEnabled(ctx, runtimeClient)
	if err != nil {
		return err
	}

	if pluginConfig.Arguments == nil {
		pluginConfig.Arguments = map[string]string{}
	}
	pluginConfig.Arguments[kaiv1binder.NRIPluginEnabledArgument] = strconv.FormatBool(nriPluginEnabled)
	config.Plugins[kaiv1binder.GPUSharingPluginName] = pluginConfig
	return nil
}

// needsCDIEnabledResolution reports whether any of the given plugins is
// configured but missing an explicit cdiEnabled argument.
func needsCDIEnabledResolution(config *kaiv1binder.Binder, pluginNames []string) bool {
	for _, name := range pluginNames {
		pluginConfig, ok := config.Plugins[name]
		if !ok {
			continue
		}
		if _, set := pluginConfig.Arguments[kaiv1binder.CDIEnabledArgument]; !set {
			return true
		}
	}
	return false
}

// detectCDIEnabled returns the effective cdiEnabled value: the explicit
// Binder.CDIEnabled when set, otherwise the ClusterPolicy auto-detected value.
func detectCDIEnabled(ctx context.Context, runtimeClient client.Reader, config *kaiv1binder.Binder) (bool, error) {
	if config.CDIEnabled != nil {
		return *config.CDIEnabled, nil
	}
	return common.IsGPUOperatorCDIEnabled(ctx, runtimeClient)
}
