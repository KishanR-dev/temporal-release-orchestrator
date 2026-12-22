package workflow

import (
	"testing"
	"time"

	"github.com/KishanR-dev/temporal-release-orchestrator/internal/domain"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/metrics"
	"github.com/KishanR-dev/temporal-release-orchestrator/internal/policy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
)

func newTestEnv(t *testing.T) (*testsuite.TestWorkflowEnvironment, *policy.AuditStore, *metrics.Collector) {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	audit := policy.NewAuditStore()
	collector := metrics.NewCollector()
	acts := NewActivities(audit, collector)
	env.RegisterActivity(acts)
	return env, audit, collector
}

func baseRequest(requireApproval bool) domain.ReleaseRequest {
	return domain.ReleaseRequest{
		ServiceName:     "telemetry-ingestor",
		Version:         "v1.8.0",
		CommitSHA:       "deadbeef1234567890abcdef1234567890abcdef",
		Environment:     "production",
		RequestedBy:     "kishan@corp.dev",
		RequireApproval: requireApproval,
		ApprovalTimeout: 10 * time.Minute,
	}
}

func TestReleasePipelineWorkflow_AutoPromoteSuccess(t *testing.T) {
	env, audit, _ := newTestEnv(t)

	env.ExecuteWorkflow(ReleasePipelineWorkflow, baseRequest(false))
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var state domain.ReleaseState
	require.NoError(t, env.GetWorkflowResult(&state))
	assert.Equal(t, domain.StatusSucceeded, state.Status)
	assert.Equal(t, domain.StageProdRollout, state.CurrentStage)
	require.NotNil(t, state.Artifact)
	assert.True(t, state.Artifact.SignedByCosign)

	// Verify live query handler returns the same state.
	qRes, err := env.QueryWorkflow(QueryReleaseState)
	require.NoError(t, err)
	var queried domain.ReleaseState
	require.NoError(t, qRes.Get(&queried))
	assert.Equal(t, domain.StatusSucceeded, queried.Status)

	valid, err := audit.VerifyChain()
	require.NoError(t, err)
	assert.True(t, valid)
	assert.GreaterOrEqual(t, len(audit.ListAll()), 4)
}

func TestReleasePipelineWorkflow_ManualApprovalSuccess(t *testing.T) {
	env, audit, _ := newTestEnv(t)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalManualApproval, domain.ApprovalSignal{
			Approved:  true,
			Approver:  "sre-lead@corp.dev",
			Comment:   "Staging metrics green",
			Timestamp: time.Now().UTC(),
		})
	}, time.Second*5)

	env.ExecuteWorkflow(ReleasePipelineWorkflow, baseRequest(true))
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var state domain.ReleaseState
	require.NoError(t, env.GetWorkflowResult(&state))
	assert.Equal(t, domain.StatusSucceeded, state.Status)
	require.NotNil(t, state.Approval)
	assert.Equal(t, "sre-lead@corp.dev", state.Approval.Approver)

	valid, err := audit.VerifyChain()
	require.NoError(t, err)
	assert.True(t, valid)
}

func TestReleasePipelineWorkflow_SelfApprovalRejectedThenApproved(t *testing.T) {
	env, _, _ := newTestEnv(t)

	// Requester attempts self-approval first (violates SOC2 CC6.3).
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalManualApproval, domain.ApprovalSignal{
			Approved:  true,
			Approver:  "kishan@corp.dev",
			Comment:   "Self approve attempt",
			Timestamp: time.Now().UTC(),
		})
	}, time.Second*2)

	// Authorized peer approves shortly after.
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalManualApproval, domain.ApprovalSignal{
			Approved:  true,
			Approver:  "security-eng@corp.dev",
			Comment:   "Peer approved",
			Timestamp: time.Now().UTC(),
		})
	}, time.Second*4)

	env.ExecuteWorkflow(ReleasePipelineWorkflow, baseRequest(true))
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var state domain.ReleaseState
	require.NoError(t, env.GetWorkflowResult(&state))
	assert.Equal(t, domain.StatusSucceeded, state.Status)
	require.NotNil(t, state.Approval)
	assert.Equal(t, "security-eng@corp.dev", state.Approval.Approver)
}

func TestReleasePipelineWorkflow_ManualRejectionTriggersRollback(t *testing.T) {
	env, audit, _ := newTestEnv(t)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalManualApproval, domain.ApprovalSignal{
			Approved:  false,
			Approver:  "sre-lead@corp.dev",
			Comment:   "Elevated p99 latency in staging",
			Timestamp: time.Now().UTC(),
		})
	}, time.Second*3)

	env.ExecuteWorkflow(ReleasePipelineWorkflow, baseRequest(true))
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var state domain.ReleaseState
	require.NoError(t, env.GetWorkflowResult(&state))
	assert.Equal(t, domain.StatusRolledBack, state.Status)
	assert.Equal(t, domain.StageRollback, state.CurrentStage)
	assert.Contains(t, state.ErrorMessage, "rejected")

	events := audit.ListAll()
	assert.Equal(t, "ROLLED_BACK", events[len(events)-1].Outcome)
}

func TestReleasePipelineWorkflow_ApprovalTimeoutTriggersRollback(t *testing.T) {
	env, _, _ := newTestEnv(t)

	req := baseRequest(true)
	req.ApprovalTimeout = 30 * time.Second

	env.ExecuteWorkflow(ReleasePipelineWorkflow, req)
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var state domain.ReleaseState
	require.NoError(t, env.GetWorkflowResult(&state))
	assert.Equal(t, domain.StatusRolledBack, state.Status)
	assert.Contains(t, state.ErrorMessage, "timed out")
}

func TestReleasePipelineWorkflow_CancelSignalTriggersRollback(t *testing.T) {
	env, _, _ := newTestEnv(t)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(SignalCancelRelease, domain.CancelSignal{
			Reason:     "hotfix superseded",
			CanceledBy: "release-manager@corp.dev",
		})
	}, time.Second*2)

	env.ExecuteWorkflow(ReleasePipelineWorkflow, baseRequest(true))
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var state domain.ReleaseState
	require.NoError(t, env.GetWorkflowResult(&state))
	assert.Equal(t, domain.StatusCanceled, state.Status)
	assert.Equal(t, domain.StageRollback, state.CurrentStage)
}

func TestReleasePipelineWorkflow_SOC2PolicyFailureNonRetryable(t *testing.T) {
	env, _, _ := newTestEnv(t)

	req := baseRequest(false)
	req.SimulateFailureStage = string(domain.StageSOC2PolicyCheck)

	env.ExecuteWorkflow(ReleasePipelineWorkflow, req)
	require.True(t, env.IsWorkflowCompleted())
	require.Error(t, env.GetWorkflowError())
	assert.Contains(t, env.GetWorkflowError().Error(), "SOC2 policy gate failed")
}

func TestReleasePipelineWorkflow_ProdFailureTriggersRollback(t *testing.T) {
	env, audit, _ := newTestEnv(t)

	req := baseRequest(false)
	req.SimulateFailureStage = string(domain.StageProdRollout)

	env.ExecuteWorkflow(ReleasePipelineWorkflow, req)
	require.True(t, env.IsWorkflowCompleted())
	require.Error(t, env.GetWorkflowError())

	events := audit.ListAll()
	last := events[len(events)-1]
	assert.Equal(t, "rollback_production", last.Action)
	assert.Equal(t, "ROLLED_BACK", last.Outcome)
}
