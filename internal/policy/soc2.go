package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/KishanR-dev/temporal-release-orchestrator/internal/domain"
	"github.com/google/uuid"
)

var (
	commitSHARegex = regexp.MustCompile(`^[a-fA-F0-9]{7,40}$`)
	digestRegex    = regexp.MustCompile(`^sha256:[a-fA-F0-9]{64}$`)
	semverRegex    = regexp.MustCompile(`^v?\d+\.\d+\.\d+(-[a-zA-Z0-9.-]+)?$`)
)

// ErrPolicyViolation is returned when a release fails SOC2 compliance checks.
var ErrPolicyViolation = errors.New("soc2 policy violation")

// ControlResult captures the outcome of a single SOC2 control evaluation.
type ControlResult struct {
	ControlID string `json:"control_id"`
	Name      string `json:"name"`
	Passed    bool   `json:"passed"`
	Reason    string `json:"reason"`
}

// EvaluationResult aggregates all SOC2 control checks for a release.
type EvaluationResult struct {
	Passed   bool            `json:"passed"`
	Controls []ControlResult `json:"controls"`
	Summary  string          `json:"summary"`
}

// EvaluateSOC2 validates a release request and artifact against SOC2 Type II CI/CD controls.
func EvaluateSOC2(req domain.ReleaseRequest, artifact domain.ArtifactMetadata) EvaluationResult {
	var controls []ControlResult

	// CC8.1: Change Management — valid commit SHA and semantic version.
	cc81Passed := commitSHARegex.MatchString(req.CommitSHA) &&
		semverRegex.MatchString(req.Version) &&
		strings.TrimSpace(req.RequestedBy) != ""
	cc81Reason := "Valid commit SHA, semantic version, and requester identity"
	if !cc81Passed {
		cc81Reason = "Missing or invalid commit_sha (7-40 hex), semver version, or requested_by"
	}
	controls = append(controls, ControlResult{
		ControlID: "CC8.1",
		Name:      "Change Management Traceability",
		Passed:    cc81Passed,
		Reason:    cc81Reason,
	})

	// CC7.1: Vulnerability & Provenance — zero critical/high CVEs, signed artifact, SBOM attached.
	cc71Passed := digestRegex.MatchString(artifact.Digest) &&
		artifact.SBOMAttached &&
		artifact.SignedByCosign &&
		artifact.CriticalCVEs == 0 &&
		artifact.HighCVEs == 0
	cc71Reason := "Artifact signed by Cosign, SBOM attached, 0 critical/high CVEs"
	if !cc71Passed {
		cc71Reason = fmt.Sprintf(
			"Provenance or CVE gate failed (digestValid=%v, sbom=%v, signed=%v, critical=%d, high=%d)",
			digestRegex.MatchString(artifact.Digest),
			artifact.SBOMAttached,
			artifact.SignedByCosign,
			artifact.CriticalCVEs,
			artifact.HighCVEs,
		)
	}
	controls = append(controls, ControlResult{
		ControlID: "CC7.1",
		Name:      "Artifact Integrity & Vulnerability Gate",
		Passed:    cc71Passed,
		Reason:    cc71Reason,
	})

	// CC6.1: Logical Access & Environment Target Validation.
	envLower := strings.ToLower(strings.TrimSpace(req.Environment))
	cc61Passed := envLower == "production" || envLower == "staging" || envLower == "prod"
	cc61Reason := fmt.Sprintf("Target environment %q is authorized", req.Environment)
	if !cc61Passed {
		cc61Reason = fmt.Sprintf("Unauthorized target environment %q", req.Environment)
	}
	controls = append(controls, ControlResult{
		ControlID: "CC6.1",
		Name:      "Authorized Deployment Target",
		Passed:    cc61Passed,
		Reason:    cc61Reason,
	})

	allPassed := true
	var failedIDs []string
	for _, c := range controls {
		if !c.Passed {
			allPassed = false
			failedIDs = append(failedIDs, c.ControlID)
		}
	}

	summary := "All SOC2 Type II CI/CD controls passed (CC6.1, CC7.1, CC8.1)"
	if !allPassed {
		summary = fmt.Sprintf("SOC2 policy gate failed controls: %s", strings.Join(failedIDs, ", "))
	}

	return EvaluationResult{
		Passed:   allPassed,
		Controls: controls,
		Summary:  summary,
	}
}

