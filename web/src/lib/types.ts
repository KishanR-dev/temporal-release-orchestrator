export type StageName =
  | "build"
  | "soc2_policy_check"
  | "staging_deploy"
  | "manual_approval"
  | "prod_rollout"
  | "rollback";

export type StageStatus =
  | "pending"
  | "running"
  | "waiting_approval"
  | "succeeded"
  | "failed"
  | "rolled_back"
  | "canceled";

export interface ReleaseRequest {
  service_name: string;
  version: string;
  commit_sha: string;
  environment: string;
  requested_by: string;
  require_approval: boolean;
  simulate_failure_stage?: string;
}

export interface ArtifactMetadata {
  image_ref: string;
  digest: string;
  sbom_attached: boolean;
  signed_by_cosign: boolean;
  critical_cves: number;
  high_cves: number;
  built_at: string;
}

export interface StageRecord {
  stage: StageName;
  status: StageStatus;
  started_at?: string;
  completed_at?: string;
  attempt: number;
  message?: string;
}

export interface ApprovalSignal {
  approved: boolean;
  approver: string;
  comment?: string;
  timestamp?: string;
}

export interface ReleaseState {
  workflow_id: string;
  run_id?: string;
  request: ReleaseRequest;
  current_stage: StageName;
  status: StageStatus;
  stages: StageRecord[];
  artifact?: ArtifactMetadata;
  approval?: ApprovalSignal;
  error_message?: string;
  created_at: string;
  updated_at: string;
}

export interface AuditEvent {
  event_id: string;
  timestamp: string;
  workflow_id: string;
  actor: string;
  action: string;
  control_id: string;
  outcome: string;
  details: string;
  prev_hash: string;
  hash: string;
}

export interface AuditVerifyResult {
  valid: boolean;
  event_count: number;
  error?: string;
}
