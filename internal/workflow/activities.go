package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/KishanR-dev/temporal-release-orchestrator/internal/domain"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/metrics"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/policy"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

const (
	// NonRetryableSOC2ErrorType marks policy gate failures so Temporal does not retry them.
	NonRetryableSOC2ErrorType = "SOC2PolicyViolation"
)

// Activities implements the Temporal activities for the release promotion pipeline.
type Activities struct {
	Audit   *policy.AuditStore
	Metrics *metrics.Collector
}

// NewActivities constructs an Activities instance with audit and metrics dependencies.
func NewActivities(audit *policy.AuditStore, collector *metrics.Collector) *Activities {
	return &Activities{
		Audit:   audit,
		Metrics: collector,
	}
}

// BuildArtifactActivity builds the release container/artifact, attaches SBOM/Cosign metadata,
// and emits Temporal heartbeats.
func (a *Activities) BuildArtifactActivity(ctx context.Context, req domain.ReleaseRequest) (*domain.ArtifactMetadata, error) {
	info := activity.GetInfo(ctx)
	start := time.Now()
	if info.Attempt > 1 && a.Metrics != nil {
		a.Metrics.ActivityRetries.WithLabelValues("BuildArtifactActivity").Inc()
	}

	activity.RecordHeartbeat(ctx, "compiling artifact and generating SBOM")
	if req.SimulateFailureStage == string(domain.StageBuild) {
		a.recordStageMetric("build", "failed", start)
		a.recordAudit(info.WorkflowExecution.ID, req.RequestedBy, "build_artifact", "CC8.1", "FAILED", "simulated build failure")
		return nil, errors.New("simulated build failure")
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s", req.ServiceName, req.Version, req.CommitSHA)))
	artifact := &domain.ArtifactMetadata{
		ImageRef:       fmt.Sprintf("ghcr.io/kishanr-dev/%s:%s", req.ServiceName, req.Version),
		Digest:         "sha256:" + hex.EncodeToString(sum[:]),
		SBOMAttached:   true,
		SignedByCosign: true,
		CriticalCVEs:   0,
		HighCVEs:       0,
		BuiltAt:        time.Now().UTC(),
	}

	activity.RecordHeartbeat(ctx, "artifact signed with Cosign")
	a.recordStageMetric("build", "succeeded", start)
	a.recordAudit(
		info.WorkflowExecution.ID,
		req.RequestedBy,
		"build_artifact",
		"CC8.1",
		"PASSED",
		fmt.Sprintf("Built %s (%s)", artifact.ImageRef, artifact.Digest[:19]),
	)
	return artifact, nil
}

// SOC2PolicyCheckActivity evaluates SOC2 Type II controls (CC6.1, CC7.1, CC8.1)
// and records an immutable audit event. Policy violations are non-retryable.
func (a *Activities) SOC2PolicyCheckActivity(ctx context.Context, req domain.ReleaseRequest, artifact domain.ArtifactMetadata) (*policy.EvaluationResult, error) {
	info := activity.GetInfo(ctx)
	start := time.Now()

	if req.SimulateFailureStage == string(domain.StageSOC2PolicyCheck) {
		artifact.CriticalCVEs = 2
	}

	res := policy.EvaluateSOC2(req, artifact)
	if !res.Passed {
		if a.Metrics != nil {
			a.Metrics.SOC2Evaluations.WithLabelValues("failed").Inc()
		}
		a.recordStageMetric("soc2_policy_check", "failed", start)
		a.recordAudit(info.WorkflowExecution.ID, "policy-engine", "soc2_policy_check", "CC7.1", "FAILED", res.Summary)
		return &res, temporal.NewNonRetryableApplicationError(
			res.Summary,
			NonRetryableSOC2ErrorType,
			policy.ErrPolicyViolation,
		)
	}

	if a.Metrics != nil {
		a.Metrics.SOC2Evaluations.WithLabelValues("passed").Inc()
	}
	a.recordStageMetric("soc2_policy_check", "succeeded", start)
	a.recordAudit(info.WorkflowExecution.ID, "policy-engine", "soc2_policy_check", "CC7.1", "PASSED", res.Summary)
	return &res, nil
}

// DeployStagingActivity deploys the verified artifact to the staging environment.
func (a *Activities) DeployStagingActivity(ctx context.Context, req domain.ReleaseRequest, artifact domain.ArtifactMetadata) error {
	info := activity.GetInfo(ctx)
	start := time.Now()
	if info.Attempt > 1 && a.Metrics != nil {
		a.Metrics.ActivityRetries.WithLabelValues("DeployStagingActivity").Inc()
	}

	activity.RecordHeartbeat(ctx, "applying staging Helm release")
	if req.SimulateFailureStage == string(domain.StageStagingDeploy) {
		a.recordStageMetric("staging_deploy", "failed", start)
		a.recordAudit(info.WorkflowExecution.ID, "deployer", "deploy_staging", "CC8.1", "FAILED", "simulated staging deploy failure")
		return errors.New("simulated staging deployment failure")
	}

	activity.RecordHeartbeat(ctx, "staging readiness probes healthy")
	a.recordStageMetric("staging_deploy", "succeeded", start)
	a.recordAudit(
		info.WorkflowExecution.ID,
		"deployer",
		"deploy_staging",
		"CC8.1",
		"PASSED",
		fmt.Sprintf("Deployed %s to staging", artifact.ImageRef),
	)
	return nil
}

// RolloutProductionActivity performs progressive production rollout with heartbeats.
func (a *Activities) RolloutProductionActivity(ctx context.Context, req domain.ReleaseRequest, artifact domain.ArtifactMetadata) error {
	info := activity.GetInfo(ctx)
	start := time.Now()
	if info.Attempt > 1 && a.Metrics != nil {
		a.Metrics.ActivityRetries.WithLabelValues("RolloutProductionActivity").Inc()
	}

	activity.RecordHeartbeat(ctx, "starting canary 25% production rollout")
	if req.SimulateFailureStage == string(domain.StageProdRollout) {
		a.recordStageMetric("prod_rollout", "failed", start)
		a.recordAudit(info.WorkflowExecution.ID, "deployer", "prod_rollout", "CC8.1", "FAILED", "canary error budget exceeded")
		return errors.New("simulated production rollout failure: canary error budget exceeded")
	}

	activity.RecordHeartbeat(ctx, "promoted 100% production traffic")
	a.recordStageMetric("prod_rollout", "succeeded", start)
	a.recordAudit(
		info.WorkflowExecution.ID,
		"deployer",
		"prod_rollout",
		"CC8.1",
		"PASSED",
		fmt.Sprintf("Promoted %s to production", artifact.ImageRef),
	)
	return nil
}

// RollbackActivity executes compensating rollback when deployment fails, is rejected, or is canceled.
func (a *Activities) RollbackActivity(ctx context.Context, req domain.ReleaseRequest, targetEnv string, reason string) error {
	info := activity.GetInfo(ctx)
	start := time.Now()

	activity.RecordHeartbeat(ctx, fmt.Sprintf("rolling back %s", targetEnv))
	if a.Metrics != nil {
		a.Metrics.RollbacksTotal.WithLabelValues(req.ServiceName, reason).Inc()
	}
	a.recordStageMetric("rollback", "succeeded", start)
	a.recordAudit(
		info.WorkflowExecution.ID,
		"rollback-controller",
		"rollback_"+targetEnv,
		"CC7.4",
		"ROLLED_BACK",
		fmt.Sprintf("Rolled back %s in %s: %s", req.ServiceName, targetEnv, reason),
	)
	return nil
}

// RecordAuditActivity records workflow-level governance events (such as manual approval decisions)
// into the immutable audit store from deterministic workflow code.
func (a *Activities) RecordAuditActivity(ctx context.Context, workflowID, actor, action, controlID, outcome, details string) error {
	a.recordAudit(workflowID, actor, action, controlID, outcome, details)
	return nil
}

func (a *Activities) recordAudit(workflowID, actor, action, controlID, outcome, details string) {
	if a.Audit != nil {
		a.Audit.Record(workflowID, actor, action, controlID, outcome, details)
	}
}

func (a *Activities) recordStageMetric(stage, outcome string, start time.Time) {
	if a.Metrics != nil {
		a.Metrics.StageDuration.WithLabelValues(stage, outcome).Observe(time.Since(start).Seconds())
	}
}
