// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package app

import (
	corev1 "k8s.io/api/core/v1"
	utilfeature "k8s.io/apiserver/pkg/util/feature"

	"github.com/spf13/pflag"

	binderplugins "github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins"
	"github.com/kai-scheduler/KAI-scheduler/pkg/common/flags"
	"github.com/kai-scheduler/api/constants"
)

type Options struct {
	BindingAddress                              string
	BindingCertDir                              string
	SchedulerName                               string
	ResourceReservationNamespace                string
	ResourceReservationServiceAccount           string
	ResourceReservationPodImage                 string
	ResourceReservationAppLabel                 string
	ResourceReservationAllocationTimeout        int
	ResourceReservationPodResources             flags.JSONFlag[corev1.ResourceRequirements]
	ResourceReservationPodSecurityContext       flags.JSONFlag[corev1.PodSecurityContext]
	ResourceReservationContainerSecurityContext flags.JSONFlag[corev1.SecurityContext]
	ScalingPodNamespace                         string
	QPS                                         float64
	Burst                                       int
	MaxConcurrentReconciles                     int
	RateLimiterBaseDelaySeconds                 int
	RateLimiterMaxDelaySeconds                  int
	EnableLeaderElection                        bool
	MetricsAddr                                 string
	MetricsNamespace                            string
	ProbeAddr                                   string
	FakeGPUNodes                                bool
	Plugins                                     flags.JSONFlag[binderplugins.Config]
	RuntimeClassName                            string
	FIPSOnly                                    bool
}

func InitOptions(fs *pflag.FlagSet) *Options {
	options := &Options{}

	if fs == nil {
		fs = pflag.CommandLine
	}

	fs.StringVar(&options.BindingAddress, "binding-address", ":9443", "Binder gRPC listen address")
	fs.StringVar(&options.BindingCertDir, "binding-cert-dir", "/etc/kai/binding", "Directory containing the binding mTLS credentials")
	fs.StringVar(&options.SchedulerName,
		"scheduler-name", constants.DefaultSchedulerName,
		"The scheduler name the workloads are scheduled with")
	fs.StringVar(&options.ResourceReservationNamespace,
		"resource-reservation-namespace", constants.DefaultResourceReservationName,
		"Namespace for resource reservation pods")
	fs.StringVar(&options.ResourceReservationServiceAccount,
		"resource-reservation-service-account", constants.DefaultResourceReservationName,
		"Service account name for resource reservation pods")
	fs.StringVar(&options.ResourceReservationPodImage,
		"resource-reservation-pod-image", "registry/local/kai-scheduler/resource-reservation",
		"Container image for the resource reservation pod")
	fs.StringVar(&options.ResourceReservationAppLabel,
		"resource-reservation-app-label", constants.DefaultResourceReservationName,
		"App label value of resource reservation pods")
	fs.IntVar(&options.ResourceReservationAllocationTimeout,
		"resource-reservation-allocation-timeout", 40,
		"Resource reservation allocation timeout in seconds")
	fs.Var(&options.ResourceReservationPodResources,
		"resource-reservation-pod-resources",
		"JSON-serialized ResourceRequirements for GPU reservation pods (optional)")
	fs.Var(&options.ResourceReservationPodSecurityContext,
		"resource-reservation-pod-security-context",
		"JSON-serialized PodSecurityContext for GPU reservation pods (optional)")
	fs.Var(&options.ResourceReservationContainerSecurityContext,
		"resource-reservation-container-security-context",
		"JSON-serialized SecurityContext for GPU reservation pod containers (optional)")
	fs.StringVar(&options.ScalingPodNamespace,
		"scale-adjust-namespace", constants.DefaultScaleAdjustName,
		"Scaling pods namespace")
	fs.Float64Var(&options.QPS,
		"qps", 50,
		"Queries per second to the K8s API server")
	fs.IntVar(&options.Burst,
		"burst", 300,
		"Burst to the K8s API server")
	fs.IntVar(&options.MaxConcurrentReconciles,
		"max-concurrent-reconciles", 10,
		"Max concurrent reconciles")
	fs.IntVar(&options.RateLimiterBaseDelaySeconds,
		"rate-limiter-base-delay", 1,
		"Base delay in seconds for the ExponentialFailureRateLimiter")
	fs.IntVar(&options.RateLimiterMaxDelaySeconds,
		"rate-limiter-max-delay", 60,
		"Max delay in seconds for the ExponentialFailureRateLimiter")
	fs.BoolVar(&options.EnableLeaderElection,
		"leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	fs.StringVar(&options.MetricsAddr,
		"metrics-bind-address", ":8080",
		"The address the metric endpoint binds to.")
	fs.StringVar(&options.MetricsNamespace,
		"metrics-namespace", constants.DefaultMetricsNamespace,
		"Metrics namespace.")
	fs.StringVar(&options.ProbeAddr,
		"health-probe-bind-address", ":8081",
		"The address the probe endpoint binds to.")
	fs.BoolVar(&options.FakeGPUNodes,
		"fake-gpu-nodes", false,
		"Enables running fractions on fake gpu nodes for testing")
	fs.Var(&options.Plugins,
		"plugins",
		"JSON-serialized binder plugin configuration keyed by plugin name")
	fs.StringVar(&options.RuntimeClassName,
		"runtime-class-name", "",
		"Runtime class for GPU reservation pods. Defaults to empty (no runtime class).")
	fs.BoolVar(&options.FIPSOnly,
		"fips-only", false,
		"Set GODEBUG=fips140=only on resource reservation pods")

	utilfeature.DefaultMutableFeatureGate.AddFlag(fs)

	return options
}
