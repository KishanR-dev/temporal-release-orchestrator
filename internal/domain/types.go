package domain

import "time"

// StageName identifies each stage in the release promotion pipeline.
type StageName string

const (
	StageBuild           StageName = "build"
	StageSOC2PolicyCheck StageName = "soc2_policy_check"
	StageStagingDeploy   StageName = "staging_deploy"
	StageManualApproval  StageName = "manual_approval"
	StageProdRollout     StageName = "prod_rollout"
	StageRollback        StageName = "rollback"
)

// StageStatus represents the execution state of a pipeline stage or workflow.
type StageStatus string

const (
	StatusPending         StageStatus = "pending"
	StatusRunning         StageStatus = "running"
	StatusWaitingApproval StageStatus = "waiting_approval"
	StatusSucceeded       StageStatus = "succeeded"
	StatusFailed          StageStatus = "failed"
	StatusRolledBack      StageStatus = "rolled_back"
	StatusCanceled        StageStatus = "canceled"
)

// ReleaseRequest defines the input payload to trigger a Temporal release workflow.
type ReleaseRequest struct {
	ServiceName          string        `json:"service_name"`
	Version              string        `json:"version"`
	CommitSHA            string        `json:"commit_sha"`
	Environment          string        `json:"environment"`
	RequestedBy          string        `json:"requested_by"`
	RequireApproval      bool          `json:"require_approval"`
	ApprovalTimeout      time.Duration `json:"approval_timeout,omitempty"`
	SimulateFailureStage string        `json:"simulate_failure_stage,omitempty"`
}

// ArtifactMetadata captures build provenance and security scan results.
type ArtifactMetadata struct {
	ImageRef       string    `json:"image_ref"`
	Digest         string    `json:"digest"`
	SBOMAttached   bool      `json:"sbom_attached"`
	SignedByCosign bool      `json:"signed_by_cosign"`
	CriticalCVEs   int       `json:"critical_cves"`
	HighCVEs       int       `json:"high_cves"`
	BuiltAt        time.Time `json:"built_at"`
}

// StageRecord tracks execution metadata for an individual pipeline stage.
type StageRecord struct {
	Stage       StageName         `json:"stage"`
	Status      StageStatus       `json:"status"`
	StartedAt   *time.Time        `json:"started_at,omitempty"`
	CompletedAt *time.Time        `json:"completed_at,omitempty"`
	Attempt     int32             `json:"attempt"`
	Message     string            `json:"message,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
}

// ApprovalSignal is sent to the Temporal workflow to approve or reject promotion.
type ApprovalSignal struct {
	Approved  bool      `json:"approved"`
	Approver  string    `json:"approver"`
	Comment   string    `json:"comment,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// CancelSignal is sent to cancel an in-flight release workflow.
type CancelSignal struct {
	Reason     string `json:"reason"`
	CanceledBy string `json:"canceled_by"`
}

// ReleaseState represents the queryable state of a Temporal release workflow.
type ReleaseState struct {
	WorkflowID   string            `json:"workflow_id"`
	RunID        string            `json:"run_id,omitempty"`
	Request      ReleaseRequest    `json:"request"`
	CurrentStage StageName         `json:"current_stage"`
	Status       StageStatus       `json:"status"`
	Stages       []StageRecord     `json:"stages"`
	Artifact     *ArtifactMetadata `json:"artifact,omitempty"`
	Approval     *ApprovalSignal   `json:"approval,omitempty"`
	ErrorMessage string            `json:"error_message,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}
