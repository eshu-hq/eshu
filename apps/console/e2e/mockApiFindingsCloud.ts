// mockApiFindingsCloud.ts — Wire-faithful E2E mock logic for
// GET /api/v0/security/findings/summary and GET /api/v0/security/findings (#12791).

import { MOCK_CLOUD_FINDINGS, type MockCloudFindingRow } from "./mockApiFindingsCloudData.ts";

export type MockFindingsResponse =
  | { readonly capability: string; readonly data: unknown; readonly status: 200 }
  | { readonly capability: string; readonly error: string; readonly status: 400 };

const VALID_SEVERITIES = new Set(["CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"]);
const VALID_STATUSES = new Set(["ACTIVE", "ARCHIVED", "ALL"]);
const VALID_SORTS = new Set(["severity", "last_seen_desc", "event_count_desc"]);
const VALID_GROUPS = new Set([
  "account_id",
  "source_service",
  "severity",
  "finding_type",
  "resource_type",
  "category",
]);
const RFC3339_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

function q(params: URLSearchParams, key: string): string {
  return (params.get(key) ?? "").trim();
}

function parseIntStrict(raw: string): number | null {
  if (!/^-?\d+$/.test(raw)) return null;
  const n = Number(raw);
  return Number.isSafeInteger(n) ? n : null;
}

