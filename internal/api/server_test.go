package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/KishanR-dev/temporal-release-orchestrator/internal/domain"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/metrics"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/policy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockOrchestrator struct {
	releases map[string]*domain.ReleaseState
	approved []string
	canceled []string
}

func newMockOrchestrator() *mockOrchestrator {
	return &mockOrchestrator{
		releases: make(map[string]*domain.ReleaseState),
	}
}

func (m *mockOrchestrator) StartRelease(_ context.Context, req domain.ReleaseRequest) (*domain.ReleaseState, error) {
	st := &domain.ReleaseState{
		WorkflowID:   "wf-test-1",
		RunID:        "run-1",
		Request:      req,
		CurrentStage: domain.StageBuild,
		Status:       domain.StatusRunning,
		CreatedAt:    time.Now().UTC(),
		UpdatedAt:    time.Now().UTC(),
	}
	m.releases[st.WorkflowID] = st
	return st, nil
}

func (m *mockOrchestrator) GetRelease(_ context.Context, id string) (*domain.ReleaseState, error) {
	st, ok := m.releases[id]
	if !ok {
		return nil, ErrReleaseNotFound
	}
	return st, nil
}

func (m *mockOrchestrator) ListReleases(_ context.Context) ([]*domain.ReleaseState, error) {
	out := make([]*domain.ReleaseState, 0, len(m.releases))
	for _, st := range m.releases {
		out = append(out, st)
	}
	return out, nil
}

func (m *mockOrchestrator) SignalApproval(_ context.Context, id string, _ domain.ApprovalSignal) error {
	if _, ok := m.releases[id]; !ok {
		return ErrReleaseNotFound
	}
	m.approved = append(m.approved, id)
	return nil
}

func (m *mockOrchestrator) SignalCancel(_ context.Context, id string, _ domain.CancelSignal) error {
	if _, ok := m.releases[id]; !ok {
		return ErrReleaseNotFound
	}
	m.canceled = append(m.canceled, id)
	return nil
}

func setupTestServer() (*Server, *mockOrchestrator) {
	mock := newMockOrchestrator()
	audit := policy.NewAuditStore()
	collector := metrics.NewCollector()
	collector.WorkflowsStarted.WithLabelValues("demo-svc").Inc()
	return &Server{
		Orchestrator: mock,
		Audit:        audit,
		Metrics:      collector,
	}, mock
}

func TestHealthAndMetricsEndpoints(t *testing.T) {
	srv, _ := setupTestServer()
	h := srv.Handler()

	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code, "path %s", path)
		if path == "/metrics" {
			assert.Contains(t, rec.Body.String(), "release_workflows_started_total")
		}
	}
}

func TestReleaseLifecycleEndpoints(t *testing.T) {
	srv, mock := setupTestServer()
	srv.Audit.Record("wf-test-1", "kishan", "build", "CC8.1", "PASSED", "ok")
	h := srv.Handler()

	// Create release validation error
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/releases", bytes.NewBufferString(`{"service_name":""}`))
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	assert.Equal(t, http.StatusBadRequest, badRec.Code)

	// Create release success
	body := `{"service_name":"sensor-api","version":"v1.0.0","commit_sha":"abcdef1","requested_by":"kishan"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/releases", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusAccepted, rec.Code)

	// Get release
	getReq := httptest.NewRequest(http.MethodGet, "/api/v1/releases/wf-test-1", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	assert.Equal(t, http.StatusOK, getRec.Code)

	// Get missing release -> 404
	missReq := httptest.NewRequest(http.MethodGet, "/api/v1/releases/wf-missing", nil)
	missRec := httptest.NewRecorder()
	h.ServeHTTP(missRec, missReq)
	assert.Equal(t, http.StatusNotFound, missRec.Code)

	// Approve release
	appReq := httptest.NewRequest(http.MethodPost, "/api/v1/releases/wf-test-1/approve", bytes.NewBufferString(`{"approved":true,"approver":"peer"}`))
	appRec := httptest.NewRecorder()
	h.ServeHTTP(appRec, appReq)
	assert.Equal(t, http.StatusOK, appRec.Code)
	assert.Equal(t, []string{"wf-test-1"}, mock.approved)

	// Cancel release
	canReq := httptest.NewRequest(http.MethodPost, "/api/v1/releases/wf-test-1/cancel", bytes.NewBufferString(`{"reason":"abort","canceled_by":"ops"}`))
	canRec := httptest.NewRecorder()
	h.ServeHTTP(canRec, canReq)
	assert.Equal(t, http.StatusOK, canRec.Code)
	assert.Equal(t, []string{"wf-test-1"}, mock.canceled)

	// Audit list & verify
	audReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit?workflow_id=wf-test-1", nil)
	audRec := httptest.NewRecorder()
	h.ServeHTTP(audRec, audReq)
	assert.Equal(t, http.StatusOK, audRec.Code)

	verReq := httptest.NewRequest(http.MethodGet, "/api/v1/audit/verify", nil)
	verRec := httptest.NewRecorder()
	h.ServeHTTP(verRec, verReq)
	assert.Equal(t, http.StatusOK, verRec.Code)
	var verBody map[string]any
	require.NoError(t, json.Unmarshal(verRec.Body.Bytes(), &verBody))
	assert.Equal(t, true, verBody["valid"])
}
