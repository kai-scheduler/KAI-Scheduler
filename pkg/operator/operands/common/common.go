// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/exp/slices"

	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/fips"
	kaiConfigUtils "github.com/kai-scheduler/KAI-scheduler/pkg/operator/config"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"
)

var controllerTypes = []string{"Deployment", "DaemonSet"}

const (
	OperatorManagedByLabelKey   = "app.kubernetes.io/managed-by"
	OperatorManagedByLabelValue = "kai-operator"
)

// PodDisruptionBudgetImplementedServices lists operand resource names with operator-side PDB creation.
var PodDisruptionBudgetImplementedServices = map[string]struct{}{
	"admission":           {},
	"scheduler":           {},
	"pod-grouper":         {},
	"binder":              {},
	"queue-controller":    {},
	"podgroup-controller": {},
}

func PodDisruptionBudgetImplemented(serviceName string) bool {
	_, ok := PodDisruptionBudgetImplementedServices[serviceName]
	return ok
}

// KAI services that should be monitored via ServiceMonitor
// For now, we only monitor the queue controller and admission. Add more services here if needed.
var KaiServicesForServiceMonitor = []struct {
	Name     string
	Port     string
	JobLabel string

	LabelSelector map[string]string // optional, if not provided, "app": NAME will be used
	Namespaces    []string          // optional, if not provided, the service will be monitored in the namespace of the KAI config
}{
	{"queue-controller", "metrics", "queue-controller", nil, nil},
	{"admission", "http-metrics", "admission", nil, nil},
	{"kube-state-metrics", "http", "kube-state-metrics",
		map[string]string{"app.kubernetes.io/name": "kube-state-metrics"}, []string{"monitoring", "default"}},
}

func AllControllersAvailable(
	ctx context.Context, readerClient client.Reader, objects []client.Object,
) (bool, error) {
	availableControllers := 0
	errorMessages := []string{}

	for _, obj := range objects {
		objKind := obj.GetObjectKind().GroupVersionKind().Kind
		err := readerClient.Get(ctx, client.ObjectKeyFromObject(obj), obj)
		if err != nil {
			errorMessages = append(errorMessages, err.Error())
			continue
		}

		if slices.Contains(controllerTypes, objKind) {
			available, err := isControllerAvailable(obj, objKind)
			if err != nil {
				errorMessages = append(errorMessages, err.Error())
				continue
			}
			if !available {
				errorMessages = append(errorMessages, fmt.Sprintf(
					"%s [%s] is not available",
					obj.GetObjectKind().GroupVersionKind().Kind, obj.GetName(),
				))
				continue
			}
			availableControllers++
		}
	}

	if len(errorMessages) > 0 {
		return false, fmt.Errorf("%s", strings.Join(errorMessages, "\n"))
	}

	return true, nil
}

