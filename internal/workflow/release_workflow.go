package workflow

import (
	"fmt"
	"time"

	"github.com/KishanR-dev/temporal-release-orchestrator/internal/domain"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/policy"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	// SignalManualApproval is the Temporal signal name for production promotion approval.
	SignalManualApproval = "manual_approval"
	// SignalCancelRelease is the Temporal signal name for canceling an active release.
	SignalCancelRelease = "cancel_release"
	// QueryReleaseState is the Temporal query name for inspecting live pipeline state.
	QueryReleaseState = "release_state"

	defaultApprovalTimeout = 24 * time.Hour
)

// ReleasePipelineWorkflow orchestrates build -> SOC2 policy check -> staging deploy ->
// manual approval signal -> production rollout, with automated rollback compensation.
func ReleasePipelineWorkflow(ctx workflow.Context, req domain.ReleaseRequest) (*domain.ReleaseState, error) {
	info := workflow.GetInfo(ctx)
	now := workflow.Now(ctx).UTC()

	state := &domain.ReleaseState{
		WorkflowID:   info.WorkflowExecution.ID,
		RunID:        info.WorkflowExecution.RunID,
		Request:      req,
		CurrentStage: domain.StageBuild,
		Status:       domain.StatusRunning,
		Stages:       initialStages(),
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	if err := workflow.SetQueryHandler(ctx, QueryReleaseState, func() (*domain.ReleaseState, error) {
		return state, nil
	}); err != nil {
		return nil, err
	}

	actOpts := workflow.ActivityOptions{
		StartToCloseTimeout: 2 * time.Minute,
		HeartbeatTimeout:    30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:        time.Second,
			BackoffCoefficient:     2.0,
			MaximumInterval:        30 * time.Second,
			MaximumAttempts:        3,
			NonRetryableErrorTypes: []string{NonRetryableSOC2ErrorType},
		},
	}
	actCtx := workflow.WithActivityOptions(ctx, actOpts)

	var a *Activities

	// 1. Build Artifact
	markStageRunning(ctx, state, domain.StageBuild)
	var artifact domain.ArtifactMetadata
	if err := workflow.ExecuteActivity(actCtx, a.BuildArtifactActivity, req).Get(ctx, &artifact); err != nil {
		markStageFailed(ctx, state, domain.StageBuild, err.Error())
		state.Status = domain.StatusFailed
		state.ErrorMessage = err.Error()
		return state, err
	}
	state.Artifact = &artifact
	markStageSucceeded(ctx, state, domain.StageBuild, fmt.Sprintf("Built %s", artifact.ImageRef))

	// 2. SOC2 Policy Check
	markStageRunning(ctx, state, domain.StageSOC2PolicyCheck)
	var evalRes policy.EvaluationResult
	if err := workflow.ExecuteActivity(actCtx, a.SOC2PolicyCheckActivity, req, artifact).Get(ctx, &evalRes); err != nil {
		markStageFailed(ctx, state, domain.StageSOC2PolicyCheck, err.Error())
		state.Status = domain.StatusFailed
		state.ErrorMessage = err.Error()
		return state, err
	}
	markStageSucceeded(ctx, state, domain.StageSOC2PolicyCheck, evalRes.Summary)

	// 3. Staging Deploy
	markStageRunning(ctx, state, domain.StageStagingDeploy)
	if err := workflow.ExecuteActivity(actCtx, a.DeployStagingActivity, req, artifact).Get(ctx, nil); err != nil {
		markStageFailed(ctx, state, domain.StageStagingDeploy, err.Error())
		state.Status = domain.StatusFailed
		state.ErrorMessage = err.Error()
		return state, err
	}
	markStageSucceeded(ctx, state, domain.StageStagingDeploy, "Staging deployment healthy")

	// 4. Manual Approval Signal (if required)
	if req.RequireApproval {
		state.CurrentStage = domain.StageManualApproval
		state.Status = domain.StatusWaitingApproval
		updateStage(ctx, state, domain.StageManualApproval, domain.StatusWaitingApproval, "Awaiting manual production approval signal")

		timeout := req.ApprovalTimeout
		if timeout <= 0 {
			timeout = defaultApprovalTimeout
		}

		approvalCh := workflow.GetSignalChannel(ctx, SignalManualApproval)
		cancelCh := workflow.GetSignalChannel(ctx, SignalCancelRelease)

		var approvalSig domain.ApprovalSignal
		var cancelSig domain.CancelSignal
		var approved, rejected, canceled, timedOut bool

		for !approved && !rejected && !canceled && !timedOut {
			selector := workflow.NewSelector(ctx)

			selector.AddReceive(approvalCh, func(c workflow.ReceiveChannel, _ bool) {
				c.Receive(ctx, &approvalSig)
				if err := policy.ValidateSeparationOfDuties(req.RequestedBy, approvalSig.Approver); err != nil {
					// Reject self-approval per SOC2 CC6.3, keep waiting for an authorized approver.
					updateStage(ctx, state, domain.StageManualApproval, domain.StatusWaitingApproval, err.Error())
					_ = workflow.ExecuteActivity(actCtx, a.RecordAuditActivity,
						state.WorkflowID, approvalSig.Approver, "manual_approval_denied", "CC6.3", "DENIED", err.Error(),
					).Get(ctx, nil)
					return
				}
				state.Approval = &approvalSig
				if approvalSig.Approved {
					approved = true
				} else {
					rejected = true
				}
			})

			selector.AddReceive(cancelCh, func(c workflow.ReceiveChannel, _ bool) {
				c.Receive(ctx, &cancelSig)
				canceled = true
			})

			timer := workflow.NewTimer(ctx, timeout)
			selector.AddFuture(timer, func(f workflow.Future) {
				if f.Get(ctx, nil) == nil {
					timedOut = true
				}
			})

			selector.Select(ctx)
		}

		if canceled {
			markStageFailed(ctx, state, domain.StageManualApproval, "Canceled by "+cancelSig.CanceledBy+": "+cancelSig.Reason)
			runRollback(actCtx, ctx, state, req, "staging", "release_canceled")
			state.Status = domain.StatusCanceled
			state.ErrorMessage = "release canceled: " + cancelSig.Reason
			return state, nil
		}

		if timedOut {
			markStageFailed(ctx, state, domain.StageManualApproval, "Approval window timed out")
			runRollback(actCtx, ctx, state, req, "staging", "approval_timeout")
			state.Status = domain.StatusRolledBack
			state.ErrorMessage = "manual approval timed out; staging rolled back"
			return state, nil
		}

		if rejected {
			markStageFailed(ctx, state, domain.StageManualApproval, "Rejected by "+approvalSig.Approver)
			_ = workflow.ExecuteActivity(actCtx, a.RecordAuditActivity,
				state.WorkflowID, approvalSig.Approver, "manual_approval", "CC6.3", "REJECTED", approvalSig.Comment,
			).Get(ctx, nil)
			runRollback(actCtx, ctx, state, req, "staging", "approval_rejected")
			state.Status = domain.StatusRolledBack
			state.ErrorMessage = "manual approval rejected by " + approvalSig.Approver
			return state, nil
		}

		_ = workflow.ExecuteActivity(actCtx, a.RecordAuditActivity,
			state.WorkflowID, approvalSig.Approver, "manual_approval", "CC6.3", "APPROVED", approvalSig.Comment,
		).Get(ctx, nil)
		markStageSucceeded(ctx, state, domain.StageManualApproval, "Approved by "+approvalSig.Approver)
	} else {
		updateStage(ctx, state, domain.StageManualApproval, domain.StatusSucceeded, "Skipped (auto-promote enabled)")
	}

	// 5. Production Rollout (with rollback compensation on failure)
	state.Status = domain.StatusRunning
	markStageRunning(ctx, state, domain.StageProdRollout)
	if err := workflow.ExecuteActivity(actCtx, a.RolloutProductionActivity, req, artifact).Get(ctx, nil); err != nil {
		markStageFailed(ctx, state, domain.StageProdRollout, err.Error())
		runRollback(actCtx, ctx, state, req, "production", "prod_rollout_failed")
		state.Status = domain.StatusRolledBack
		state.ErrorMessage = err.Error()
		return state, err
	}

	markStageSucceeded(ctx, state, domain.StageProdRollout, "Production rollout completed (100% traffic)")
	state.Status = domain.StatusSucceeded
	state.UpdatedAt = workflow.Now(ctx).UTC()
	return state, nil
}

