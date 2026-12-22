"use client";

import React, { useCallback, useEffect, useState } from "react";
import {
  approveRelease,
  cancelRelease,
  fetchAuditEvents,
  fetchReleases,
  triggerRelease,
  verifyAuditChain,
} from "@/lib/api";
import type {
  AuditEvent,
  AuditVerifyResult,
  ReleaseRequest,
  ReleaseState,
} from "@/lib/types";

const STAGE_LABELS: Record<string, string> = {
  build: "1. Build Artifact",
  soc2_policy_check: "2. SOC2 Policy Gate",
  staging_deploy: "3. Staging Deploy",
  manual_approval: "4. Manual Approval",
  prod_rollout: "5. Prod Rollout",
  rollback: "Rollback Compensation",
};

export function ReleaseDashboard() {
  const [releases, setReleases] = useState<ReleaseState[]>([]);
  const [selectedId, setSelectedId] = useState<string>("");
  const [auditEvents, setAuditEvents] = useState<AuditEvent[]>([]);
  const [verifyResult, setVerifyResult] = useState<AuditVerifyResult | null>(null);
  const [approver, setApprover] = useState("sre-lead@corp.dev");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const [form, setForm] = useState<ReleaseRequest>({
    service_name: "edge-sensor-api",
    version: "v2.4.1",
    commit_sha: "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0",
    environment: "production",
    requested_by: "kishan@corp.dev",
    require_approval: true,
    simulate_failure_stage: "",
  });

  const refresh = useCallback(async () => {
    try {
      const [relList, events] = await Promise.all([
        fetchReleases(),
        fetchAuditEvents(),
      ]);
      setReleases(relList);
      setAuditEvents(events);
      if (relList.length > 0 && !selectedId) {
        setSelectedId(relList[0].workflow_id);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : "Failed to load releases");
    }
  }, [selectedId]);

  useEffect(() => {
    void refresh();
    const timer = setInterval(() => {
      void refresh();
    }, 3000);
    return () => clearInterval(timer);
  }, [refresh]);

  const selectedRelease =
    releases.find((r) => r.workflow_id === selectedId) ?? releases[0] ?? null;

  async function handleTrigger(e: React.FormEvent) {
    e.preventDefault();
    setSubmitting(true);
    setError(null);
    try {
      const created = await triggerRelease(form);
      setSelectedId(created.workflow_id);
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Trigger failed");
    } finally {
      setSubmitting(false);
    }
  }

  async function handleApproval(approved: boolean) {
    if (!selectedRelease) return;
    setError(null);
    try {
      await approveRelease(selectedRelease.workflow_id, {
        approved,
        approver,
        comment: approved ? "Approved via Control Plane UI" : "Rejected via Control Plane UI",
      });
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Signal failed");
    }
  }

  async function handleCancel() {
    if (!selectedRelease) return;
    setError(null);
    try {
      await cancelRelease(
        selectedRelease.workflow_id,
        approver || "operator",
        "Canceled by operator"
      );
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Cancel failed");
    }
  }

  async function handleVerifyChain() {
    setError(null);
    try {
      const res = await verifyAuditChain();
      setVerifyResult(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Verification failed");
    }
  }

  return (
    <main className="container">
      <header className="header">
        <div>
          <h1 style={{ margin: 0, fontSize: "1.45rem" }}>
            Temporal Release Orchestrator
          </h1>
          <p style={{ margin: "0.25rem 0 0", color: "var(--muted)", fontSize: "0.88rem" }}>
            Durable CI/CD Promotion, SOC2 Compliance Gates &amp; Immutable Audit Trail
          </p>
        </div>
        <div style={{ display: "flex", gap: "0.5rem" }}>
          <button type="button" className="btn btn-secondary" onClick={() => void refresh()}>
            Refresh
          </button>
          <button type="button" className="btn btn-primary" onClick={() => void handleVerifyChain()}>
            Verify Audit Chain
          </button>
        </div>
      </header>

      {error && (
        <div className="card" role="alert" style={{ borderColor: "var(--danger)", color: "#fca5a5" }}>
          {error}
        </div>
      )}

      {verifyResult && (
        <div
          className="card"
          style={{
            borderColor: verifyResult.valid ? "var(--success)" : "var(--danger)",
          }}
        >
          <strong>SHA-256 Audit Chain:</strong>{" "}
          {verifyResult.valid
            ? `VALID (${verifyResult.event_count} events verified)`
            : `BROKEN (${verifyResult.error ?? "tamper detected"})`}
        </div>
      )}

      <div className="grid">
        <section>
          <div className="card">
            <h2>Trigger Release Workflow</h2>
            <form onSubmit={(e) => void handleTrigger(e)}>
              <div className="field">
                <label htmlFor="service_name">Service Name</label>
                <input
                  id="service_name"
                  value={form.service_name}
                  onChange={(e) => setForm({ ...form, service_name: e.target.value })}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="version">Version (Semver)</label>
                <input
                  id="version"
                  value={form.version}
                  onChange={(e) => setForm({ ...form, version: e.target.value })}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="commit_sha">Commit SHA</label>
                <input
                  id="commit_sha"
                  value={form.commit_sha}
                  onChange={(e) => setForm({ ...form, commit_sha: e.target.value })}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="requested_by">Requested By</label>
                <input
                  id="requested_by"
                  value={form.requested_by}
                  onChange={(e) => setForm({ ...form, requested_by: e.target.value })}
                  required
                />
              </div>
              <div className="field">
                <label htmlFor="environment">Target Environment</label>
                <select
                  id="environment"
                  value={form.environment}
                  onChange={(e) => setForm({ ...form, environment: e.target.value })}
                >
                  <option value="production">production</option>
                  <option value="staging">staging</option>
                </select>
              </div>
              <div className="field">
                <label htmlFor="simulate_failure">Failure Injection (Demo)</label>
                <select
                  id="simulate_failure"
                  value={form.simulate_failure_stage}
                  onChange={(e) =>
                    setForm({ ...form, simulate_failure_stage: e.target.value })
                  }
                >
                  <option value="">None (Happy Path)</option>
                  <option value="soc2_policy_check">SOC2 Policy Gate Failure</option>
                  <option value="prod_rollout">Prod Rollout Failure (Auto-Rollback)</option>
                </select>
              </div>
              <div className="field" style={{ display: "flex", alignItems: "center", gap: "0.5rem" }}>
                <input
                  id="require_approval"
                  type="checkbox"
                  style={{ width: "auto" }}
                  checked={form.require_approval}
                  onChange={(e) =>
                    setForm({ ...form, require_approval: e.target.checked })
                  }
                />
                <label htmlFor="require_approval" style={{ margin: 0 }}>
                  Require Manual Prod Approval (CC6.3)
                </label>
              </div>
              <button
                type="submit"
                className="btn btn-primary"
                style={{ width: "100%" }}
                disabled={submitting}
              >
                {submitting ? "Starting Workflow..." : "Start Release Pipeline"}
              </button>
            </form>
          </div>

          <div className="card">
            <h2>Recent Workflows ({releases.length})</h2>
            {releases.length === 0 ? (
              <p style={{ color: "var(--muted)", fontSize: "0.85rem" }}>
                No workflows started yet.
              </p>
            ) : (
              <div style={{ display: "flex", flexDirection: "column", gap: "0.5rem" }}>
                {releases.map((rel) => (
                  <button
                    key={rel.workflow_id}
                    type="button"
                    onClick={() => setSelectedId(rel.workflow_id)}
                    className="btn btn-secondary"
                    style={{
                      textAlign: "left",
                      borderColor:
                        selectedRelease?.workflow_id === rel.workflow_id
                          ? "var(--accent)"
                          : "var(--border)",
                    }}
                  >
                    <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                      <strong>
                        {rel.request.service_name} {rel.request.version}
                      </strong>
                      <span className={`badge badge-${rel.status}`}>{rel.status}</span>
                    </div>
                    <div className="mono" style={{ color: "var(--muted)", marginTop: "0.2rem" }}>
                      {rel.workflow_id}
                    </div>
                  </button>
                ))}
              </div>
            )}
          </div>
        </section>

        <section>
          {selectedRelease ? (
            <div className="card">
              <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", flexWrap: "wrap", gap: "0.5rem" }}>
                <div>
                  <h2 style={{ marginBottom: "0.2rem" }}>
                    {selectedRelease.request.service_name} ({selectedRelease.request.version})
                  </h2>
                  <div className="mono" style={{ color: "var(--muted)" }}>
                    Workflow: {selectedRelease.workflow_id} | Commit:{" "}
                    {selectedRelease.request.commit_sha.slice(0, 8)}
                  </div>
                </div>
                <span className={`badge badge-${selectedRelease.status}`}>
                  {selectedRelease.status}
                </span>
              </div>

              <h3 style={{ marginTop: "1rem", marginBottom: "0.5rem" }}>
                Temporal Stage Timeline
              </h3>
              <div className="timeline">
                {(selectedRelease.stages ?? []).map((st) => (
                  <div key={st.stage} className="stage-pill">
                    <div style={{ fontSize: "0.8rem", fontWeight: 600 }}>
                      {STAGE_LABELS[st.stage] ?? st.stage}
                    </div>
                    <div style={{ marginTop: "0.3rem" }}>
                      <span className={`badge badge-${st.status}`}>{st.status}</span>
                    </div>
                    {st.message && (
                      <div style={{ fontSize: "0.75rem", color: "var(--muted)", marginTop: "0.25rem" }}>
                        {st.message}
                      </div>
                    )}
                  </div>
                ))}
              </div>

              {selectedRelease.status === "waiting_approval" && (
                <div
                  style={{
                    marginTop: "1rem",
                    padding: "0.9rem",
                    borderRadius: "8px",
                    border: "1px solid var(--warning)",
                    background: "rgba(245, 158, 11, 0.08)",
                  }}
                >
                  <strong>Manual Approval Gate (SOC2 CC6.3)</strong>
                  <div style={{ display: "flex", gap: "0.5rem", marginTop: "0.6rem", flexWrap: "wrap" }}>
                    <input
                      aria-label="Approver Identity"
                      value={approver}
                      onChange={(e) => setApprover(e.target.value)}
                      placeholder="approver@corp.dev"
                      style={{
                        padding: "0.45rem 0.65rem",
                        borderRadius: "6px",
                        border: "1px solid var(--border)",
                        background: "var(--surface)",
                        color: "var(--text)",
                      }}
                    />
                    <button
                      type="button"
                      className="btn btn-success"
                      onClick={() => void handleApproval(true)}
                    >
                      Approve Production Rollout
                    </button>
                    <button
                      type="button"
                      className="btn btn-danger"
                      onClick={() => void handleApproval(false)}
                    >
                      Reject &amp; Rollback
                    </button>
                    <button
                      type="button"
                      className="btn btn-secondary"
                      onClick={() => void handleCancel()}
                    >
                      Cancel Workflow
                    </button>
                  </div>
                </div>
              )}

              {selectedRelease.artifact && (
                <div style={{ marginTop: "1rem", paddingTop: "0.75rem", borderTop: "1px solid var(--border)" }}>
                  <h3>Artifact Provenance</h3>
                  <div className="mono" style={{ color: "var(--muted)" }}>
                    Image: {selectedRelease.artifact.image_ref}
                    <br />
                    Digest: {selectedRelease.artifact.digest}
                    <br />
                    Cosign Signed: {String(selectedRelease.artifact.signed_by_cosign)} | SBOM:{" "}
                    {String(selectedRelease.artifact.sbom_attached)} | Critical CVEs:{" "}
                    {selectedRelease.artifact.critical_cves}
                  </div>
                </div>
              )}
            </div>
          ) : (
            <div className="card">
              <h2>Pipeline Inspector</h2>
              <p style={{ color: "var(--muted)" }}>
                Trigger a release workflow on the left to inspect live Temporal stage execution.
              </p>
            </div>
          )}

          <div className="card">
            <h2>Immutable SOC2 Audit Log ({auditEvents.length})</h2>
            <div style={{ overflowX: "auto" }}>
              <table>
                <thead>
                  <tr>
                    <th>Control</th>
                    <th>Action</th>
                    <th>Actor</th>
                    <th>Outcome</th>
                    <th>Hash (Prefix)</th>
                  </tr>
                </thead>
                <tbody>
                  {auditEvents.length === 0 ? (
                    <tr>
                      <td colSpan={5} style={{ color: "var(--muted)" }}>
                        No audit events recorded yet.
                      </td>
                    </tr>
                  ) : (
                    auditEvents.map((ev) => (
                      <tr key={ev.event_id}>
                        <td>{ev.control_id}</td>
                        <td>{ev.action}</td>
                        <td>{ev.actor}</td>
                        <td>{ev.outcome}</td>
                        <td className="mono">{ev.hash.slice(0, 14)}...</td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </section>
      </div>
    </main>
  );
}
