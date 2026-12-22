package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/KishanR-dev/temporal-release-orchestrator/internal/domain"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/metrics"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/policy"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/workflow"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.temporal.io/sdk/client"
)

const TaskQueue = "release-orchestrator-queue"

// ErrReleaseNotFound indicates a requested workflow ID does not exist.
var ErrReleaseNotFound = errors.New("release workflow not found")

// WorkflowOrchestrator abstracts Temporal workflow operations for testability.
type WorkflowOrchestrator interface {
	StartRelease(ctx context.Context, req domain.ReleaseRequest) (*domain.ReleaseState, error)
	GetRelease(ctx context.Context, workflowID string) (*domain.ReleaseState, error)
	ListReleases(ctx context.Context) ([]*domain.ReleaseState, error)
	SignalApproval(ctx context.Context, workflowID string, sig domain.ApprovalSignal) error
	SignalCancel(ctx context.Context, workflowID string, sig domain.CancelSignal) error
}

// TemporalOrchestrator implements WorkflowOrchestrator backed by a live Temporal client.
type TemporalOrchestrator struct {
	Client  client.Client
	Metrics *metrics.Collector

	mu        sync.RWMutex
	workflows map[string]*domain.ReleaseState
}

// NewTemporalOrchestrator constructs a TemporalOrchestrator.
func NewTemporalOrchestrator(c client.Client, m *metrics.Collector) *TemporalOrchestrator {
	return &TemporalOrchestrator{
		Client:    c,
		Metrics:   m,
		workflows: make(map[string]*domain.ReleaseState),
	}
}

