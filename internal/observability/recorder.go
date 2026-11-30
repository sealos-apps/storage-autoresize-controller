// Package observability owns bounded controller operation and decision telemetry.
package observability

import (
	"context"
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"time"
)

var decisions = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "storage_autoresize_decisions_total", Help: "PVC decisions by bounded reason."}, []string{"reason"})
var operations = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "storage_autoresize_operation_seconds", Help: "Controller operation latency."}, []string{"operation", "result"})

func init() { metrics.Registry.MustRegister(decisions, operations) }
func Decision(ctx context.Context, namespace, name, reason string) {
	decisions.WithLabelValues(reason).Inc()
	log.FromContext(ctx).Info("PVC decision", "namespace", namespace, "pvc", name, "reason", reason)
}
func Operation(ctx context.Context, name string) func(error) {
	start := time.Now()
	return func(e error) {
		result := "success"
		if e != nil {
			result = "error"
		}
		operations.WithLabelValues(name, result).Observe(time.Since(start).Seconds())
		if e != nil {
			log.FromContext(ctx).Info("operation failed", "operation", name, "result", result)
		}
	}
}
