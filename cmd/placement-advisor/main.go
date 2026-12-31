// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// placement-advisor answers whether KAI would schedule a hypothetical workload in this cluster now, by
// running a scheduling cycle in memory with the scheduler's own configuration. Frontends connect it to
// dispatchers. It accepts the scheduler's flags, so it can run with the same arguments and configuration file.
package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/spf13/pflag"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/kai-scheduler/KAI-scheduler/cmd/scheduler/app"
	"github.com/kai-scheduler/KAI-scheduler/cmd/scheduler/app/options"
	"github.com/kai-scheduler/KAI-scheduler/pkg/placementadvisor/core"
	"github.com/kai-scheduler/KAI-scheduler/pkg/placementadvisor/frontends/kueue"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins"
	kubeaischedulerver "github.com/kai-scheduler/api/client/clientset/versioned"
)

const leaderElectionID = "kai-placement-advisor"

type advisorOptions struct {
	frontends     []string
	healthAddress string
	kueue         kueueOptions
}

type kueueOptions struct {
	controllerName  string
	apiVersion      string
	period          time.Duration
	allowEvictions  bool
	preemptionDelay time.Duration
}

func (o *advisorOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringSliceVar(&o.frontends, "frontends", []string{"kueue"}, "The frontends to enable")
	fs.StringVar(&o.healthAddress, "health-address", ":8081", "The address to serve /healthz and /readyz on")

	fs.StringVar(&o.kueue.controllerName, "kueue-controller-name", "kai.scheduler/kueue-admission",
		"The AdmissionCheck spec.controllerName the Kueue frontend serves")
	fs.StringVar(&o.kueue.apiVersion, "kueue-api-version", "v1beta2", "The Kueue API version to read and write")
	fs.DurationVar(&o.kueue.period, "kueue-period", 5*time.Second, "How long a pending workload waits before it is evaluated again")
	fs.BoolVar(&o.kueue.allowEvictions, "kueue-allow-evictions", true,
		"Admit workloads that fit only by evicting others, once their preemption delay has passed")
	fs.DurationVar(&o.kueue.preemptionDelay, "kueue-preemption-delay", 0,
		"How long a workload waits for free capacity before it may be admitted with evictions")
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func run() error {
	schedulerOptions := options.NewServerOption()
	schedulerOptions.AddFlags(pflag.CommandLine)
	advisor := &advisorOptions{}
	advisor.addFlags(pflag.CommandLine)
	pflag.Parse()

	if err := log.InitLoggers(schedulerOptions.Verbosity, schedulerOptions.JSONLog); err != nil {
		return fmt.Errorf("initializing loggers: %w", err)
	}
	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))
	metrics.InitMetrics(schedulerOptions.MetricsNamespace)
	actions.InitDefaultActions()
	plugins.InitDefaultPlugins()
	setGlobalConfig(schedulerOptions)

	schedulerConfig, err := conf_util.ResolveConfigurationFromFile(schedulerOptions.SchedulerConf)
	if err != nil {
		return fmt.Errorf("resolving scheduler configuration: %w", err)
	}
	schedulerParams := app.BuildSchedulerParams(schedulerOptions)

	restConfig := ctrl.GetConfigOrDie()
	restConfig.QPS = float32(schedulerOptions.QPS)
	restConfig.Burst = schedulerOptions.Burst
	kubeClient, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return err
	}
	kaiClient, err := kubeaischedulerver.NewForConfig(restConfig)
	if err != nil {
		return err
	}
	discoveryClient, err := discovery.NewDiscoveryClientForConfig(restConfig)
	if err != nil {
		return err
	}

	engine, err := core.New(core.Params{
		KubeClient:      kubeClient,
		KAIClient:       kaiClient,
		DiscoveryClient: discoveryClient,
		Config:          schedulerConfig,
		SchedulerParams: schedulerParams,
	})
	if err != nil {
		return err
	}

	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		// Frontends read Kueue objects as unstructured, so those reads must also come from the cache.
		Client:                  client.Options{Cache: &client.CacheOptions{Unstructured: true}},
		Metrics:                 metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress:  advisor.healthAddress,
		LeaderElection:          schedulerOptions.EnableLeaderElection,
		LeaderElectionID:        leaderElectionID,
		LeaderElectionNamespace: schedulerOptions.Namspace,
	})
	if err != nil {
		return fmt.Errorf("creating manager: %w", err)
	}
	if err := mgr.Add(engine); err != nil {
		return err
	}
	if err := mgr.AddHealthzCheck("ping", healthz.Ping); err != nil {
		return err
	}
	if err := mgr.AddReadyzCheck("engine", func(*http.Request) error {
		if !engine.Synced() {
			return errors.New("the scheduler cache has not synced")
		}
		return nil
	}); err != nil {
		return err
	}

	for _, frontend := range enabledFrontends(advisor, schedulerOptions) {
		if err := frontend.Setup(mgr, engine); err != nil {
			return fmt.Errorf("setting up frontend %s: %w", frontend.Name(), err)
		}
		log.InfraLogger.Infof("Frontend %s enabled", frontend.Name())
	}
	return mgr.Start(ctrl.SetupSignalHandler())
}

func enabledFrontends(advisor *advisorOptions, schedulerOptions *options.ServerOption) []core.Frontend {
	var frontends []core.Frontend
	if slices.Contains(advisor.frontends, "kueue") {
		var preemptionDelay *metav1.Duration
		if advisor.kueue.preemptionDelay > 0 {
			preemptionDelay = &metav1.Duration{Duration: advisor.kueue.preemptionDelay}
		}
		frontends = append(frontends, kueue.New(kueue.Options{
			ControllerName:   advisor.kueue.controllerName,
			APIVersion:       advisor.kueue.apiVersion,
			Period:           advisor.kueue.period,
			AllowEvictions:   advisor.kueue.allowEvictions,
			PreemptionDelay:  preemptionDelay,
			SchedulerName:    schedulerOptions.SchedulerName,
			QueueLabelKey:    schedulerOptions.QueueLabelKey,
			NodePoolLabelKey: schedulerOptions.NodePoolLabelKey,
		}))
	}
	return frontends
}

// setGlobalConfig mirrors the scheduler's global configuration from its flags.
func setGlobalConfig(schedulerOptions *options.ServerOption) {
	config := conf.GetConfig()
	config.ResourceReservationAppLabelValue = schedulerOptions.ResourceReservationAppLabel
	config.CPUWorkerNodeLabelKey = schedulerOptions.CPUWorkerNodeLabelKey
	config.GPUWorkerNodeLabelKey = schedulerOptions.GPUWorkerNodeLabelKey
	config.MIGWorkerNodeLabelKey = schedulerOptions.MIGWorkerNodeLabelKey
}