func (o *TemporalOrchestrator) StartRelease(ctx context.Context, req domain.ReleaseRequest) (*domain.ReleaseState, error) {
	workflowID := fmt.Sprintf("release-%s-%s-%s", req.ServiceName, req.Version, uuid.NewString()[:8])
	opts := client.StartWorkflowOptions{
		ID:        workflowID,
		TaskQueue: TaskQueue,
	}

	run, err := o.Client.ExecuteWorkflow(ctx, opts, workflow.ReleasePipelineWorkflow, req)
	if err != nil {
		return nil, err
	}

	if o.Metrics != nil {
		o.Metrics.WorkflowsStarted.WithLabelValues(req.ServiceName).Inc()
	}

	now := time.Now().UTC()
	state := &domain.ReleaseState{
		WorkflowID:   run.GetID(),
		RunID:        run.GetRunID(),
		Request:      req,
		CurrentStage: domain.StageBuild,
		Status:       domain.StatusRunning,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	o.mu.Lock()
	o.workflows[run.GetID()] = state
	o.mu.Unlock()

	return state, nil
}

func (o *TemporalOrchestrator) GetRelease(ctx context.Context, workflowID string) (*domain.ReleaseState, error) {
	o.mu.RLock()
	cached, exists := o.workflows[workflowID]
	o.mu.RUnlock()

	resp, err := o.Client.QueryWorkflow(ctx, workflowID, "", workflow.QueryReleaseState)
	if err == nil {
		var queried domain.ReleaseState
		if decErr := resp.Get(&queried); decErr == nil {
			o.mu.Lock()
			o.workflows[workflowID] = &queried
			o.mu.Unlock()
			return &queried, nil
		}
	}

	if exists {
		return cached, nil
	}
	return nil, ErrReleaseNotFound
}

func (o *TemporalOrchestrator) ListReleases(ctx context.Context) ([]*domain.ReleaseState, error) {
	o.mu.RLock()
	ids := make([]string, 0, len(o.workflows))
	for id := range o.workflows {
		ids = append(ids, id)
	}
	o.mu.RUnlock()

	out := make([]*domain.ReleaseState, 0, len(ids))
	for _, id := range ids {
		st, err := o.GetRelease(ctx, id)
		if err == nil {
			out = append(out, st)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (o *TemporalOrchestrator) SignalApproval(ctx context.Context, workflowID string, sig domain.ApprovalSignal) error {
	return o.Client.SignalWorkflow(ctx, workflowID, "", workflow.SignalManualApproval, sig)
}

func (o *TemporalOrchestrator) SignalCancel(ctx context.Context, workflowID string, sig domain.CancelSignal) error {
	return o.Client.SignalWorkflow(ctx, workflowID, "", workflow.SignalCancelRelease, sig)
}

// Server exposes REST, health, and Prometheus metrics endpoints.
type Server struct {
	Orchestrator WorkflowOrchestrator
	Audit        *policy.AuditStore
	Metrics      *metrics.Collector
}

// Handler returns the configured HTTP handler with CORS and routing.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.Handle("GET /metrics", promhttp.HandlerFor(s.Metrics.Registry, promhttp.HandlerOpts{}))

	mux.HandleFunc("POST /api/v1/releases", s.handleCreateRelease)
	mux.HandleFunc("GET /api/v1/releases", s.handleListReleases)
	mux.HandleFunc("GET /api/v1/releases/{id}", s.handleGetRelease)
	mux.HandleFunc("POST /api/v1/releases/{id}/approve", s.handleApproveRelease)
	mux.HandleFunc("POST /api/v1/releases/{id}/cancel", s.handleCancelRelease)

	mux.HandleFunc("GET /api/v1/audit", s.handleListAudit)
	mux.HandleFunc("GET /api/v1/audit/verify", s.handleVerifyAudit)

	return withCORS(mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) handleCreateRelease(w http.ResponseWriter, r *http.Request) {
	var req domain.ReleaseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if strings.TrimSpace(req.ServiceName) == "" || strings.TrimSpace(req.Version) == "" ||
		strings.TrimSpace(req.CommitSHA) == "" || strings.TrimSpace(req.RequestedBy) == "" {
		writeError(w, http.StatusBadRequest, "service_name, version, commit_sha, and requested_by are required")
		return
	}
	if strings.TrimSpace(req.Environment) == "" {
		req.Environment = "production"
	}

	state, err := s.Orchestrator.StartRelease(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, state)
}

func (s *Server) handleListReleases(w http.ResponseWriter, r *http.Request) {
	releases, err := s.Orchestrator.ListReleases(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"releases": releases})
}

func (s *Server) handleGetRelease(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	state, err := s.Orchestrator.GetRelease(r.Context(), id)
	if err != nil {
		if errors.Is(err, ErrReleaseNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) handleApproveRelease(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var sig domain.ApprovalSignal
	if err := json.NewDecoder(r.Body).Decode(&sig); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if strings.TrimSpace(sig.Approver) == "" {
		writeError(w, http.StatusBadRequest, "approver is required")
		return
	}
	sig.Timestamp = time.Now().UTC()

	if err := s.Orchestrator.SignalApproval(r.Context(), id, sig); err != nil {
		if errors.Is(err, ErrReleaseNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if errors.Is(err, policy.ErrPolicyViolation) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "signal_sent"})
}

func (s *Server) handleCancelRelease(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var sig domain.CancelSignal
	if err := json.NewDecoder(r.Body).Decode(&sig); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if strings.TrimSpace(sig.CanceledBy) == "" {
		sig.CanceledBy = "operator"
	}

	if err := s.Orchestrator.SignalCancel(r.Context(), id, sig); err != nil {
		if errors.Is(err, ErrReleaseNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancel_sent"})
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request) {
	wfID := strings.TrimSpace(r.URL.Query().Get("workflow_id"))
	var events []policy.AuditEvent
	if wfID != "" {
		events = s.Audit.ListByWorkflow(wfID)
	} else {
		events = s.Audit.ListAll()
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) handleVerifyAudit(w http.ResponseWriter, _ *http.Request) {
	valid, err := s.Audit.VerifyChain()
	resp := map[string]any{
		"valid":       valid,
		"event_count": len(s.Audit.ListAll()),
	}
	if err != nil {
		resp["error"] = err.Error()
		writeJSON(w, http.StatusConflict, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