func runRollback(actCtx, ctx workflow.Context, state *domain.ReleaseState, req domain.ReleaseRequest, targetEnv, reason string) {
	var a *Activities
	state.CurrentStage = domain.StageRollback
	state.Stages = append(state.Stages, domain.StageRecord{
		Stage:   domain.StageRollback,
		Status:  domain.StatusRunning,
		Attempt: 1,
		Message: fmt.Sprintf("Rolling back %s (%s)", targetEnv, reason),
	})
	_ = workflow.ExecuteActivity(actCtx, a.RollbackActivity, req, targetEnv, reason).Get(ctx, nil)
	now := workflow.Now(ctx).UTC()
	state.Stages[len(state.Stages)-1].Status = domain.StatusRolledBack
	state.Stages[len(state.Stages)-1].CompletedAt = &now
	state.UpdatedAt = now
}

func initialStages() []domain.StageRecord {
	return []domain.StageRecord{
		{Stage: domain.StageBuild, Status: domain.StatusPending},
		{Stage: domain.StageSOC2PolicyCheck, Status: domain.StatusPending},
		{Stage: domain.StageStagingDeploy, Status: domain.StatusPending},
		{Stage: domain.StageManualApproval, Status: domain.StatusPending},
		{Stage: domain.StageProdRollout, Status: domain.StatusPending},
	}
}

