// api/demoSbomFixtures.ts
// Wire-faithful demo router handler for all 4 Go supply-chain SBOM endpoints
// (#12782), mirroring Go validation, bounds, filter semantics, offset/keyset
// pagination, and filter-bound base64url component cursors.

import { demoSbomComponentRows, type DemoSbomComponentWireRow } from "./demoSbomComponentData";
import { demoSbomAttachmentRows, type DemoSbomAttachmentWireRow } from "./demoSbomData";
import {
  SBOM_ARTIFACT_KINDS,
  SBOM_ATTACHMENT_STATUSES,
  SBOM_INVENTORY_DIMENSIONS,
} from "./sbomWorkbenchTypes";

const ATTACHMENTS_PATH = "/api/v0/supply-chain/sbom-attestations/attachments";
const ATTACHMENTS_COUNT_PATH = "/api/v0/supply-chain/sbom-attestations/attachments/count";
const ATTACHMENTS_INVENTORY_PATH = "/api/v0/supply-chain/sbom-attestations/attachments/inventory";
const COMPONENTS_PATH = "/api/v0/supply-chain/sbom-components";

const VALID_STATUSES = new Set<string>(SBOM_ATTACHMENT_STATUSES);
const VALID_ARTIFACT_KINDS = new Set<string>(SBOM_ARTIFACT_KINDS);
const VALID_DIMENSIONS = new Set<string>(SBOM_INVENTORY_DIMENSIONS);

const LIST_MAX_LIMIT = 200;
const AGG_DEFAULT_LIMIT = 100;
const AGG_MAX_LIMIT = 500;
const AGG_MAX_OFFSET = 10000;
const COMP_DEFAULT_LIMIT = 50;
const COMP_MAX_LIMIT = 200;

export type DemoSbomResult =
  | { readonly capability: string; readonly data: unknown; readonly ok: true }
  | { readonly capability: string; readonly detail: string; readonly ok: false };

function q(params: URLSearchParams, key: string): string {
  return (params.get(key) ?? "").trim();
}

function firstQ(params: URLSearchParams, ...keys: readonly string[]): string {
  for (const key of keys) {
    const val = q(params, key);
    if (val !== "") return val;
  }
  return "";
}

function parseStrictInt(raw: string): number | null {
  if (!/^-?\d+$/.test(raw)) return null;
  const parsed = Number(raw);
  return Number.isSafeInteger(parsed) ? parsed : null;
}

interface AttachmentFilter {
  readonly artifactKind: string;
  readonly attachmentStatus: string;
  readonly documentDigest: string;
  readonly documentId: string;
  readonly repositoryId: string;
  readonly serviceId: string;
  readonly subjectDigest: string;
  readonly workloadId: string;
}

function readAttachmentFilter(
  params: URLSearchParams,
  allowDigestAlias: boolean,
): AttachmentFilter {
  return {
    subjectDigest: allowDigestAlias
      ? firstQ(params, "subject_digest", "digest")
      : q(params, "subject_digest"),
    documentId: q(params, "document_id"),
    documentDigest: q(params, "document_digest"),
    repositoryId: q(params, "repository_id"),
    workloadId: q(params, "workload_id"),
    serviceId: q(params, "service_id"),
    attachmentStatus: q(params, "attachment_status"),
    artifactKind: q(params, "artifact_kind"),
  };
}

function validateAggregateEnums(filter: AttachmentFilter): string | null {
  if (filter.attachmentStatus !== "" && !VALID_STATUSES.has(filter.attachmentStatus)) {
    return "attachment_status must be one of attached_verified, attached_unverified, attached_parse_only, subject_mismatch, ambiguous_subject, unknown_subject, unparseable";
  }
  if (filter.artifactKind !== "" && !VALID_ARTIFACT_KINDS.has(filter.artifactKind)) {
    return "artifact_kind must be one of sbom, attestation";
  }
  return null;
}

function matchesRepoSelector(ids: readonly string[], query: string): boolean {
  if (ids.includes(query)) return true;
  const bare = query.replace(/^repository:/, "");
  return ids.some((id) => id === `repository:${bare}` || id.endsWith(`/${bare}`));
}

