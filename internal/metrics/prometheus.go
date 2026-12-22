package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Collector holds Prometheus metrics for release workflows, stages, retries, and SOC2 gates.
type Collector struct {
	Registry           *prometheus.Registry
	WorkflowsStarted   *prometheus.CounterVec
	WorkflowsCompleted *prometheus.CounterVec
	WorkflowDuration   *prometheus.HistogramVec
	StageDuration      *prometheus.HistogramVec
	ActivityRetries    *prometheus.CounterVec
	SOC2Evaluations    *prometheus.CounterVec
	RollbacksTotal     *prometheus.CounterVec
}

// NewCollector creates and registers all Prometheus metrics on a dedicated registry.
func NewCollector() *Collector {
	reg := prometheus.NewRegistry()

	c := &Collector{
		Registry: reg,
		WorkflowsStarted: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "release_workflows_started_total",
				Help: "Total number of Temporal release workflows started.",
			},
			[]string{"service"},
		),
		WorkflowsCompleted: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "release_workflows_completed_total",
				Help: "Total number of Temporal release workflows completed by outcome.",
			},
			[]string{"service", "outcome"},
		),
		WorkflowDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "release_workflow_duration_seconds",
				Help:    "End-to-end duration of release workflows in seconds.",
				Buckets: prometheus.DefBuckets,
			},
			[]string{"service", "outcome"},
		),
		StageDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "release_stage_duration_seconds",
				Help:    "Duration of individual pipeline stages in seconds.",
				Buckets: prometheus.DefBuckets,
			},
			[]string{"stage", "outcome"},
		),
		ActivityRetries: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "release_activity_retries_total",
				Help: "Total number of Temporal activity retry attempts.",
			},
			[]string{"activity"},
		),
		SOC2Evaluations: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "release_soc2_policy_evaluations_total",
				Help: "Total number of SOC2 compliance gate evaluations by outcome.",
			},
			[]string{"outcome"},
		),
		RollbacksTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "release_rollbacks_total",
				Help: "Total number of automated rollback compensations executed.",
			},
			[]string{"service", "reason"},
		),
	}

	reg.MustRegister(
		c.WorkflowsStarted,
		c.WorkflowsCompleted,
		c.WorkflowDuration,
		c.StageDuration,
		c.ActivityRetries,
		c.SOC2Evaluations,
		c.RollbacksTotal,
	)

	return c
}
