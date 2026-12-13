// pages/sbom/sbomTabState.ts
// URL query-param state, tab definitions, and pure formatting helpers for the
// 3-tab SBOM & Attestations Workbench (#12782).

import type { SbomInventoryDimension } from "../../api/sbomWorkbench";

export type SbomWorkbenchTab = "subjects" | "attachments" | "components";

export const SBOM_WORKBENCH_TABS: readonly {
  readonly id: SbomWorkbenchTab;
  readonly label: string;
}[] = [
  { id: "subjects", label: "Subjects & Provenance" },
  { id: "attachments", label: "Attachments Explorer" },
  { id: "components", label: "SBOM Components" },
];

export const SBOM_GROUP_BY_OPTIONS: readonly {
  readonly id: SbomInventoryDimension;
  readonly label: string;
}[] = [
  { id: "subject_digest", label: "Subject digest" },
  { id: "attachment_status", label: "Attachment status" },
  { id: "artifact_kind", label: "Artifact kind" },
];

export const SBOM_STATUS_OPTIONS: readonly {
  readonly label: string;
  readonly value: string;
}[] = [
  { value: "", label: "All statuses" },
  { value: "attached_verified", label: "Attached (verified)" },
  { value: "attached_unverified", label: "Attached (unverified)" },
  { value: "attached_parse_only", label: "Attached (parse only)" },
  { value: "subject_mismatch", label: "Subject mismatch" },
  { value: "ambiguous_subject", label: "Ambiguous subject" },
  { value: "unknown_subject", label: "Unknown subject" },
  { value: "unparseable", label: "Unparseable" },
];

export const SBOM_ARTIFACT_KIND_OPTIONS: readonly {
  readonly label: string;
  readonly value: string;
}[] = [
  { value: "", label: "All kinds" },
  { value: "sbom", label: "SBOM" },
  { value: "attestation", label: "Attestation" },
];

export interface SbomQueryState {
  readonly artifactKind: string;
  readonly attachmentStatus: string;
  readonly documentDigest: string;
  readonly documentId: string;
  readonly ecosystem: string;
  readonly groupBy: SbomInventoryDimension;
  readonly license: string;
  readonly limit: string;
  readonly packageName: string;
  readonly purl: string;
  readonly repositoryId: string;
  readonly scopeId: string;
  readonly serviceId: string;
  readonly subjectDigest: string;
  readonly tab: SbomWorkbenchTab;
  readonly version: string;
  readonly workloadId: string;
}

const VALID_TABS = new Set<string>(SBOM_WORKBENCH_TABS.map((t) => t.id));

export function tabFromSearch(params: URLSearchParams): SbomWorkbenchTab {
  const raw = (params.get("tab") ?? "").trim().toLowerCase();
  return VALID_TABS.has(raw) ? (raw as SbomWorkbenchTab) : "subjects";
}

function groupByFromSearch(params: URLSearchParams): SbomInventoryDimension {
  const raw = (params.get("group_by") ?? "").trim();
  if (raw === "attachment_status" || raw === "artifact_kind") return raw;
  return "subject_digest";
}

export function queryStateFromSearch(params: URLSearchParams): SbomQueryState {
  return {
    tab: tabFromSearch(params),
    groupBy: groupByFromSearch(params),
    subjectDigest: (params.get("subject_digest") ?? "").trim(),
    documentId: (params.get("document_id") ?? "").trim(),
    documentDigest: (params.get("document_digest") ?? "").trim(),
    repositoryId: (params.get("repository_id") ?? "").trim(),
    workloadId: (params.get("workload_id") ?? "").trim(),
    serviceId: (params.get("service_id") ?? "").trim(),
    attachmentStatus: (params.get("attachment_status") ?? "").trim(),
    artifactKind: (params.get("artifact_kind") ?? "").trim(),
    packageName: (params.get("package_name") ?? "").trim(),
    ecosystem: (params.get("ecosystem") ?? "").trim(),
    version: (params.get("version") ?? "").trim(),
    license: (params.get("license") ?? "").trim(),
    purl: (params.get("purl") ?? "").trim(),
    scopeId: (params.get("scope_id") ?? "").trim(),
    limit: (params.get("limit") ?? "50").trim() || "50",
  };
}

export function buildSbomSearchParams(
  current: URLSearchParams,
  patch: Readonly<Record<string, string | null | undefined>>,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const [key, value] of Object.entries(patch)) {
    const trimmed = (value ?? "").trim();
    if (
      trimmed === "" ||
      (key === "tab" && trimmed === "subjects") ||
      (key === "group_by" && trimmed === "subject_digest") ||
      (key === "limit" && trimmed === "50")
    ) {
      next.delete(key);
    } else {
      next.set(key, trimmed);
    }
  }
  return next;
}

export function clampSbomLimit(raw: string, fallback = 50, max = 200): number {
  const parsed = Number(raw.trim());
  if (!Number.isFinite(parsed)) return fallback;
  return Math.max(1, Math.min(max, Math.trunc(parsed)));
}

export function hasAttachmentScopeAnchor(query: SbomQueryState): boolean {
  return Boolean(
    query.subjectDigest ||
    query.documentId ||
    query.documentDigest ||
    query.repositoryId ||
    query.workloadId ||
    query.serviceId,
  );
}

export function shortDigest(value: string): string {
  if (value.length <= 24) return value;
  return `${value.slice(0, 19)}…${value.slice(-6)}`;
}

export function statusTone(status: string): "teal" | "warn" | "crit" | "neutral" {
  if (status === "attached_verified") return "teal";
  if (status === "attached_unverified" || status === "attached_parse_only") return "warn";
  if (status === "unparseable" || status === "subject_mismatch") return "crit";
  return "neutral";
}

// Reducer-owned service_ids often carry a leading "service:" entity prefix;
// /service-report/:name resolves bare service names.
export function stripServicePrefix(raw: string): string {
  const trimmed = raw.trim();
  if (trimmed.startsWith("service:")) return trimmed.slice("service:".length).trim();
  return trimmed;
}

export function isUnknownBucket(value: string): boolean {
  const norm = value.trim().toLowerCase();
  return norm === "" || norm === "unknown";
}
