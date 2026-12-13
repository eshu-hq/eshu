// e2e/mockApiSbom.ts
// Wire-faithful Playwright route handler for all 4 Go supply-chain SBOM routes
// (#12782):
//   - GET /api/v0/supply-chain/sbom-attestations/attachments/count
//   - GET /api/v0/supply-chain/sbom-attestations/attachments/inventory
//   - GET /api/v0/supply-chain/sbom-attestations/attachments
//   - GET /api/v0/supply-chain/sbom-components

import type { Route } from "playwright";

import { MOCK_SBOM_COMPONENTS, type MockSbomComponentRow } from "./mockApiSbomComponentFixtures.ts";
import { MOCK_SBOM_ATTACHMENTS, type MockSbomAttachmentRow } from "./mockApiSbomFixtures.ts";

export interface SbomMockReply {
  readonly status: number;
  readonly body: Record<string, unknown>;
}

const VALID_STATUSES = new Set([
  "attached_verified",
  "attached_unverified",
  "attached_parse_only",
  "subject_mismatch",
  "ambiguous_subject",
  "unknown_subject",
  "unparseable",
]);
const VALID_ARTIFACT_KINDS = new Set(["sbom", "attestation"]);
const VALID_DIMENSIONS = new Set(["attachment_status", "artifact_kind", "subject_digest"]);

const LIST_MAX_LIMIT = 200;
const AGG_DEFAULT_LIMIT = 100;
const AGG_MAX_LIMIT = 500;
const AGG_MAX_OFFSET = 10000;
const COMP_DEFAULT_LIMIT = 50;
const COMP_MAX_LIMIT = 200;

function okEnvelope(data: Record<string, unknown>, capability: string): SbomMockReply {
  return {
    status: 200,
    body: {
      data,
      error: null,
      truth: {
        profile: "production",
        level: "exact",
        basis: "semantic_facts",
        capability,
        freshness: { state: "fresh" },
      },
    },
  };
}

function badRequest(detail: string): SbomMockReply {
  return { status: 400, body: { error: "Bad Request", detail } };
}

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