function cmpAsc(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

function cmpDesc(a: string, b: string): number {
  return a > b ? -1 : a < b ? 1 : 0;
}

interface ParsedCloudFilters {
  readonly accountId: string;
  readonly category: string;
  readonly dedupDelegatedAdmin: boolean | null;
  readonly dedupedOnly: boolean | null;
  readonly exploitAvailable: boolean | null;
  readonly findingType: string;
  readonly fixAvailable: boolean | null;
  readonly region: string;
  readonly severity: string;
  readonly since: string;
  readonly sourceService: string;
  readonly status: string;
}

function parseSharedFilters(
  params: URLSearchParams,
):
  | { readonly filters: ParsedCloudFilters; readonly ok: true }
  | { readonly error: string; readonly ok: false } {
  const accountId = q(params, "account_id");
  if (params.has("account_id") && (accountId === "" || accountId.length > 128)) {
    return { ok: false, error: "account_id must be 1..128 characters" };
  }
  const region = q(params, "region");
  if (params.has("region") && (region === "" || region.length > 64)) {
    return { ok: false, error: "region must be 1..64 characters" };
  }
  const sourceService = q(params, "source_service").toLowerCase();
  if (params.has("source_service") && (sourceService === "" || sourceService.length > 64)) {
    return { ok: false, error: "source_service must be 1..64 characters" };
  }
  const category = q(params, "category").toLowerCase();
  if (params.has("category") && (category === "" || category.length > 64)) {
    return { ok: false, error: "category must be 1..64 characters" };
  }
  const findingType = q(params, "finding_type");
  if (params.has("finding_type") && (findingType === "" || findingType.length > 256)) {
    return { ok: false, error: "finding_type must be 1..256 characters" };
  }
  const since = q(params, "since");
  if (params.has("since") && (!RFC3339_RE.test(since) || Number.isNaN(Date.parse(since)))) {
    return { ok: false, error: "since must be a valid RFC 3339 timestamp" };
  }
  const severity = q(params, "severity").toUpperCase();
  if (params.has("severity") && !VALID_SEVERITIES.has(severity)) {
    return {
      ok: false,
      error: "severity must be one of CRITICAL, HIGH, MEDIUM, LOW, INFORMATIONAL",
    };
  }
  const status = params.has("status") ? q(params, "status").toUpperCase() : "ACTIVE";
  if (params.has("status") && !VALID_STATUSES.has(status)) {
    return { ok: false, error: "status must be one of ACTIVE, ARCHIVED, ALL" };
  }
  const bools: Record<string, boolean | null> = {
    exploit_available: null,
    fix_available: null,
    deduped_only: null,
    dedup_delegated_admin: null,
  };
  for (const name of Object.keys(bools)) {
    if (params.has(name)) {
      const raw = q(params, name).toLowerCase();
      if (raw !== "true" && raw !== "false") {
        return { ok: false, error: `${name} must be true or false` };
      }
      bools[name] = raw === "true";
    }
  }
  return {
    ok: true,
    filters: {
      accountId,
      region,
      sourceService,
      category,
      findingType,
      since,
      severity,
      status,
      exploitAvailable: bools.exploit_available ?? null,
      fixAvailable: bools.fix_available ?? null,
      dedupedOnly: bools.deduped_only ?? null,
      dedupDelegatedAdmin: bools.dedup_delegated_admin ?? null,
    },
  };
}

function filterRows(
  rows: readonly MockCloudFindingRow[],
  f: ParsedCloudFilters,
  resource = "",
  query = "",
): readonly MockCloudFindingRow[] {
  const qLower = query.toLowerCase();
  const sinceMs = f.since ? Date.parse(f.since) : NaN;
  const dedupDelegatedAdmin = f.dedupDelegatedAdmin ?? true;
  return rows.filter((r) => {
    if (dedupDelegatedAdmin && r.delegated_admin_duplicate === true) return false;
    if (f.status !== "ALL" && r.record_state !== f.status) return false;
    if (f.accountId && r.account_id !== f.accountId) return false;
    if (f.region && r.region !== f.region) return false;
    if (
      f.sourceService &&
      r.source_service.toLowerCase() !== f.sourceService &&
      !r.source_services.some((s) => s.toLowerCase() === f.sourceService)
    ) {
      return false;
    }
    if (f.category && r.category.toLowerCase() !== f.category) return false;
    if (f.findingType && r.finding_type !== f.findingType) return false;
    if (f.severity && r.severity_label !== f.severity) return false;
    if (Number.isFinite(sinceMs) && Date.parse(r.last_seen_at) < sinceMs) return false;
    if (f.exploitAvailable !== null && Boolean(r.exploit_available) !== f.exploitAvailable) {
      return false;
    }
    if (f.fixAvailable !== null && Boolean(r.fix_available) !== f.fixAvailable) return false;
    if (f.dedupedOnly === true && r.source_services.length < 2) return false;
    if (
      resource &&
      !r.affected_resources.some(
        (ar) =>
          ar.resource_uid === resource ||
          ar.resource_id.includes(resource) ||
          (ar.resource_arn ?? "").includes(resource),
      )
    ) {
      return false;
    }
    if (qLower) {
      const hay = `${r.title} ${r.finding_type} ${r.cve_id ?? ""} ${r.finding_id}`.toLowerCase();
      if (!hay.includes(qLower)) return false;
    }
    return true;
  });
}

export function buildCloudFindingsSummaryResponse(params: URLSearchParams): MockFindingsResponse {
  const capability = "security.findings.summary";
  const shared = parseSharedFilters(params);
  if (!shared.ok) return { status: 400, capability, error: shared.error };
  const groupBy = params.has("group_by") ? q(params, "group_by").toLowerCase() : "account_id";
  if (!VALID_GROUPS.has(groupBy)) {
    return {
      status: 400,
      capability,
      error:
        "group_by must be one of account_id, source_service, severity, finding_type, resource_type, category",
    };
  }
  let limit = 50;
  if (params.has("limit")) {
    const v = parseIntStrict(q(params, "limit"));
    if (v === null || v < 1 || v > 200) {
      return { status: 400, capability, error: "limit must be an integer between 1 and 200" };
    }
    limit = v;
  }
  let offset = 0;
  if (params.has("offset")) {
    const v = parseIntStrict(q(params, "offset"));
    if (v === null || v < 0 || v > 10000) {
      return { status: 400, capability, error: "offset must be an integer between 0 and 10000" };
    }
    offset = v;
  }

  const matched = filterRows(MOCK_CLOUD_FINDINGS, shared.filters);
  const grouped = new Map<
    string,
    {
      accountName: string;
      bySev: Record<string, number>;
      count: number;
      dedup: number;
      exploit: number;
      fix: number;
    }
  >();
  for (const row of matched) {
    const keys =
      groupBy === "resource_type"
        ? row.affected_resources.length > 0
          ? Array.from(
              new Set(row.affected_resources.map((ar) => ar.resource_type || "unattributed")),
            )
          : ["unattributed"]
        : [
            groupBy === "source_service"
              ? row.source_service
              : groupBy === "severity"
                ? row.severity_label
                : groupBy === "finding_type"
                  ? row.finding_type
                  : groupBy === "category"
                    ? row.category || "uncategorized"
                    : row.account_id,
          ];
    for (const key of keys) {
      const entry = grouped.get(key) ?? {
        accountName: groupBy === "account_id" ? row.account_name : "",
        count: 0,
        bySev: {},
        exploit: 0,
        fix: 0,
        dedup: 0,
      };
      entry.count += 1;
      entry.bySev[row.severity_label] = (entry.bySev[row.severity_label] ?? 0) + 1;
      if (row.exploit_available) entry.exploit += 1;
      if (row.fix_available) entry.fix += 1;
      if (row.source_services.length > 1) entry.dedup += 1;
      grouped.set(key, entry);
    }
  }
  const allGroups = Array.from(grouped.entries())
    .map(([key, g]) => ({
      key,
      ...(g.accountName ? { account_name: g.accountName } : {}),
      count: g.count,
      by_severity: g.bySev,
      exploit_available_count: g.exploit,
      fix_available_count: g.fix,
      cross_tool_deduped_count: g.dedup,
    }))
    .sort((a, b) => b.count - a.count || cmpAsc(a.key, b.key));

  const slice = allGroups.slice(offset, offset + limit);
  const truncated = offset + slice.length < allGroups.length;
  const nextOffset = truncated && offset + slice.length <= 10000 ? offset + slice.length : null;
  return {
    status: 200,
    capability,
    data: {
      group_by: groupBy,
      total_findings: matched.length,
      groups: slice,
      count: slice.length,
      limit,
      offset,
      next_offset: nextOffset,
      totals: {
        exploit_available: matched.filter((r) => r.exploit_available).length,
        fix_available: matched.filter((r) => r.fix_available).length,
        cross_tool_deduped: matched.filter((r) => r.source_services.length > 1).length,
      },
      truncated,
      pagination: {
        mode: "offset",
        returned: slice.length,
        limit,
        offset,
        total_count: allGroups.length,
        total_count_accuracy: "exact",
        has_more: truncated,
        ...(nextOffset !== null ? { next_args: { offset: nextOffset } } : {}),
      },
      filters: { status: shared.filters.status },
    },
  };
}

export function buildCloudFindingsListResponse(params: URLSearchParams): MockFindingsResponse {
  const capability = "security.findings.list";
  const shared = parseSharedFilters(params);
  if (!shared.ok) return { status: 400, capability, error: shared.error };
  const resource = q(params, "resource");
  if (params.has("resource") && (resource === "" || resource.length > 512)) {
    return { status: 400, capability, error: "resource must be 1..512 characters" };
  }
  const query = q(params, "q");
  if (params.has("q") && (query === "" || query.length > 128)) {
    return { status: 400, capability, error: "q must be 1..128 characters" };
  }
  const sort = params.has("sort") ? q(params, "sort").toLowerCase() : "severity";
  if (params.has("sort") && !VALID_SORTS.has(sort)) {
    return {
      status: 400,
      capability,
      error: "sort must be one of severity, last_seen_desc, event_count_desc",
    };
  }
  let limit = 50;
  if (params.has("limit")) {
    const v = parseIntStrict(q(params, "limit"));
    if (v === null || v < 1 || v > 200) {
      return { status: 400, capability, error: "limit must be an integer between 1 and 200" };
    }
    limit = v;
  }
  let offset = 0;
  if (params.has("offset")) {
    const v = parseIntStrict(q(params, "offset"));
    if (v === null || v < 0 || v > 100000) {
      return { status: 400, capability, error: "offset must be an integer between 0 and 100000" };
    }
    offset = v;
  }

  const matched = filterRows(MOCK_CLOUD_FINDINGS, shared.filters, resource, query)
    .slice()
    .sort((a, b) => {
      if (sort === "last_seen_desc") {
        return (
          cmpDesc(a.last_seen_at, b.last_seen_at) ||
          b.severity_rank - a.severity_rank ||
          cmpAsc(a.uid, b.uid)
        );
      }
      if (sort === "event_count_desc") {
        return (
          (b.event_count ?? 0) - (a.event_count ?? 0) ||
          b.severity_rank - a.severity_rank ||
          cmpDesc(a.last_seen_at, b.last_seen_at) ||
          cmpAsc(a.uid, b.uid)
        );
      }
      return (
        b.severity_rank - a.severity_rank ||
        cmpDesc(a.last_seen_at, b.last_seen_at) ||
        cmpAsc(a.uid, b.uid)
      );
    });
  const slice = matched.slice(offset, offset + limit);
  const truncated = offset + slice.length < matched.length;
  const nextOffset = truncated && offset + slice.length <= 100000 ? offset + slice.length : null;
  return {
    status: 200,
    capability,
    data: {
      findings: slice,
      count: slice.length,
      limit,
      offset,
      truncated,
      pagination: {
        mode: "offset",
        returned: slice.length,
        limit,
        offset,
        total_count: matched.length,
        total_count_accuracy: "exact",
        has_more: truncated,
        suggested_rollup_tool: "count_security_findings",
        ...(nextOffset !== null ? { next_args: { offset: nextOffset } } : {}),
      },
      filters: { status: shared.filters.status },
      scoped: false,
    },
  };
}
