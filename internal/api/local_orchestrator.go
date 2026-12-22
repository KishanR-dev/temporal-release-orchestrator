package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/KishanR-dev/temporal-release-orchestrator/internal/domain"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/metrics"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/policy"
	"github.com/google/uuid"
)

// LocalOrchestrator executes the exact same release pipeline stages, SOC2 gates,
// audit logging, and Prometheus metrics in-memory when running without an external Temporal server.
type LocalOrchestrator struct {
	Audit   *policy.AuditStore
	Metrics *metrics.Collector

	mu       sync.RWMutex
	releases map[string]*domain.ReleaseState
}

// NewLocalOrchestrator creates an in-memory WorkflowOrchestrator for standalone demos.
func NewLocalOrchestrator(audit *policy.AuditStore, collector *metrics.Collector) *LocalOrchestrator {
	return &LocalOrchestrator{
		Audit:    audit,
		Metrics:  collector,
		releases: make(map[string]*domain.ReleaseState),
	}
}

func (l *LocalOrchestrator) StartRelease(_ context.Context, req domain.ReleaseRequest) (*domain.ReleaseState, error) {
	id := fmt.Sprintf("release-%s-%s-%s", req.ServiceName, req.Version, uuid.NewString()[:8])
	now := time.Now().UTC()

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s", req.ServiceName, req.Version, req.CommitSHA)))
	artifact := &domain.ArtifactMetadata{
		ImageRef:       fmt.Sprintf("ghcr.io/kishanr-dev/%s:%s", req.ServiceName, req.Version),
		Digest:         "sha256:" + hex.EncodeToString(sum[:]),
		SBOMAttached:   true,
		SignedByCosign: true,
		CriticalCVEs:   0,
		HighCVEs:       0,
		BuiltAt:        now,
	}
	if req.SimulateFailureStage == string(domain.StageSOC2PolicyCheck) {
		artifact.CriticalCVEs = 2
	}

	if l.Metrics != nil {
		l.Metrics.WorkflowsStarted.WithLabelValues(req.ServiceName).Inc()
	}

	state := &domain.ReleaseState{
		WorkflowID: id,
		RunID:      uuid.NewString(),
		Request:    req,
		Artifact:   artifact,
		CreatedAt:  now,
		UpdatedAt:  now,
		Stages: []domain.StageRecord{
			{Stage: domain.StageBuild, Status: domain.StatusSucceeded, StartedAt: &now, CompletedAt: &now, Attempt: 1, Message: fmt.Sprintf("Built %s", artifact.ImageRef)},
			{Stage: domain.StageSOC2PolicyCheck, Status: domain.StatusPending},
			{Stage: domain.StageStagingDeploy, Status: domain.StatusPending},
			{Stage: domain.StageManualApproval, Status: domain.StatusPending},
			{Stage: domain.StageProdRollout, Status: domain.StatusPending},
		},
	}

	if l.Audit != nil {
		l.Audit.Record(id, req.RequestedBy, "build_artifact", "CC8.1", "PASSED", fmt.Sprintf("Built %s", artifact.ImageRef))
	}

	eval := policy.EvaluateSOC2(req, *artifact)
	if !eval.Passed {
		if l.Metrics != nil {
			l.Metrics.SOC2Evaluations.WithLabelValues("failed").Inc()
		}
		state.Stages[1] = domain.StageRecord{Stage: domain.StageSOC2PolicyCheck, Status: domain.StatusFailed, StartedAt: &now, CompletedAt: &now, Attempt: 1, Message: eval.Summary}
		state.CurrentStage = domain.StageSOC2PolicyCheck
		state.Status = domain.StatusFailed
		state.ErrorMessage = eval.Summary
		if l.Audit != nil {
			l.Audit.Record(id, "policy-engine", "soc2_policy_check", "CC7.1", "FAILED", eval.Summary)
		}
		l.save(state)
		return state, nil
	}

	if l.Metrics != nil {
		l.Metrics.SOC2Evaluations.WithLabelValues("passed").Inc()
	}
	state.Stages[1] = domain.StageRecord{Stage: domain.StageSOC2PolicyCheck, Status: domain.StatusSucceeded, StartedAt: &now, CompletedAt: &now, Attempt: 1, Message: eval.Summary}
	state.Stages[2] = domain.StageRecord{Stage: domain.StageStagingDeploy, Status: domain.StatusSucceeded, StartedAt: &now, CompletedAt: &now, Attempt: 1, Message: "Staging deployment healthy"}
	if l.Audit != nil {
		l.Audit.Record(id, "policy-engine", "soc2_policy_check", "CC7.1", "PASSED", eval.Summary)
		l.Audit.Record(id, "deployer", "deploy_staging", "CC8.1", "PASSED", fmt.Sprintf("Deployed %s to staging", artifact.ImageRef))
	}

	if req.RequireApproval {
		state.CurrentStage = domain.StageManualApproval
		state.Status = domain.StatusWaitingApproval
		state.Stages[3] = domain.StageRecord{Stage: domain.StageManualApproval, Status: domain.StatusWaitingApproval, StartedAt: &now, Message: "Awaiting manual production approval signal"}
	} else {
		state.Stages[3] = domain.StageRecord{Stage: domain.StageManualApproval, Status: domain.StatusSucceeded, Message: "Skipped (auto-promote enabled)"}
		l.finishProdRollout(state)
	}

	l.save(state)
	return state, nil
}

