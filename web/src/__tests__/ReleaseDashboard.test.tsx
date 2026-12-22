import React from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ReleaseDashboard } from "@/components/ReleaseDashboard";
import * as api from "@/lib/api";
import type { AuditEvent, ReleaseState } from "@/lib/types";

vi.mock("@/lib/api");

const mockRelease: ReleaseState = {
  workflow_id: "release-edge-sensor-api-v2.4.1-1234abcd",
  run_id: "run-999",
  request: {
    service_name: "edge-sensor-api",
    version: "v2.4.1",
    commit_sha: "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0",
    environment: "production",
    requested_by: "kishan@corp.dev",
    require_approval: true,
  },
  current_stage: "manual_approval",
  status: "waiting_approval",
  stages: [
    { stage: "build", status: "succeeded", attempt: 1, message: "Built image" },
    { stage: "soc2_policy_check", status: "succeeded", attempt: 1, message: "SOC2 passed" },
    { stage: "staging_deploy", status: "succeeded", attempt: 1, message: "Staging healthy" },
    { stage: "manual_approval", status: "waiting_approval", attempt: 0, message: "Awaiting approval" },
    { stage: "prod_rollout", status: "pending", attempt: 0 },
  ],
  artifact: {
    image_ref: "ghcr.io/kishanr-dev/edge-sensor-api:v2.4.1",
    digest: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    sbom_attached: true,
    signed_by_cosign: true,
    critical_cves: 0,
    high_cves: 0,
    built_at: "2026-12-22T08:00:00Z",
  },
  created_at: "2026-12-22T08:00:00Z",
  updated_at: "2026-12-22T08:01:00Z",
};

const mockAudit: AuditEvent[] = [
  {
    event_id: "ev-1",
    timestamp: "2026-12-22T08:00:01Z",
    workflow_id: mockRelease.workflow_id,
    actor: "policy-engine",
    action: "soc2_policy_check",
    control_id: "CC7.1",
    outcome: "PASSED",
    details: "0 CVEs",
    prev_hash: "GENESIS",
    hash: "abcdef1234567890abcdef1234567890",
  },
];

describe("ReleaseDashboard", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    vi.mocked(api.fetchReleases).mockResolvedValue([mockRelease]);
    vi.mocked(api.fetchAuditEvents).mockResolvedValue(mockAudit);
    vi.mocked(api.approveRelease).mockResolvedValue();
    vi.mocked(api.triggerRelease).mockResolvedValue(mockRelease);
    vi.mocked(api.verifyAuditChain).mockResolvedValue({
      valid: true,
      event_count: 1,
    });
  });

  it("renders workflow timeline, artifact metadata, and SOC2 audit log", async () => {
    render(<ReleaseDashboard />);

    expect(await screen.findByText(/edge-sensor-api \(v2.4.1\)/i)).toBeInTheDocument();
    expect(screen.getByText(/1\. Build Artifact/i)).toBeInTheDocument();
    expect(screen.getByText(/2\. SOC2 Policy Gate/i)).toBeInTheDocument();
    expect(screen.getByText(/soc2_policy_check/i)).toBeInTheDocument();
  });

  it("sends manual approval signal when Approve button is clicked", async () => {
    render(<ReleaseDashboard />);
    const approveBtn = await screen.findByRole("button", {
      name: /Approve Production Rollout/i,
    });
    fireEvent.click(approveBtn);

    await waitFor(() => {
      expect(api.approveRelease).toHaveBeenCalledWith(
        mockRelease.workflow_id,
        expect.objectContaining({
          approved: true,
          approver: "sre-lead@corp.dev",
        })
      );
    });
  });

  it("triggers a new release workflow from the form", async () => {
    render(<ReleaseDashboard />);
    const submitBtn = await screen.findByRole("button", {
      name: /Start Release Pipeline/i,
    });
    fireEvent.click(submitBtn);

    await waitFor(() => {
      expect(api.triggerRelease).toHaveBeenCalledWith(
        expect.objectContaining({
          service_name: "edge-sensor-api",
          version: "v2.4.1",
        })
      );
    });
  });

  it("verifies the SHA-256 audit chain on button click", async () => {
    render(<ReleaseDashboard />);
    const verifyBtn = await screen.findByRole("button", {
      name: /Verify Audit Chain/i,
    });
    fireEvent.click(verifyBtn);

    expect(await screen.findByText(/VALID \(1 events verified\)/i)).toBeInTheDocument();
  });
});