function matchesServiceSelector(ids: readonly string[], query: string): boolean {
  if (ids.includes(query)) return true;
  const bare = query.replace(/^service:/, "");
  return ids.some((id) => id === bare || id === `service:${bare}`);
}

function filterAttachments(
  rows: readonly DemoSbomAttachmentWireRow[],
  f: AttachmentFilter,
): readonly DemoSbomAttachmentWireRow[] {
  return rows.filter((r) => {
    if (f.subjectDigest !== "" && r.subject_digest !== f.subjectDigest) return false;
    if (f.documentId !== "" && r.document_id !== f.documentId) return false;
    if (f.documentDigest !== "" && r.document_digest !== f.documentDigest) return false;
    if (f.repositoryId !== "" && !matchesRepoSelector(r.repository_ids, f.repositoryId)) {
      return false;
    }
    if (f.workloadId !== "" && !r.workload_ids.includes(f.workloadId)) return false;
    if (f.serviceId !== "" && !matchesServiceSelector(r.service_ids, f.serviceId)) return false;
    if (f.attachmentStatus !== "" && r.attachment_status !== f.attachmentStatus) return false;
    if (f.artifactKind !== "" && r.artifact_kind !== f.artifactKind) return false;
    return true;
  });
}

function buildScopeMap(f: AttachmentFilter): Record<string, string> {
  const out: Record<string, string> = {};
  if (f.subjectDigest !== "") out.subject_digest = f.subjectDigest;
  if (f.documentId !== "") out.document_id = f.documentId;
  if (f.documentDigest !== "") out.document_digest = f.documentDigest;
  if (f.repositoryId !== "") out.repository_id = f.repositoryId;
  if (f.workloadId !== "") out.workload_id = f.workloadId;
  if (f.serviceId !== "") out.service_id = f.serviceId;
  if (f.attachmentStatus !== "") out.attachment_status = f.attachmentStatus;
  if (f.artifactKind !== "") out.artifact_kind = f.artifactKind;
  return out;
}

function handleCount(params: URLSearchParams): DemoSbomResult {
  const capability = "supply_chain.sbom_attestation_attachments.aggregate";
  const filter = readAttachmentFilter(params, false);
  const invalid = validateAggregateEnums(filter);
  if (invalid !== null) return { ok: false, capability, detail: invalid };
  const matched = filterAttachments(demoSbomAttachmentRows, filter);
  const byStatus: Record<string, number> = {};
  const byKind: Record<string, number> = {};
  for (const row of matched) {
    byStatus[row.attachment_status] = (byStatus[row.attachment_status] ?? 0) + 1;
    byKind[row.artifact_kind] = (byKind[row.artifact_kind] ?? 0) + 1;
  }
  return {
    ok: true,
    capability,
    data: {
      total_attachments: matched.length,
      by_attachment_status: byStatus,
      by_artifact_kind: byKind,
      scope: buildScopeMap(filter),
    },
  };
}

function handleInventory(params: URLSearchParams): DemoSbomResult {
  const capability = "supply_chain.sbom_attestation_attachments.aggregate";
  const dimension = q(params, "group_by") || "attachment_status";
  if (!VALID_DIMENSIONS.has(dimension)) {
    return {
      ok: false,
      capability,
      detail: "group_by must be one of attachment_status, artifact_kind, subject_digest",
    };
  }
  const rawLimit = q(params, "limit");
  let limit = AGG_DEFAULT_LIMIT;
  if (rawLimit !== "") {
    const parsed = parseStrictInt(rawLimit);
    if (parsed === null || parsed < 1) {
      return { ok: false, capability, detail: "limit must be a positive integer" };
    }
    if (parsed > AGG_MAX_LIMIT) return { ok: false, capability, detail: "limit exceeds maximum" };
    limit = parsed;
  }
  const rawOffset = q(params, "offset");
  let offset = 0;
  if (rawOffset !== "") {
    const parsed = parseStrictInt(rawOffset);
    if (parsed === null || parsed < 0) {
      return { ok: false, capability, detail: "offset must be a non-negative integer" };
    }
    if (parsed > AGG_MAX_OFFSET) return { ok: false, capability, detail: "offset exceeds maximum" };
    offset = parsed;
  }
  const filter = readAttachmentFilter(params, false);
  const invalid = validateAggregateEnums(filter);
  if (invalid !== null) return { ok: false, capability, detail: invalid };

  const matched = filterAttachments(demoSbomAttachmentRows, filter);
  const counts = new Map<string, number>();
  for (const row of matched) {
    const val =
      dimension === "subject_digest"
        ? row.subject_digest
        : dimension === "artifact_kind"
          ? row.artifact_kind
          : row.attachment_status;
    counts.set(val, (counts.get(val) ?? 0) + 1);
  }
  const allBuckets = Array.from(counts.entries())
    .map(([value, count]) => ({ dimension, value, count }))
    .sort((a, b) => b.count - a.count || a.value.localeCompare(b.value));
  const slice = allBuckets.slice(offset, offset + limit + 1);
  const truncated = slice.length > limit;
  const buckets = truncated ? slice.slice(0, limit) : slice;
  const nextOffset = truncated && offset + limit <= AGG_MAX_OFFSET ? offset + limit : null;
  return {
    ok: true,
    capability,
    data: {
      buckets,
      count: buckets.length,
      limit,
      offset,
      group_by: dimension,
      truncated,
      next_offset: nextOffset,
      scope: buildScopeMap(filter),
    },
  };
}

