package policy

import (
	"testing"
	"time"

	"github.com/KishanR-dev/temporal-release-orchestrator/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validRequest() domain.ReleaseRequest {
	return domain.ReleaseRequest{
		ServiceName: "edge-sensor-api",
		Version:     "v2.4.1",
		CommitSHA:   "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0",
		Environment: "production",
		RequestedBy: "kishan@crowdstrike-demo.dev",
	}
}

func validArtifact() domain.ArtifactMetadata {
	return domain.ArtifactMetadata{
		ImageRef:       "ghcr.io/kishanr-dev/edge-sensor-api:v2.4.1",
		Digest:         "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		SBOMAttached:   true,
		SignedByCosign: true,
		CriticalCVEs:   0,
		HighCVEs:       0,
		BuiltAt:        time.Now().UTC(),
	}
}

func TestEvaluateSOC2_PassesValidRelease(t *testing.T) {
	res := EvaluateSOC2(validRequest(), validArtifact())
	assert.True(t, res.Passed)
	require.Len(t, res.Controls, 3)
	for _, c := range res.Controls {
		assert.True(t, c.Passed, "expected control %s to pass", c.ControlID)
	}
}

func TestEvaluateSOC2_FailsInvalidCommitOrSemver(t *testing.T) {
	req := validRequest()
	req.CommitSHA = "bad"
	req.Version = "not-semver"

	res := EvaluateSOC2(req, validArtifact())
	assert.False(t, res.Passed)
	assert.False(t, res.Controls[0].Passed)
	assert.Equal(t, "CC8.1", res.Controls[0].ControlID)
}

func TestEvaluateSOC2_FailsCriticalCVEOrUnsigned(t *testing.T) {
	art := validArtifact()
	art.CriticalCVEs = 1
	art.SignedByCosign = false

	res := EvaluateSOC2(validRequest(), art)
	assert.False(t, res.Passed)
	assert.False(t, res.Controls[1].Passed)
	assert.Equal(t, "CC7.1", res.Controls[1].ControlID)
}

func TestEvaluateSOC2_FailsUnauthorizedEnv(t *testing.T) {
	req := validRequest()
	req.Environment = "dev-sandbox"

	res := EvaluateSOC2(req, validArtifact())
	assert.False(t, res.Passed)
	assert.False(t, res.Controls[2].Passed)
	assert.Equal(t, "CC6.1", res.Controls[2].ControlID)
}

func TestValidateSeparationOfDuties(t *testing.T) {
	assert.NoError(t, ValidateSeparationOfDuties("alice@corp.dev", "bob@corp.dev"))
	assert.ErrorIs(t, ValidateSeparationOfDuties("alice@corp.dev", "Alice@corp.dev"), ErrPolicyViolation)
	assert.ErrorIs(t, ValidateSeparationOfDuties("alice@corp.dev", "   "), ErrPolicyViolation)
}

func TestAuditStore_HashChainVerificationAndTamperDetection(t *testing.T) {
	store := NewAuditStore()
	store.Record("wf-1", "alice", "build", "CC8.1", "PASSED", "built image")
	store.Record("wf-1", "policy-engine", "soc2_check", "CC7.1", "PASSED", "0 CVEs")
	store.Record("wf-1", "bob", "approve", "CC6.3", "APPROVED", "LGTM")

	valid, err := store.VerifyChain()
	require.NoError(t, err)
	assert.True(t, valid)
	assert.Len(t, store.ListByWorkflow("wf-1"), 3)
	assert.Empty(t, store.ListByWorkflow("wf-missing"))

	// Simulate tampering with an immutable audit record.
	store.mu.Lock()
	store.events[1].Outcome = "TAMPERED"
	store.mu.Unlock()

	valid, err = store.VerifyChain()
	assert.False(t, valid)
	assert.Error(t, err)
}