function readFilter(params: URLSearchParams, allowDigestAlias: boolean): AttachmentFilter {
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

function validateEnums(f: AttachmentFilter): SbomMockReply | null {
  if (f.attachmentStatus !== "" && !VALID_STATUSES.has(f.attachmentStatus)) {
    return badRequest(
      "attachment_status must be one of attached_verified, attached_unverified, attached_parse_only, subject_mismatch, ambiguous_subject, unknown_subject, unparseable",
    );
  }
  if (f.artifactKind !== "" && !VALID_ARTIFACT_KINDS.has(f.artifactKind)) {
    return badRequest("artifact_kind must be one of sbom, attestation");
  }
  return null;
}

function matchesRepo(ids: readonly string[], query: string): boolean {
  if (ids.includes(query)) return true;
  const bare = query.replace(/^repository:/, "");
  return ids.some((id) => id === `repository:${bare}` || id.endsWith(`/${bare}`));
}

function matchesService(ids: readonly string[], query: string): boolean {
  if (ids.includes(query)) return true;
  const bare = query.replace(/^service:/, "");
  return ids.some((id) => id === bare || id === `service:${bare}`);
}

function filterAttachments(
  rows: readonly MockSbomAttachmentRow[],
  f: AttachmentFilter,
): readonly MockSbomAttachmentRow[] {
  return rows.filter((r) => {
    if (f.subjectDigest !== "" && r.subject_digest !== f.subjectDigest) return false;
    if (f.documentId !== "" && r.document_id !== f.documentId) return false;
    if (f.documentDigest !== "" && r.document_digest !== f.documentDigest) return false;
    if (f.repositoryId !== "" && !matchesRepo(r.repository_ids, f.repositoryId)) return false;
    if (f.workloadId !== "" && !r.workload_ids.includes(f.workloadId)) return false;
    if (f.serviceId !== "" && !matchesService(r.service_ids, f.serviceId)) return false;
    if (f.attachmentStatus !== "" && r.attachment_status !== f.attachmentStatus) return false;
    if (f.artifactKind !== "" && r.artifact_kind !== f.artifactKind) return false;
    return true;
  });
}

function scopeMap(f: AttachmentFilter): Record<string, string> {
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

function handleCount(params: URLSearchParams): SbomMockReply {
  const f = readFilter(params, false);
  const invalid = validateEnums(f);
  if (invalid !== null) return invalid;
  const matched = filterAttachments(MOCK_SBOM_ATTACHMENTS, f);
  const byStatus: Record<string, number> = {};
  const byKind: Record<string, number> = {};
  for (const row of matched) {
    byStatus[row.attachment_status] = (byStatus[row.attachment_status] ?? 0) + 1;
    byKind[row.artifact_kind] = (byKind[row.artifact_kind] ?? 0) + 1;
  }
  return okEnvelope(
    {
      total_attachments: matched.length,
      by_attachment_status: byStatus,
      by_artifact_kind: byKind,
      scope: scopeMap(f),
    },
    "supply_chain.sbom_attestation_attachments.aggregate",
  );
}

function handleInventory(params: URLSearchParams): SbomMockReply {
  const dimension = q(params, "group_by") || "attachment_status";
  if (!VALID_DIMENSIONS.has(dimension)) {
    return badRequest("group_by must be one of attachment_status, artifact_kind, subject_digest");
  }
  const rawLimit = q(params, "limit");
  let limit = AGG_DEFAULT_LIMIT;
  if (rawLimit !== "") {
    const parsed = parseStrictInt(rawLimit);
    if (parsed === null || parsed < 1) return badRequest("limit must be a positive integer");
    if (parsed > AGG_MAX_LIMIT) return badRequest("limit exceeds maximum");
    limit = parsed;
  }
  const rawOffset = q(params, "offset");
  let offset = 0;
  if (rawOffset !== "") {
    const parsed = parseStrictInt(rawOffset);
    if (parsed === null || parsed < 0) return badRequest("offset must be a non-negative integer");
    if (parsed > AGG_MAX_OFFSET) return badRequest("offset exceeds maximum");
    offset = parsed;
  }
  const f = readFilter(params, false);
  const invalid = validateEnums(f);
  if (invalid !== null) return invalid;

  const matched = filterAttachments(MOCK_SBOM_ATTACHMENTS, f);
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
  const all = Array.from(counts.entries())
    .map(([value, count]) => ({ dimension, value, count }))
    .sort((a, b) => b.count - a.count || a.value.localeCompare(b.value));
  const slice = all.slice(offset, offset + limit + 1);
  const truncated = slice.length > limit;
  const buckets = truncated ? slice.slice(0, limit) : slice;
  const nextOffset = truncated && offset + limit <= AGG_MAX_OFFSET ? offset + limit : null;
  return okEnvelope(
    {
      buckets,
      count: buckets.length,
      limit,
      offset,
      group_by: dimension,
      truncated,
      next_offset: nextOffset,
      scope: scopeMap(f),
    },
    "supply_chain.sbom_attestation_attachments.aggregate",
  );
}

function handleAttachmentsList(params: URLSearchParams): SbomMockReply {
  const rawLimit = q(params, "limit");
  if (rawLimit === "") return badRequest("limit is required");
  const limit = parseStrictInt(rawLimit);
  if (limit === null || limit <= 0 || limit > LIST_MAX_LIMIT) {
    return badRequest(`limit must be between 1 and ${LIST_MAX_LIMIT}`);
  }
  const f = readFilter(params, true);
  const hasScope =
    f.subjectDigest !== "" ||
    f.documentId !== "" ||
    f.documentDigest !== "" ||
    f.repositoryId !== "" ||
    f.workloadId !== "" ||
    f.serviceId !== "";
  if (!hasScope) {
    return badRequest(
      "subject_digest, document_id, document_digest, repository_id, workload_id, or service_id is required",
    );
  }
  const afterId = q(params, "after_attachment_id");
  const matched = filterAttachments(MOCK_SBOM_ATTACHMENTS, f)
    .slice()
    .sort((a, b) =>
      a.attachment_id < b.attachment_id ? -1 : a.attachment_id > b.attachment_id ? 1 : 0,
    )
    .filter((row) => afterId === "" || row.attachment_id > afterId);
  const truncated = matched.length > limit;
  const rows = truncated ? matched.slice(0, limit) : matched;
  const last = rows[rows.length - 1];
  return okEnvelope(
    {
      attachments: rows,
      count: rows.length,
      limit,
      truncated,
      ...(truncated && last ? { next_cursor: { after_attachment_id: last.attachment_id } } : {}),
    },
    "supply_chain.sbom_attestation_attachments.list",
  );
}

interface CompFilter {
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

function compFingerprint(f: CompFilter): string {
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

function encodeCursor(f: CompFilter, row: MockSbomComponentRow): string {
  const raw = JSON.stringify({
    v: 1,
    f: compFingerprint(f),
    s: row.scope_id,
    d: row.document_id,
    k: row.component_key,
  });
  return Buffer.from(raw, "utf8").toString("base64url");
}

type CompTuple = { readonly d: string; readonly k: string; readonly s: string };

function decodeCursor(token: string, f: CompFilter): CompTuple | null {
  try {
    const p = JSON.parse(Buffer.from(token, "base64url").toString("utf8")) as Record<
      string,
      unknown
    >;
    if (
      p.v !== 1 ||
      p.f !== compFingerprint(f) ||
      typeof p.s !== "string" ||
      typeof p.d !== "string" ||
      typeof p.k !== "string" ||
      !p.s ||
      !p.d ||
      !p.k
    ) {
      return null;
    }
    return { s: p.s, d: p.d, k: p.k };
  } catch {
    return null;
  }
}

function cmpTuple(a: CompTuple, b: CompTuple): number {
  return a.s.localeCompare(b.s) || a.d.localeCompare(b.d) || a.k.localeCompare(b.k);
}

function handleComponents(params: URLSearchParams): SbomMockReply {
  const rawLimit = q(params, "limit");
  let limit = COMP_DEFAULT_LIMIT;
  if (rawLimit !== "") {
    const parsed = parseStrictInt(rawLimit);
    if (parsed === null || parsed <= 0 || parsed > COMP_MAX_LIMIT) {
      return badRequest(`limit must be between 1 and ${COMP_MAX_LIMIT}`);
    }
    limit = parsed;
  }
  const f: CompFilter = {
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
  let after: CompTuple | null = null;
  if (rawCursor !== "") {
    after = decodeCursor(rawCursor, f);
    if (after === null) {
      return badRequest(
        "cursor is invalid or does not match query filters; restart paging without it",
      );
    }
  }
  const matched = MOCK_SBOM_COMPONENTS.filter((row) => {
    if (f.scopeId !== "" && row.scope_id !== f.scopeId) return false;
    if (f.purl !== "" && row.purl !== f.purl) return false;
    if (f.ecosystem !== "" && row.ecosystem !== f.ecosystem) return false;
    if (f.packageName !== "" && row.package_name !== f.packageName) return false;
    if (f.version !== "" && row.version !== f.version) return false;
    if (f.subjectDigest !== "" && row.subject_digest !== f.subjectDigest) return false;
    if (f.license !== "" && !row.licenses.includes(f.license)) return false;
    if (f.repositoryId !== "" && !matchesRepo(row.repository_ids, f.repositoryId)) return false;
    if (f.workloadId !== "" && !row.workload_ids.includes(f.workloadId)) return false;
    if (
      after !== null &&
      cmpTuple({ s: row.scope_id, d: row.document_id, k: row.component_key }, after) <= 0
    ) {
      return false;
    }
    return true;
  })
    .slice()
    .sort((a, b) =>
      cmpTuple(
        { s: a.scope_id, d: a.document_id, k: a.component_key },
        { s: b.scope_id, d: b.document_id, k: b.component_key },
      ),
    );
  const truncated = matched.length > limit;
  const rows = truncated ? matched.slice(0, limit) : matched;
  const last = rows[rows.length - 1];
  return okEnvelope(
    {
      components: rows,
      count: rows.length,
      limit,
      truncated,
      ...(truncated && last ? { next_cursor: encodeCursor(f, last) } : {}),
    },
    "supply_chain.sbom_components.list",
  );
}

export function buildSbomMockReply(path: string, params: URLSearchParams): SbomMockReply | null {
  if (path.endsWith("/supply-chain/sbom-attestations/attachments/count")) {
    return handleCount(params);
  }
  if (path.endsWith("/supply-chain/sbom-attestations/attachments/inventory")) {
    return handleInventory(params);
  }
  if (path.endsWith("/supply-chain/sbom-attestations/attachments")) {
    return handleAttachmentsList(params);
  }
  if (path.endsWith("/supply-chain/sbom-components")) {
    return handleComponents(params);
  }
  return null;
}

export async function handleSbomRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  if (method !== "GET") return false;
  const reply = buildSbomMockReply(path, params);
  if (reply === null) return false;
  await route.fulfill({
    status: reply.status,
    contentType: "application/json",
    body: JSON.stringify(reply.body),
  });
  return true;
}
