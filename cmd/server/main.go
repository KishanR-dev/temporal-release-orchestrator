package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/KishanR-dev/temporal-release-orchestrator/internal/api"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/metrics"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/policy"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/workflow"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	mode := envOrDefault("ORCHESTRATOR_MODE", "temporal")
	temporalAddr := envOrDefault("TEMPORAL_ADDRESS", "localhost:7233")
	httpAddr := envOrDefault("HTTP_ADDR", ":8080")

	auditStore := policy.NewAuditStore()
	collector := metrics.NewCollector()

	var orchestrator api.WorkflowOrchestrator
	if mode == "memory" {
		logger.Info("starting in standalone in-memory orchestrator mode")
		orchestrator = api.NewLocalOrchestrator(auditStore, collector)
	} else {
		var c client.Client
		var err error
		for attempt := 1; attempt <= 15; attempt++ {
			c, err = client.Dial(client.Options{
				HostPort: temporalAddr,
			})
			if err == nil {
				break
			}
			logger.Warn("waiting for Temporal server", "address", temporalAddr, "attempt", attempt, "error", err)
			time.Sleep(time.Second)
		}
		if err != nil {
			logger.Error("failed to dial Temporal server", "address", temporalAddr, "error", err)
			os.Exit(1)
		}
		defer c.Close()

		activities := workflow.NewActivities(auditStore, collector)
		w := worker.New(c, api.TaskQueue, worker.Options{})
		w.RegisterWorkflow(workflow.ReleasePipelineWorkflow)
		w.RegisterActivity(activities)

		if err := w.Start(); err != nil {
			logger.Error("failed to start Temporal worker", "error", err)
			os.Exit(1)
		}
		defer w.Stop()
		orchestrator = api.NewTemporalOrchestrator(c, collector)
	}

	srv := &api.Server{
		Orchestrator: orchestrator,
		Audit:        auditStore,
		Metrics:      collector,
	}

	httpServer := &http.Server{
		Addr:              httpAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("HTTP API & Prometheus metrics server listening", "addr", httpAddr, "temporal", temporalAddr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("HTTP server error", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	logger.Info("shutting down gracefully")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
