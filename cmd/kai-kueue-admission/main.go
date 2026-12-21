// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

// kai-kueue-admission is a Kueue admission check controller. It admits a workload when a KAI scheduling
// session, run in memory with the scheduler's own configuration, places the workload's projected pods.
// It accepts the scheduler's flags, so it can run with the same arguments and configuration file.
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/pflag"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	clientconfig "sigs.k8s.io/controller-runtime/pkg/client/config"

	"github.com/kai-scheduler/KAI-scheduler/cmd/scheduler/app"
	"github.com/kai-scheduler/KAI-scheduler/cmd/scheduler/app/options"
	"github.com/kai-scheduler/KAI-scheduler/pkg/kueueadmission/controller"
	"github.com/kai-scheduler/KAI-scheduler/pkg/kueueadmission/shadow"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/actions"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/conf_util"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/log"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/scheduler/plugins"
	kubeaischedulerver "github.com/kai-scheduler/api/client/clientset/versioned"
)

type admissionOptions struct {
	controllerName  string
	kueueAPIVersion string
	interval        time.Duration
	allowEvictions  bool
	preemptionDelay time.Duration
	committedTTL    time.Duration
	healthAddress   string
}

func (o *admissionOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.controllerName, "controller-name", "kai.scheduler/kueue-admission",
		"The AdmissionCheck spec.controllerName this controller serves")
	fs.StringVar(&o.kueueAPIVersion, "kueue-api-version", "v1beta2", "The Kueue API version to read and write")
	fs.DurationVar(&o.interval, "interval", 2*time.Second, "The period between admission passes")
	fs.BoolVar(&o.allowEvictions, "allow-evictions", true,
		"Admit workloads that fit only by evicting others, once their preemption delay has passed")
	fs.DurationVar(&o.preemptionDelay, "preemption-delay", 0,
		"How long a workload waits for free capacity before it may be admitted with evictions")
	fs.DurationVar(&o.committedTTL, "committed-ttl", 2*time.Minute,
		"How long an admitted workload without pods is still counted as about to start")
	fs.StringVar(&o.healthAddress, "health-address", ":8081", "The address to serve /healthz on")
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
	admission := &admissionOptions{}
	admission.addFlags(pflag.CommandLine)
	pflag.Parse()

	if err := log.InitLoggers(schedulerOptions.Verbosity, schedulerOptions.JSONLog); err != nil {
		return fmt.Errorf("initializing loggers: %w", err)
	}
	metrics.InitMetrics(schedulerOptions.MetricsNamespace)
	actions.InitDefaultActions()
	plugins.InitDefaultPlugins()
	setGlobalConfig(schedulerOptions)

	schedulerConfig, err := conf_util.ResolveConfigurationFromFile(schedulerOptions.SchedulerConf)
	if err != nil {
		return fmt.Errorf("resolving scheduler configuration: %w", err)
	}
	schedulerParams := app.BuildSchedulerParams(schedulerOptions)

	restConfig := clientconfig.GetConfigOrDie()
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
	dynamicClient, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return err
	}

	evaluator, err := shadow.New(shadow.Params{
		KubeClient:      kubeClient,
		KAIClient:       kaiClient,
		DiscoveryClient: discoveryClient,
		Config:          schedulerConfig,
		SchedulerParams: schedulerParams,
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go serveHealth(admission.healthAddress)
	evaluator.Run(ctx.Done())
	log.InfraLogger.Infof("Shadow scheduler cache synced, serving admission checks of %s", admission.controllerName)

	var preemptionDelay *metav1.Duration
	if admission.preemptionDelay > 0 {
		preemptionDelay = &metav1.Duration{Duration: admission.preemptionDelay}
	}
	controller.New(dynamicClient, kubeClient, evaluator, controller.Options{
		ControllerName:   admission.controllerName,
		KueueAPIVersion:  admission.kueueAPIVersion,
		Interval:         admission.interval,
		AllowEvictions:   admission.allowEvictions,
		PreemptionDelay:  preemptionDelay,
		CommittedTTL:     admission.committedTTL,
		QueueLabelKey:    schedulerOptions.QueueLabelKey,
		NodePoolLabelKey: schedulerOptions.NodePoolLabelKey,
	}).Run(ctx)
	return nil
}

// setGlobalConfig mirrors the scheduler's global configuration from its flags.
func setGlobalConfig(schedulerOptions *options.ServerOption) {
	config := conf.GetConfig()
	config.ResourceReservationAppLabelValue = schedulerOptions.ResourceReservationAppLabel
	config.CPUWorkerNodeLabelKey = schedulerOptions.CPUWorkerNodeLabelKey
	config.GPUWorkerNodeLabelKey = schedulerOptions.GPUWorkerNodeLabelKey
	config.MIGWorkerNodeLabelKey = schedulerOptions.MIGWorkerNodeLabelKey
}

func serveHealth(address string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	server := &http.Server{Addr: address, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := server.ListenAndServe(); err != nil {
		log.InfraLogger.Errorf("Health server stopped: %v", err)
	}
}
