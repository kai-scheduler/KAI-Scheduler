// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"net"
	"time"

	"google.golang.org/grpc"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"
	"k8s.io/client-go/rest"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/kai-scheduler/KAI-scheduler/pkg/common/bindings"
	featuregates "github.com/kai-scheduler/KAI-scheduler/pkg/common/feature_gates"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	schedulingv1alpha2 "github.com/kai-scheduler/api/scheduling/v1alpha2"
	draversionawareclient "github.com/kai-scheduler/api/utilities/resources/dra_version_aware_client"

	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/binding/resourcereservation"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/controllers"
	bindermetrics "github.com/kai-scheduler/KAI-scheduler/pkg/binder/metrics"
	"github.com/kai-scheduler/KAI-scheduler/pkg/binder/plugins"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(schedulingv1alpha2.AddToScheme(scheme))
	utilruntime.Must(kaiv1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

type App struct {
	Bindings         *bindings.Server
	ServeBindings    func(context.Context, *bindings.Server) error
	K8sInterface     kubernetes.Interface
	Client           client.WithWatch
	InformerFactory  informers.SharedInformerFactory
	Options          *Options
	manager          manager.Manager
	rrs              resourcereservation.Interface
	reconcilerParams *controllers.ReconcilerParams
	plugins          *plugins.BinderPlugins
}

func New(options *Options, config *rest.Config) (*App, error) {
	config.QPS = float32(options.QPS)
	config.Burst = options.Burst

	bindermetrics.InitMetrics(options.MetricsNamespace)

	mgr, err := ctrl.NewManager(config, ctrl.Options{
		Scheme: scheme,
		Metrics: server.Options{
			BindAddress: options.MetricsAddr,
		},
		HealthProbeBindAddress: options.ProbeAddr,
		LeaderElection:         options.EnableLeaderElection,
		LeaderElectionID:       "2ad35f9c.kai.scheduler",
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		// LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		return nil, err
	}

	if err := resourcereservation.RegisterPodIndexes(context.Background(), mgr.GetFieldIndexer()); err != nil {
		return nil, err
	}

	clientWithWatch, err := client.NewWithWatch(mgr.GetConfig(), client.Options{
		Scheme: scheme,
		Cache: &client.CacheOptions{
			Reader: mgr.GetCache(),
		},
	})
	if err != nil {
		setupLog.Error(err, "unable to create client with watch")
		return nil, err
	}

	kubeClient := draversionawareclient.NewDRAAwareClient(kubernetes.NewForConfigOrDie(config))
	informerFactory := informers.NewSharedInformerFactory(kubeClient, 0)

	if err := featuregates.SetDRAFeatureGate(kubeClient.Discovery()); err != nil {
		setupLog.Error(err, "unable to determine dynamic resource allocation availability")
		return nil, err
	}

	rrs := resourcereservation.NewService(options.FakeGPUNodes, clientWithWatch, options.ResourceReservationPodImage,
		time.Duration(options.ResourceReservationAllocationTimeout)*time.Second,
		options.ResourceReservationNamespace, options.ResourceReservationServiceAccount,
		options.ResourceReservationAppLabel, options.ScalingPodNamespace, options.RuntimeClassName,
		options.ResourceReservationPodResources.Value,
		options.ResourceReservationPodSecurityContext.Value,
		options.ResourceReservationContainerSecurityContext.Value,
		options.FIPSOnly)

	shards := &kaiv1.SchedulingShardList{}
	if err := mgr.GetAPIReader().List(context.Background(), shards); err != nil {
		return nil, err
	}
	var partitions []string
	for _, shard := range shards.Items {
		shard.Spec.SetDefaultsWhereNeeded()
		for _, action := range shard.Spec.Actions {
			if action.Enabled == nil || *action.Enabled {
				partitions = append(partitions, shard.Spec.PartitionLabelValue)
				break
			}
		}
	}
	server := bindings.NewServer(partitions...)
	rrs.UseBindings(server)
	reconcilerParams := &controllers.ReconcilerParams{
		MaxConcurrentReconciles:     options.MaxConcurrentReconciles,
		RateLimiterBaseDelaySeconds: options.RateLimiterBaseDelaySeconds,
		RateLimiterMaxDelaySeconds:  options.RateLimiterMaxDelaySeconds,
	}

	app := &App{
		Bindings: server,
		ServeBindings: func(ctx context.Context, server *bindings.Server) error {
			creds, err := bindings.Credentials(options.BindingCertDir, true)
			if err != nil {
				return err
			}
			l, err := net.Listen("tcp", options.BindingAddress)
			if err != nil {
				return err
			}
			return server.Serve(ctx, l, grpc.Creds(creds))
		},
		K8sInterface:     kubeClient,
		Client:           clientWithWatch,
		InformerFactory:  informerFactory,
		Options:          options,
		manager:          mgr,
		rrs:              rrs,
		reconcilerParams: reconcilerParams,
	}
	return app, nil
}

func (app *App) RegisterPlugins(plugins *plugins.BinderPlugins) {
	app.plugins = plugins
}

// +kubebuilder:rbac:groups=kai.scheduler,resources=schedulingshards,verbs=list
// +kubebuilder:rbac:groups=core,resources=configmaps,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete

func (app *App) Run(ctx context.Context) error {
	var err error
	if err = (&controllers.PodReconciler{
		Client:              app.manager.GetClient(),
		Scheme:              app.manager.GetScheme(),
		ResourceReservation: app.rrs,
		SchedulerName:       app.Options.SchedulerName,
	}).SetupWithManager(app.manager, app.reconcilerParams); err != nil {
		setupLog.Error(err, "unable to create controller", "controller", "Pod")
		return err
	}

	binder := binding.NewBinder(app.Client, app.manager.GetAPIReader(), app.rrs, app.plugins)

	app.InformerFactory.Start(ctx.Done())
	app.InformerFactory.WaitForCacheSync(ctx.Done())

	reconciler := controllers.NewBindRequestReconciler(
		app.manager.GetClient(), app.manager.GetScheme(), app.manager.GetEventRecorderFor("binder"), app.reconcilerParams,
		binder, app.rrs)
	// Only the elected manager serves requests. Its workers belong to the
	// manager lifetime, never to a scheduler connection.
	if err = app.manager.Add(manager.RunnableFunc(func(ctx context.Context) error {
		return app.ServeBindings(ctx, app.Bindings)
	})); err != nil {
		return err
	}
	if err = app.manager.Add(manager.RunnableFunc(func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return nil
		case <-app.Bindings.Restored():
		}
		if !app.manager.GetCache().WaitForCacheSync(ctx) {
			return nil
		}
		if err := app.rrs.Sync(ctx); err != nil && ctx.Err() == nil {
			return err
		}
		go app.Bindings.RunCleanup(ctx, app.rrs.SyncForGpuGroup)
		process := reconciler.Process(app.manager.GetAPIReader(), app.Options.SchedulerName)
		for i := 1; i < app.reconcilerParams.MaxConcurrentReconciles; i++ {
			go app.Bindings.Run(ctx, process)
		}
		app.Bindings.Run(ctx, process)
		return nil
	})); err != nil {
		return err
	}
	// +kubebuilder:scaffold:builder

	setupLog.Info("starting manager")
	if err = app.manager.Start(ctx); err != nil {
		setupLog.Error(err, "problem running manager")
		return err
	}
	return nil
}
