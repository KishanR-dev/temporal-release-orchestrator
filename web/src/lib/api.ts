import type {
  ApprovalSignal,
  AuditEvent,
  AuditVerifyResult,
  ReleaseRequest,
  ReleaseState,
} from "./types";

const API_BASE =
  process.env.NEXT_PUBLIC_API_URL ?? "http://localhost:8080";

async function requestJSON<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${API_BASE}${path}`, {
    ...init,
    headers: {
      "Content-Type": "application/json",
      ...(init?.headers ?? {}),
    },
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error ?? `HTTP ${res.status}`);
  }
  return data as T;
}

export async function fetchReleases(): Promise<ReleaseState[]> {
  const data = await requestJSON<{ releases: ReleaseState[] }>(
    "/api/v1/releases"
  );
  return data.releases ?? [];
}

export async function triggerRelease(
  payload: ReleaseRequest
): Promise<ReleaseState> {
  return requestJSON<ReleaseState>("/api/v1/releases", {
    method: "POST",
    body: JSON.stringify(payload),
  });
}

export async function approveRelease(
  workflowId: string,
  signal: ApprovalSignal
): Promise<void> {
  await requestJSON(`/api/v1/releases/${encodeURIComponent(workflowId)}/approve`, {
    method: "POST",
    body: JSON.stringify(signal),
  });
}

export async function cancelRelease(
  workflowId: string,
  canceledBy: string,
  reason: string
): Promise<void> {
  await requestJSON(`/api/v1/releases/${encodeURIComponent(workflowId)}/cancel`, {
    method: "POST",
    body: JSON.stringify({ canceled_by: canceledBy, reason }),
  });
}

export async function fetchAuditEvents(
  workflowId?: string
): Promise<AuditEvent[]> {
  const query = workflowId
    ? `?workflow_id=${encodeURIComponent(workflowId)}`
    : "";
  const data = await requestJSON<{ events: AuditEvent[] }>(
    `/api/v1/audit${query}`
  );
  return data.events ?? [];
}

export async function verifyAuditChain(): Promise<AuditVerifyResult> {
  return requestJSON<AuditVerifyResult>("/api/v1/audit/verify");
}