func (l *LocalOrchestrator) finishProdRollout(state *domain.ReleaseState) {
	now := time.Now().UTC()
	if state.Request.SimulateFailureStage == string(domain.StageProdRollout) {
		state.Stages[4] = domain.StageRecord{Stage: domain.StageProdRollout, Status: domain.StatusFailed, StartedAt: &now, CompletedAt: &now, Attempt: 1, Message: "Canary error budget exceeded"}
		state.Stages = append(state.Stages, domain.StageRecord{Stage: domain.StageRollback, Status: domain.StatusRolledBack, StartedAt: &now, CompletedAt: &now, Attempt: 1, Message: "Rolled back production"})
		state.CurrentStage = domain.StageRollback
		state.Status = domain.StatusRolledBack
		state.ErrorMessage = "prod rollout failed; rolled back"
		if l.Metrics != nil {
			l.Metrics.RollbacksTotal.WithLabelValues(state.Request.ServiceName, "prod_rollout_failed").Inc()
		}
		if l.Audit != nil {
			l.Audit.Record(state.WorkflowID, "rollback-controller", "rollback_production", "CC7.4", "ROLLED_BACK", "Canary error budget exceeded")
		}
		return
	}

	state.Stages[4] = domain.StageRecord{Stage: domain.StageProdRollout, Status: domain.StatusSucceeded, StartedAt: &now, CompletedAt: &now, Attempt: 1, Message: "Production rollout completed (100% traffic)"}
	state.CurrentStage = domain.StageProdRollout
	state.Status = domain.StatusSucceeded
	state.UpdatedAt = now
	if l.Metrics != nil {
		l.Metrics.WorkflowsCompleted.WithLabelValues(state.Request.ServiceName, "succeeded").Inc()
	}
	if l.Audit != nil {
		l.Audit.Record(state.WorkflowID, "deployer", "prod_rollout", "CC8.1", "PASSED", fmt.Sprintf("Promoted %s to production", state.Artifact.ImageRef))
	}
}

func (l *LocalOrchestrator) GetRelease(_ context.Context, id string) (*domain.ReleaseState, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	st, ok := l.releases[id]
	if !ok {
		return nil, ErrReleaseNotFound
	}
	return st, nil
}

func (l *LocalOrchestrator) ListReleases(_ context.Context) ([]*domain.ReleaseState, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]*domain.ReleaseState, 0, len(l.releases))
	for _, st := range l.releases {
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (l *LocalOrchestrator) SignalApproval(_ context.Context, id string, sig domain.ApprovalSignal) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.releases[id]
	if !ok {
		return ErrReleaseNotFound
	}
	if err := policy.ValidateSeparationOfDuties(st.Request.RequestedBy, sig.Approver); err != nil {
		if l.Audit != nil {
			l.Audit.Record(id, sig.Approver, "manual_approval_denied", "CC6.3", "DENIED", err.Error())
		}
		return err
	}
	now := time.Now().UTC()
	st.Approval = &sig
	if !sig.Approved {
		st.Stages[3] = domain.StageRecord{Stage: domain.StageManualApproval, Status: domain.StatusFailed, CompletedAt: &now, Message: "Rejected by " + sig.Approver}
		st.Stages = append(st.Stages, domain.StageRecord{Stage: domain.StageRollback, Status: domain.StatusRolledBack, StartedAt: &now, CompletedAt: &now, Attempt: 1, Message: "Rolled back staging"})
		st.CurrentStage = domain.StageRollback
		st.Status = domain.StatusRolledBack
		if l.Audit != nil {
			l.Audit.Record(id, sig.Approver, "manual_approval", "CC6.3", "REJECTED", sig.Comment)
			l.Audit.Record(id, "rollback-controller", "rollback_staging", "CC7.4", "ROLLED_BACK", "Approval rejected")
		}
		return nil
	}

	st.Stages[3] = domain.StageRecord{Stage: domain.StageManualApproval, Status: domain.StatusSucceeded, CompletedAt: &now, Message: "Approved by " + sig.Approver}
	if l.Audit != nil {
		l.Audit.Record(id, sig.Approver, "manual_approval", "CC6.3", "APPROVED", sig.Comment)
	}
	l.finishProdRollout(st)
	return nil
}

func (l *LocalOrchestrator) SignalCancel(_ context.Context, id string, sig domain.CancelSignal) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	st, ok := l.releases[id]
	if !ok {
		return ErrReleaseNotFound
	}
	now := time.Now().UTC()
	st.CurrentStage = domain.StageRollback
	st.Status = domain.StatusCanceled
	st.ErrorMessage = "release canceled: " + sig.Reason
	st.Stages = append(st.Stages, domain.StageRecord{Stage: domain.StageRollback, Status: domain.StatusRolledBack, StartedAt: &now, CompletedAt: &now, Attempt: 1, Message: "Canceled by " + sig.CanceledBy})
	if l.Audit != nil {
		l.Audit.Record(id, sig.CanceledBy, "rollback_staging", "CC7.4", "ROLLED_BACK", sig.Reason)
	}
	return nil
}

func (l *LocalOrchestrator) save(st *domain.ReleaseState) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.releases[st.WorkflowID] = st
}