func markStageRunning(ctx workflow.Context, state *domain.ReleaseState, stage domain.StageName) {
	state.CurrentStage = stage
	now := workflow.Now(ctx).UTC()
	for i := range state.Stages {
		if state.Stages[i].Stage == stage {
			state.Stages[i].Status = domain.StatusRunning
			state.Stages[i].StartedAt = &now
			state.Stages[i].Attempt++
			break
		}
	}
	state.UpdatedAt = now
}

func markStageSucceeded(ctx workflow.Context, state *domain.ReleaseState, stage domain.StageName, msg string) {
	now := workflow.Now(ctx).UTC()
	for i := range state.Stages {
		if state.Stages[i].Stage == stage {
			state.Stages[i].Status = domain.StatusSucceeded
			state.Stages[i].CompletedAt = &now
			state.Stages[i].Message = msg
			break
		}
	}
	state.UpdatedAt = now
}

func markStageFailed(ctx workflow.Context, state *domain.ReleaseState, stage domain.StageName, msg string) {
	now := workflow.Now(ctx).UTC()
	for i := range state.Stages {
		if state.Stages[i].Stage == stage {
			state.Stages[i].Status = domain.StatusFailed
			state.Stages[i].CompletedAt = &now
			state.Stages[i].Message = msg
			break
		}
	}
	state.UpdatedAt = now
}

func updateStage(ctx workflow.Context, state *domain.ReleaseState, stage domain.StageName, status domain.StageStatus, msg string) {
	now := workflow.Now(ctx).UTC()
	for i := range state.Stages {
		if state.Stages[i].Stage == stage {
			state.Stages[i].Status = status
			state.Stages[i].Message = msg
			break
		}
	}
	state.UpdatedAt = now
}