function handleAttachmentsList(params: URLSearchParams): DemoSbomResult {
  const capability = "supply_chain.sbom_attestation_attachments.list";
  const rawLimit = q(params, "limit");
  if (rawLimit === "") return { ok: false, capability, detail: "limit is required" };
  const limit = parseStrictInt(rawLimit);
  if (limit === null || limit <= 0 || limit > LIST_MAX_LIMIT) {
    return { ok: false, capability, detail: `limit must be between 1 and ${LIST_MAX_LIMIT}` };
  }
  const filter = readAttachmentFilter(params, true);
  const hasScope =
    filter.subjectDigest !== "" ||
    filter.documentId !== "" ||
    filter.documentDigest !== "" ||
    filter.repositoryId !== "" ||
    filter.workloadId !== "" ||
    filter.serviceId !== "";
  if (!hasScope) {
    return {
      ok: false,
      capability,
      detail:
        "subject_digest, document_id, document_digest, repository_id, workload_id, or service_id is required",
    };
  }
  const afterId = q(params, "after_attachment_id");
  const matched = filterAttachments(demoSbomAttachmentRows, filter)
    .slice()
    .sort((a, b) =>
      a.attachment_id < b.attachment_id ? -1 : a.attachment_id > b.attachment_id ? 1 : 0,
    )
    .filter((row) => afterId === "" || row.attachment_id > afterId);
  const truncated = matched.length > limit;
  const rows = truncated ? matched.slice(0, limit) : matched;
  const last = rows[rows.length - 1];
  return {
    ok: true,
    capability,
    data: {
      attachments: rows,
      count: rows.length,
      limit,
      truncated,
      ...(truncated && last ? { next_cursor: { after_attachment_id: last.attachment_id } } : {}),
    },
  };
}

interface ComponentFilter {
  readonly ecosystem: string;
  readonly license: string;
  readonly packageName: string;
  readonly purl: string;
  readonly repositoryId: string;
  readonly scopeId: string;
  readonly subjectDigest: string;
  readonly version: string;
  readonly workloadId: string;
}

function componentFilterFingerprint(f: ComponentFilter): string {
  return JSON.stringify([
    f.purl,
    f.ecosystem,
    f.packageName,
    f.version,
    f.subjectDigest,
    f.license,
    f.repositoryId,
    f.workloadId,
    f.scopeId,
  ]);
}