// ValidateSeparationOfDuties enforces SOC2 CC6.3 (requester cannot self-approve production).
func ValidateSeparationOfDuties(requestedBy, approver string) error {
	reqNorm := strings.ToLower(strings.TrimSpace(requestedBy))
	appNorm := strings.ToLower(strings.TrimSpace(approver))
	if appNorm == "" {
		return fmt.Errorf("%w: approver identity is required", ErrPolicyViolation)
	}
	if reqNorm != "" && reqNorm == appNorm {
		return fmt.Errorf("%w: CC6.3 separation of duties violated (%q cannot self-approve)", ErrPolicyViolation, approver)
	}
	return nil
}

// AuditEvent is an immutable, hash-chained SOC2 compliance log entry.
type AuditEvent struct {
	EventID    string    `json:"event_id"`
	Timestamp  time.Time `json:"timestamp"`
	WorkflowID string    `json:"workflow_id"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	ControlID  string    `json:"control_id"`
	Outcome    string    `json:"outcome"`
	Details    string    `json:"details"`
	PrevHash   string    `json:"prev_hash"`
	Hash       string    `json:"hash"`
}

// AuditStore maintains an append-only, SHA-256 hash-chained audit log.
type AuditStore struct {
	mu     sync.RWMutex
	events []AuditEvent
}

// NewAuditStore initializes an empty AuditStore.
func NewAuditStore() *AuditStore {
	return &AuditStore{
		events: make([]AuditEvent, 0),
	}
}

// Record appends a new tamper-evident AuditEvent linked to the previous event's hash.
func (s *AuditStore) Record(workflowID, actor, action, controlID, outcome, details string) AuditEvent {
	s.mu.Lock()
	defer s.mu.Unlock()

	prevHash := "GENESIS"
	if len(s.events) > 0 {
		prevHash = s.events[len(s.events)-1].Hash
	}

	ev := AuditEvent{
		EventID:    uuid.NewString(),
		Timestamp:  time.Now().UTC(),
		WorkflowID: workflowID,
		Actor:      actor,
		Action:     action,
		ControlID:  controlID,
		Outcome:    outcome,
		Details:    details,
		PrevHash:   prevHash,
	}
	ev.Hash = computeEventHash(ev)
	s.events = append(s.events, ev)
	return ev
}

// ListAll returns a copy of all recorded audit events.
func (s *AuditStore) ListAll() []AuditEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]AuditEvent, len(s.events))
	copy(out, s.events)
	return out
}

// ListByWorkflow returns audit events matching a specific workflow ID.
func (s *AuditStore) ListByWorkflow(workflowID string) []AuditEvent {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var out []AuditEvent
	for _, ev := range s.events {
		if ev.WorkflowID == workflowID {
			out = append(out, ev)
		}
	}
	return out
}

// VerifyChain validates the cryptographic integrity of every event in the audit log.
func (s *AuditStore) VerifyChain() (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	expectedPrev := "GENESIS"
	for i, ev := range s.events {
		if ev.PrevHash != expectedPrev {
			return false, fmt.Errorf("chain broken at index %d (%s): expected prev_hash %s, got %s", i, ev.EventID, expectedPrev, ev.PrevHash)
		}
		recomputed := computeEventHash(ev)
		if ev.Hash != recomputed {
			return false, fmt.Errorf("tampered event at index %d (%s): expected hash %s, got %s", i, ev.EventID, recomputed, ev.Hash)
		}
		expectedPrev = ev.Hash
	}
	return true, nil
}

func computeEventHash(ev AuditEvent) string {
	payload := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s|%s",
		ev.PrevHash,
		ev.EventID,
		ev.Timestamp.UTC().Format(time.RFC3339Nano),
		ev.WorkflowID,
		ev.Actor,
		ev.Action,
		ev.ControlID,
		ev.Outcome,
		ev.Details,
	)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