func AllObjectsExists(
	ctx context.Context, runtimeClient client.Reader, objects []client.Object,
) (bool, error) {
	for _, obj := range objects {
		err := runtimeClient.Get(ctx, client.ObjectKeyFromObject(obj), obj)
		if err != nil {
			if errors.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
	}

	return true, nil
}

func ObjectForKAIConfig(
	ctx context.Context, runtimeClient client.Reader, object client.Object,
	resourceName string, resourceNamespace string,
) (client.Object, error) {
	err := runtimeClient.Get(ctx, client.ObjectKey{
		Name:      resourceName,
		Namespace: resourceNamespace,
	}, object)
	if err != nil && !errors.IsNotFound(err) {
		return nil, err
	}

	object.SetName(resourceName)
	object.SetNamespace(resourceNamespace)
	if object.GetLabels() == nil {
		object.SetLabels(map[string]string{})
	}
	object.GetLabels()["app"] = resourceName

	return object, nil
}

// EnsureExistingObjectOwnedByKAIConfig ignores a NotFound Get error so callers can
// create the object. If the object already exists, it must be controlled by a Config
// with the same API version, kind, and name as kaiConfig, so a recreated Config can
// adopt leftover resources (see #2372). Otherwise a collision error is returned so we
// do not overwrite another app's resource.
func EnsureExistingObjectOwnedByKAIConfig(err error, obj client.Object, kaiConfig *kaiv1.Config) error {
	if errors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if isOwnedByKAIConfig(obj, kaiConfig) {
		return nil
	}

	kind := obj.GetObjectKind().GroupVersionKind().Kind
	if kind == "" {
		kind = "object"
	}
	owner := metav1.GetControllerOf(obj)
	if owner == nil {
		return fmt.Errorf("%s %q already exists and is not owned by KAI Config %q",
			kind, obj.GetName(), kaiConfig.GetName())
	}
	return fmt.Errorf("%s %q already exists and is owned by %s/%s, not KAI Config %q",
		kind, obj.GetName(), owner.Kind, owner.Name, kaiConfig.GetName())
}

func isOwnedByKAIConfig(obj client.Object, kaiConfig *kaiv1.Config) bool {
	owner := metav1.GetControllerOf(obj)
	if owner == nil {
		return false
	}
	if owner.APIVersion != kaiv1.GroupVersion.String() {
		return false
	}
	expectedKind := kaiConfig.Kind
	if expectedKind == "" {
		expectedKind = "Config"
	}
	if owner.Kind != expectedKind {
		return false
	}
	if kaiConfig.Name != "" && owner.Name != kaiConfig.Name {
		return false
	}
	return true
}

func DeploymentForKAIConfig(
	ctx context.Context, runtimeClient client.Reader, kaiConfig *kaiv1.Config, service *kaiv1common.Service, deploymentName string,
) (*appsv1.Deployment, error) {

	deploymentObj, err := ObjectForKAIConfig(
		ctx, runtimeClient, &appsv1.Deployment{}, deploymentName, kaiConfig.Spec.Namespace)
	if err != nil {
		return nil, err
	}
	deployment := deploymentObj.(*appsv1.Deployment)
	deployment.Labels[OperatorManagedByLabelKey] = OperatorManagedByLabelValue
	deployment.TypeMeta = metav1.TypeMeta{
		Kind:       "Deployment",
		APIVersion: "apps/v1",
	}

	deployment.Spec.Selector = &metav1.LabelSelector{
		MatchLabels: map[string]string{
			"app": deploymentName,
		},
	}

	if deployment.Spec.Template.Labels == nil {
		deployment.Spec.Template.Labels = map[string]string{}
	}
	deployment.Spec.Template.Labels["app"] = deploymentName

	deployment.Spec.Template.Spec.ServiceAccountName = deploymentName
	deployment.Spec.Template.Spec.NodeSelector = kaiConfig.Spec.Global.NodeSelector
	deployment.Spec.Template.Spec.Tolerations = kaiConfig.Spec.Global.Tolerations
	deployment.Spec.Template.Spec.PriorityClassName = ptr.Deref(kaiConfig.Spec.Global.PriorityClassName, "")

	deployment.Spec.Template.Spec.Affinity = MergeAffinities(service.Affinity,
		kaiConfig.Spec.Global.Affinity,
		deployment.Spec.Selector.MatchLabels,
		*kaiConfig.Spec.Global.RequireDefaultPodAntiAffinityTerm)

	deployment.Spec.Template.Spec.Containers = []v1.Container{
		{
			Name:            deploymentName,
			Image:           service.Image.Url(),
			ImagePullPolicy: *service.Image.PullPolicy,
			Resources:       v1.ResourceRequirements(*service.Resources),
			SecurityContext: kaiConfig.Spec.Global.GetSecurityContext(),
			Env:             FIPSOnlyEnv(kaiConfig.Spec.Global),
		},
	}

	deployment.Spec.Template.Spec.ImagePullSecrets = kaiConfigUtils.GetGlobalImagePullSecrets(kaiConfig.Spec.Global)

	return deployment, nil
}

// DaemonSetForKAIConfig builds a DaemonSet for an operand. Unlike DeploymentForKAIConfig it does NOT
// apply the global NodeSelector or merge the global Affinity: those confine KAI management pods to
// management nodes, the opposite of what a node-local DaemonSet (e.g. the NUMA placement exporter)
// needs. Targeting comes from the operand's own nodeSelector/affinity; tolerations merge the
// daemonset-specific global tolerations with the operand's.
func DaemonSetForKAIConfig(
	ctx context.Context, runtimeClient client.Reader, kaiConfig *kaiv1.Config, service *kaiv1common.Service,
	nodeSelector map[string]string, tolerations []v1.Toleration, name string,
) (*appsv1.DaemonSet, error) {
	dsObj, err := ObjectForKAIConfig(ctx, runtimeClient, &appsv1.DaemonSet{}, name, kaiConfig.Spec.Namespace)
	if err != nil {
		return nil, err
	}
	ds := dsObj.(*appsv1.DaemonSet)
	ds.TypeMeta = metav1.TypeMeta{
		Kind:       "DaemonSet",
		APIVersion: "apps/v1",
	}

	ds.Spec.Selector = &metav1.LabelSelector{
		MatchLabels: map[string]string{
			"app": name,
		},
	}

	if ds.Spec.Template.Labels == nil {
		ds.Spec.Template.Labels = map[string]string{}
	}
	ds.Spec.Template.Labels["app"] = name

	ds.Spec.Template.Spec.ServiceAccountName = name
	ds.Spec.Template.Spec.NodeSelector = nodeSelector
	ds.Spec.Template.Spec.Affinity = service.Affinity
	ds.Spec.Template.Spec.Tolerations = append(
		append([]v1.Toleration{}, kaiConfig.Spec.Global.DaemonsetsTolerations...), tolerations...)
	ds.Spec.Template.Spec.PriorityClassName = ptr.Deref(kaiConfig.Spec.Global.PriorityClassName, "")

	ds.Spec.Template.Spec.Containers = []v1.Container{
		{
			Name:            name,
			Image:           service.Image.Url(),
			ImagePullPolicy: *service.Image.PullPolicy,
			Resources:       v1.ResourceRequirements(*service.Resources),
			SecurityContext: kaiConfig.Spec.Global.GetSecurityContext(),
			Env:             FIPSOnlyEnv(kaiConfig.Spec.Global),
		},
	}

	ds.Spec.Template.Spec.ImagePullSecrets = kaiConfigUtils.GetGlobalImagePullSecrets(kaiConfig.Spec.Global)

	return ds, nil
}

// FIPSOnlyEnv returns the GODEBUG env var that forces FIPS 140-3 mode at runtime when
// global.FIPSOnly is set, or nil otherwise. See GlobalConfig.FIPSOnly for the runtime panic
// risk this carries. tlsmlkem=0 works around a crypto/tls gap where its default,
// FIPS-allowed X25519MLKEM768 curve preference internally calls the plain X25519
// primitive, which unconditionally errors under fips140=only - breaking every
// outbound TLS handshake (e.g. to the API server via client-go) unless the hybrid
// curve is disabled. See https://github.com/kubernetes/kubernetes/issues/133743.
func FIPSOnlyEnv(global *kaiv1.GlobalConfig) []v1.EnvVar {
	return fips.OnlyEnv(IsFIPSOnly(global))
}

func IsFIPSOnly(global *kaiv1.GlobalConfig) bool {
	return global != nil && ptr.Deref(global.FIPSOnly, false)
}

func ShouldCreatePodDisruptionBudget(replicas *int32, service *kaiv1common.Service) bool {
	if replicas == nil || *replicas <= 1 {
		return false
	}
	if service == nil || service.PodDisruptionBudget == nil || service.PodDisruptionBudget.Enabled == nil {
		return false
	}
	return *service.PodDisruptionBudget.Enabled
}

func PodDisruptionBudgetForKAIConfig(
	ctx context.Context,
	runtimeClient client.Reader,
	namespace string,
	resourceName string,
	replicas *int32,
	service *kaiv1common.Service,
) (client.Object, error) {
	if !ShouldCreatePodDisruptionBudget(replicas, service) {
		return nil, nil
	}

	pdbObj, err := ObjectForKAIConfig(ctx, runtimeClient, &policyv1.PodDisruptionBudget{}, resourceName, namespace)
	if err != nil {
		return nil, err
	}

	pdb := pdbObj.(*policyv1.PodDisruptionBudget)
	pdb.TypeMeta = metav1.TypeMeta{
		Kind:       "PodDisruptionBudget",
		APIVersion: "policy/v1",
	}
	maxUnavailable := ptr.Deref(service.PodDisruptionBudget.MaxUnavailable, 1)
	pdb.Spec = policyv1.PodDisruptionBudgetSpec{
		MaxUnavailable: &intstr.IntOrString{
			Type:   intstr.Int,
			IntVal: maxUnavailable,
		},
		Selector: &metav1.LabelSelector{
			MatchLabels: map[string]string{
				"app": resourceName,
			},
		},
	}

	return pdb, nil
}

func PtrFrom[T any](v T) *T {
	return &v
}

func isControllerAvailable(obj client.Object, objKind string) (bool, error) {
	switch objKind {
	case "Deployment":
		deployment, ok := obj.(*appsv1.Deployment)
		if !ok {
			return false, fmt.Errorf(
				"Failed to process deployment %s/%s", obj.GetNamespace(), obj.GetName())
		}

		if deployment.Spec.Replicas == nil {
			return false, nil
		}

		if deployment.Status.UpdatedReplicas != *deployment.Spec.Replicas {
			return false, nil
		}

		for _, condition := range deployment.Status.Conditions {
			if condition.Type == appsv1.DeploymentAvailable && condition.Status == v1.ConditionTrue {
				return true, nil
			}
		}
	case "DaemonSet":
		daemonSet, ok := obj.(*appsv1.DaemonSet)
		if !ok {
			return false, fmt.Errorf(
				"failed to process daemonSet %s/%s", obj.GetNamespace(), obj.GetName())
		}

		return daemonSet.Status.DesiredNumberScheduled == daemonSet.Status.NumberAvailable, nil
	}

	return false, nil
}

func AddK8sClientConfigToArgs(k8sClientConfig *kaiv1common.K8sClientConfig, args []string) []string {
	if k8sClientConfig != nil {
		if k8sClientConfig.QPS != nil {
			args = append(args, "--qps", strconv.Itoa(*k8sClientConfig.QPS))
		}
		if k8sClientConfig.Burst != nil {
			args = append(args, "--burst", strconv.Itoa(*k8sClientConfig.Burst))
		}
	}

	return args
}

func AddControllerRuntimeJSONLogArg(jsonLog *bool, args []string) []string {
	if jsonLog != nil && *jsonLog {
		args = append(args, "--zap-devel=false")
	}

	return args
}

func AddSchedulerJSONLogArg(jsonLog *bool, args []string) []string {
	if jsonLog != nil && *jsonLog {
		args = append(args, "--log-json")
	}

	return args
}

func CheckCRDsAvailable(ctx context.Context, client client.Reader, crdNames ...string) (bool, error) {
	for _, name := range crdNames {
		crd := &metav1.PartialObjectMetadata{
			TypeMeta: metav1.TypeMeta{
				Kind:       "CustomResourceDefinition",
				APIVersion: "apiextensions.k8s.io/v1",
			},
		}
		err := client.Get(ctx, types.NamespacedName{Name: name}, crd)
		if err != nil {
			if errors.IsNotFound(err) {
				return false, nil
			}
			return false, fmt.Errorf("failed to check CRD %s: %w", name, err)
		}
	}
	return true, nil
}

func CheckPrometheusCRDsAvailable(ctx context.Context, client client.Reader, targetCRDs ...string) (bool, error) {
	var names []string
	for _, targetCRD := range targetCRDs {
		switch targetCRD {
		case "prometheus":
			names = append(names, "prometheuses.monitoring.coreos.com")
		case "serviceMonitor":
			names = append(names, "servicemonitors.monitoring.coreos.com")
		default:
			names = append(names, targetCRD)
		}
	}
	return CheckCRDsAvailable(ctx, client, names...)
}

func MergeAffinities(localAffinity *v1.Affinity,
	globalAffinity *v1.Affinity,
	podAntiAffinityLabel map[string]string,
	requireDefaultPodAntiAffinityTerm bool) *v1.Affinity {
	// Unset affinities are merged as empty ones so the default podAntiAffinity term is still added.
	if localAffinity == nil {
		localAffinity = &v1.Affinity{}
	}

	if globalAffinity == nil {
		globalAffinity = &v1.Affinity{}
	}

	affinity := &v1.Affinity{}

	// If NodeAffinity is defined in localAffinity, use it; otherwise use from globalAffinity
	if localAffinity.NodeAffinity != nil {
		affinity.NodeAffinity = localAffinity.NodeAffinity
	} else if globalAffinity.NodeAffinity != nil {
		affinity.NodeAffinity = globalAffinity.NodeAffinity
	}

	// If PodAffinity is defined in localAffinity, use it; otherwise use from globalAffinity
	if localAffinity.PodAffinity != nil {
		affinity.PodAffinity = localAffinity.PodAffinity
	} else if globalAffinity.PodAffinity != nil {
		affinity.PodAffinity = globalAffinity.PodAffinity
	}

	podAntiAffinity := &v1.PodAntiAffinity{}

	if localAffinity.PodAntiAffinity != nil {
		podAntiAffinity = localAffinity.PodAntiAffinity
	} else if globalAffinity.PodAntiAffinity != nil {
		podAntiAffinity = globalAffinity.PodAntiAffinity
	} else if len(podAntiAffinityLabel) > 0 {
		podAffinityTerm := v1.PodAffinityTerm{
			LabelSelector: &metav1.LabelSelector{
				MatchLabels: podAntiAffinityLabel,
			},
			TopologyKey: "kubernetes.io/hostname",
		}

		podAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution = append(
			podAntiAffinity.PreferredDuringSchedulingIgnoredDuringExecution,
			v1.WeightedPodAffinityTerm{
				Weight:          100,
				PodAffinityTerm: podAffinityTerm,
			},
		)

		if requireDefaultPodAntiAffinityTerm {
			podAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution = append(
				podAntiAffinity.RequiredDuringSchedulingIgnoredDuringExecution,
				podAffinityTerm,
			)
		}
	}

	affinity.PodAntiAffinity = podAntiAffinity

	return affinity
}