function encodeComponentCursor(f: ComponentFilter, row: DemoSbomComponentWireRow): string {
  const payload = JSON.stringify({
    v: 1,
    f: componentFilterFingerprint(f),
    s: row.scope_id,
    d: row.document_id,
    k: row.component_key,
  });
  return btoa(payload).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function decodeComponentCursor(
  token: string,
  f: ComponentFilter,
): { readonly d: string; readonly k: string; readonly s: string } | null {
  try {
    const padded = token.replace(/-/g, "+").replace(/_/g, "/");
    const parsed = JSON.parse(atob(padded)) as Record<string, unknown>;
    if (
      parsed.v !== 1 ||
      parsed.f !== componentFilterFingerprint(f) ||
      typeof parsed.s !== "string" ||
      typeof parsed.d !== "string" ||
      typeof parsed.k !== "string" ||
      parsed.s === "" ||
      parsed.d === "" ||
      parsed.k === ""
    ) {
      return null;
    }
    return { s: parsed.s, d: parsed.d, k: parsed.k };
  } catch {
    return null;
  }
}

function compareCompTuple(
  a: { readonly d: string; readonly k: string; readonly s: string },
  b: { readonly d: string; readonly k: string; readonly s: string },
): number {
  return a.s.localeCompare(b.s) || a.d.localeCompare(b.d) || a.k.localeCompare(b.k);
}

function handleComponents(params: URLSearchParams): DemoSbomResult {
  const capability = "supply_chain.sbom_components.list";
  const rawLimit = q(params, "limit");
  let limit = COMP_DEFAULT_LIMIT;
  if (rawLimit !== "") {
    const parsed = parseStrictInt(rawLimit);
    if (parsed === null || parsed <= 0 || parsed > COMP_MAX_LIMIT) {
      return { ok: false, capability, detail: `limit must be between 1 and ${COMP_MAX_LIMIT}` };
    }
    limit = parsed;
  }
  const f: ComponentFilter = {
    purl: q(params, "purl"),
    ecosystem: q(params, "ecosystem"),
    packageName: q(params, "package_name"),
    version: q(params, "version"),
    subjectDigest: q(params, "subject_digest"),
    license: q(params, "license"),
    repositoryId: q(params, "repository_id"),
    workloadId: q(params, "workload_id"),
    scopeId: q(params, "scope_id"),
  };
  const rawCursor = q(params, "cursor");
  let after: { readonly d: string; readonly k: string; readonly s: string } | null = null;
  if (rawCursor !== "") {
    after = decodeComponentCursor(rawCursor, f);
    if (after === null) {
      return {
        ok: false,
        capability,
        detail: "cursor is invalid or does not match query filters; restart paging without it",
      };
    }
  }
  const matched = demoSbomComponentRows
    .filter((row) => {
      if (f.scopeId !== "" && row.scope_id !== f.scopeId) return false;
      if (f.purl !== "" && row.purl !== f.purl) return false;
      if (f.ecosystem !== "" && row.ecosystem !== f.ecosystem) return false;
      if (f.packageName !== "" && row.package_name !== f.packageName) return false;
      if (f.version !== "" && row.version !== f.version) return false;
      if (f.subjectDigest !== "" && row.subject_digest !== f.subjectDigest) return false;
      if (f.license !== "" && !row.licenses.includes(f.license)) return false;
      if (f.repositoryId !== "" && !matchesRepoSelector(row.repository_ids, f.repositoryId)) {
        return false;
      }
      if (f.workloadId !== "" && !row.workload_ids.includes(f.workloadId)) return false;
      if (
        after !== null &&
        compareCompTuple({ s: row.scope_id, d: row.document_id, k: row.component_key }, after) <= 0
      ) {
        return false;
      }
      return true;
    })
    .slice()
    .sort((a, b) =>
      compareCompTuple(
        { s: a.scope_id, d: a.document_id, k: a.component_key },
        { s: b.scope_id, d: b.document_id, k: b.component_key },
      ),
    );
  const truncated = matched.length > limit;
  const rows = truncated ? matched.slice(0, limit) : matched;
  const last = rows[rows.length - 1];
  return {
    ok: true,
    capability,
    data: {
      components: rows,
      count: rows.length,
      limit,
      truncated,
      ...(truncated && last ? { next_cursor: encodeComponentCursor(f, last) } : {}),
    },
  };
}

export function demoSbomResponse(path: string, params: URLSearchParams): DemoSbomResult | null {
  if (path === ATTACHMENTS_COUNT_PATH) return handleCount(params);
  if (path === ATTACHMENTS_INVENTORY_PATH) return handleInventory(params);
  if (path === ATTACHMENTS_PATH) return handleAttachmentsList(params);
  if (path === COMPONENTS_PATH) return handleComponents(params);
  return null;
}
