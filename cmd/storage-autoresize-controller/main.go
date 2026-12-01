package main

import (
	"flag"
	"github.com/sealos-apps/storage-autoresize-controller/internal/config"
	"github.com/sealos-apps/storage-autoresize-controller/internal/controller"
	"github.com/sealos-apps/storage-autoresize-controller/internal/metrics"
	"github.com/sealos-apps/storage-autoresize-controller/internal/policy"
	core "k8s.io/api/core/v1"
	storage "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"os"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func main() {
	path := flag.String("config", "/etc/storage-autoresize/config.json", "runtime configuration path")
	flag.Parse()
	ctrl.SetLogger(zap.New(zap.UseDevMode(false)))
	if e := run(*path); e != nil {
		ctrl.Log.Error(e, "controller stopped")
		os.Exit(1)
	}
}
func run(path string) error {
	c, e := config.Load(path)
	if e != nil {
		return e
	}
	scheme := runtime.NewScheme()
	if e = core.AddToScheme(scheme); e != nil {
		return e
	}
	if e = storage.AddToScheme(scheme); e != nil {
		return e
	}
	opts := ctrl.Options{Scheme: scheme, LeaderElection: true, LeaderElectionID: c.LeaderID, LeaderElectionNamespace: c.LeaderNamespace, LeaderElectionResourceLock: "leases", LeaderElectionReleaseOnCancel: true, HealthProbeBindAddress: ":8081", Metrics: metricsserver.Options{BindAddress: ":8080"}}
	if len(c.Namespaces) > 0 {
		opts.Cache.DefaultNamespaces = map[string]cache.Config{}
		for _, ns := range c.Namespaces {
			opts.Cache.DefaultNamespaces[ns] = cache.Config{}
		}
	}
	kubeConfig := ctrl.GetConfigOrDie()
	m, e := ctrl.NewManager(kubeConfig, opts)
	if e != nil {
		return e
	}
	maxBytes := int64(0)
	if c.MaxVolumeSize != "" {
		maxBytes, _ = policy.Bytes(c.MaxVolumeSize)
	}
	var volumes controller.VolumeReader
	if c.Source() == "kubelet" {
		native, e := metrics.NewKubeletClient(kubeConfig, c.KubeletCAFile, config.Duration(c.HTTPTimeout))
		if e != nil {
			return e
		}
		volumes = &metrics.NativeProvider{Reader: m.GetAPIReader(), Client: native, TTL: config.Duration(c.Interval), MaxAge: config.Duration(c.MaxMetricAge), MaxSkew: config.Duration(c.MaxSampleSkew)}
	} else {
		h, e := c.HTTPClient()
		if e != nil {
			return e
		}
		volumes = &metrics.Provider{Client: &metrics.Client{URL: c.MetricsURL, Selector: c.MetricsSelector, HTTP: h, MaxAge: config.Duration(c.MaxMetricAge), MaxSkew: config.Duration(c.MaxSampleSkew)}, TTL: config.Duration(c.Interval)}
	}
	r := &controller.Reconciler{Client: m.GetClient(), Reader: m.GetAPIReader(), Events: m.GetEventRecorderFor("storage-autoresize-controller"), Namespaces: c.Namespaces, MaxBytes: maxBytes, Interval: config.Duration(c.Interval), IdentityWindow: config.Duration(c.IdentityWindow), Volumes: volumes}
	if e = r.SetupWithManager(m); e != nil {
		return e
	}
	if e = m.AddHealthzCheck("healthz", healthz.Ping); e != nil {
		return e
	}
	if e = m.AddReadyzCheck("readyz", healthz.Ping); e != nil {
		return e
	}
	return m.Start(ctrl.SetupSignalHandler())
}
