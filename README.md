# Temporal Release Orchestrator

A durable CI/CD release & environment promotion orchestrator built with **Go**, **Temporal (Go SDK)**, **Prometheus**, and **Next.js + TypeScript**, designed around **SOC2 Type II** change management and tamper-evident auditability.

- **Live Demo (Render):** https://temporal-release-orchestrator.onrender.com
- **Prometheus Metrics:** https://temporal-release-orchestrator.onrender.com/metrics

https://github.com/user-attachments/assets/2e661d6c-b41d-43c9-bbda-40c4afb9e4b3

## Verified Test Results

- **Go (`go test -v -cover ./...`):** `16/16` passing tests (`69.0%` total statement coverage; `91.5%` `internal/workflow` via `testsuite.WorkflowTestSuite`, `91.4%` `internal/policy`, `44.1%` `internal/api`), `go vet ./...` clean.
- **TypeScript / Next.js (`web/`):** `tsc --noEmit` clean, `4/4` Vitest UI tests passing (`ReleaseDashboard.test.tsx`), `next build` passing.



## Architecture

```
+-------------------+      REST / JSON       +----------------------------------+
|  Next.js + TS UI  | ---------------------> |  Go HTTP API + Temporal Worker   |
|  (Control Plane)  |                        |  - /api/v1/releases (trigger)    |
+-------------------+                        |  - /api/v1/releases/{id}/approve |
                                             |  - /api/v1/audit + /verify       |
                                             |  - /metrics (Prometheus)         |
                                             +----------------+-----------------+
                                                              |
                                                              v
                                             +----------------------------------+
                                             |  Temporal Server + Postgres      |
                                             |  ReleasePipelineWorkflow:        |
                                             |   1. BuildArtifactActivity       |
                                             |   2. SOC2PolicyCheckActivity     |
                                             |   3. DeployStagingActivity       |
                                             |   4. Manual Approval Signal      |
                                             |   5. RolloutProductionActivity   |
                                             |   *  RollbackActivity (comp.)    |
                                             +----------------------------------+
```

## Temporal Reliability Guarantees

- **Durable Execution & Determinism:** All state transitions use `workflow.Now(ctx)`, `workflow.SetQueryHandler("release_state", ...)`, and Temporal `Selector` over signal channels (`manual_approval`, `cancel_release`) and `workflow.NewTimer(ctx, approvalTimeout)`.
- **Retries & Non-Retryable Policy Failures:** Activities use exponential backoff (`InitialInterval: 1s`, `BackoffCoefficient: 2.0`, `MaximumAttempts: 3`). SOC2 policy violations return `temporal.NewNonRetryableApplicationError` (`SOC2PolicyViolation`) so invalid releases fail fast without pointless retries.
- **Heartbeats & Timeouts:** `BuildArtifactActivity`, `DeployStagingActivity`, `RolloutProductionActivity`, and `RollbackActivity` emit `activity.RecordHeartbeat` updates with `HeartbeatTimeout: 30s` and `StartToCloseTimeout: 2m`.
- **Automated Compensation (Saga Rollback):** Production rollout failure, manual rejection, approval timeout, or cancellation triggers `RollbackActivity` and records a `CC7.4` `ROLLED_BACK` audit event.

## SOC2 Type II Security Decisions

- **CC8.1 Change Management:** Enforces valid 7–40 hex commit SHA, semantic version (`vX.Y.Z`), and requester identity.
- **CC7.1 Artifact Integrity & Vulnerability Gate:** Verifies `sha256:` digest format, Cosign signature (`signed_by_cosign`), attached SBOM (`sbom_attached`), and zero critical/high CVEs.
- **CC6.3 Separation of Duties:** `ValidateSeparationOfDuties` blocks self-approval (`approver == requested_by`) inside the Temporal workflow signal handler and logs denied attempts.
- **Tamper-Evident Audit Log (`AuditStore`):** Every workflow event is appended with a SHA-256 hash chaining `PrevHash | EventID | Timestamp | WorkflowID | Actor | Action | ControlID | Outcome | Details`, verifiable via `GET /api/v1/audit/verify`.

## Local Quick Start

### Full Stack via Docker Compose

```bash
docker compose up --build
```

- **Next.js Control Plane UI:** `http://localhost:3000`
- **Go API & Health:** `http://localhost:8080/healthz`
- **Prometheus Metrics:** `http://localhost:8080/metrics` (Prometheus UI at `http://localhost:9090`)
- **Temporal Web UI:** `http://localhost:8081`

### Local Development & Verification

```bash
# Go backend & Temporal workflow tests
go vet ./...
go test -v -race -cover ./...

# TypeScript UI typecheck, tests, and production build
cd web
npm ci
npm run typecheck
npm test
npm run build
```

## Packaging & GitOps

- **Multi-stage Dockerfiles:** Root `Dockerfile` (non-root Alpine Go binary) and `web/Dockerfile` (Next.js standalone).
- **GoReleaser:** `.goreleaser.yaml` for cross-platform release artifacts and SHA-256 checksums.
- **CI:** `.github/workflows/ci.yml` running `go vet`, `go test -race`, `tsc --noEmit`, Vitest, and `next build`.
- **Kubernetes / Helm / Argo / Grafana:** `deploy/helm/temporal-release-orchestrator/`, `deploy/argo/release-promotion-workflow.yaml`, and `deploy/grafana/temporal-release-dashboard.json`.
