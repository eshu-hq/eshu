// api/demoFindingsCloudHandler.ts
// Wire-faithful demo handler for GET /api/v0/security/findings/summary and
// GET /api/v0/security/findings (#12791), mirroring Go validation, exact 400
// messages, deterministic ordering, and offset pagination envelopes.

import { demoCloudFindingRows, type DemoCloudFindingWireRow } from "./demoFindingsCloudData";
import type { DemoFindingsResult } from "./demoFindingsFixtures";
import {
  SECURITY_FINDING_SEVERITIES,
  SECURITY_FINDING_SORTS,
  SECURITY_FINDING_STATUSES,
  SECURITY_FINDING_SUMMARY_GROUPS,
} from "./findingsWorkbenchTypes";

const VALID_SEVERITIES = new Set<string>(SECURITY_FINDING_SEVERITIES);
const VALID_STATUSES = new Set<string>(SECURITY_FINDING_STATUSES);
const VALID_SORTS = new Set<string>(SECURITY_FINDING_SORTS);
const VALID_GROUPS = new Set<string>(SECURITY_FINDING_SUMMARY_GROUPS);
const RFC3339_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

function q(params: URLSearchParams, key: string): string {
  return (params.get(key) ?? "").trim();
}

function parseStrictInt(raw: string): number | null {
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

interface ParsedSharedCloudFilters {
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

function parseSharedCloudFilters(
  params: URLSearchParams,
):
  | { readonly filters: ParsedSharedCloudFilters; readonly ok: true }
  | { readonly detail: string; readonly ok: false } {
  const accountId = q(params, "account_id");
  if (params.has("account_id") && (accountId === "" || accountId.length > 128)) {
    return { ok: false, detail: "account_id must be 1..128 characters" };
  }
  const region = q(params, "region");
  if (params.has("region") && (region === "" || region.length > 64)) {
    return { ok: false, detail: "region must be 1..64 characters" };
  }
  const sourceService = q(params, "source_service").toLowerCase();
  if (params.has("source_service") && (sourceService === "" || sourceService.length > 64)) {
    return { ok: false, detail: "source_service must be 1..64 characters" };
  }
  const category = q(params, "category").toLowerCase();
  if (params.has("category") && (category === "" || category.length > 64)) {
    return { ok: false, detail: "category must be 1..64 characters" };
  }
  const findingType = q(params, "finding_type");
  if (params.has("finding_type") && (findingType === "" || findingType.length > 256)) {
    return { ok: false, detail: "finding_type must be 1..256 characters" };
  }
  const since = q(params, "since");
  if (params.has("since") && (!RFC3339_RE.test(since) || Number.isNaN(Date.parse(since)))) {
    return { ok: false, detail: "since must be a valid RFC 3339 timestamp" };
  }
  const severity = q(params, "severity").toUpperCase();
  if (params.has("severity") && !VALID_SEVERITIES.has(severity)) {
    return {
      ok: false,
      detail: "severity must be one of CRITICAL, HIGH, MEDIUM, LOW, INFORMATIONAL",
    };
  }
  const status = params.has("status") ? q(params, "status").toUpperCase() : "ACTIVE";
  if (params.has("status") && !VALID_STATUSES.has(status)) {
    return { ok: false, detail: "status must be one of ACTIVE, ARCHIVED, ALL" };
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
        return { ok: false, detail: `${name} must be true or false` };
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

function filterCloudRows(
  rows: readonly DemoCloudFindingWireRow[],
  f: ParsedSharedCloudFilters,
  resource = "",
  query = "",
): readonly DemoCloudFindingWireRow[] {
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

export function handleDemoCloudSummary(params: URLSearchParams): DemoFindingsResult {
  const capability = "security.findings.summary";
  const shared = parseSharedCloudFilters(params);
  if (!shared.ok) return { ok: false, capability, detail: shared.detail };
  const groupBy = params.has("group_by") ? q(params, "group_by").toLowerCase() : "account_id";
  if (!VALID_GROUPS.has(groupBy)) {
    return {
      ok: false,
      capability,
      detail:
        "group_by must be one of account_id, source_service, severity, finding_type, resource_type, category",
    };
  }
  let limit = 50;
  if (params.has("limit")) {
    const v = parseStrictInt(q(params, "limit"));
    if (v === null || v < 1 || v > 200) {
      return { ok: false, capability, detail: "limit must be an integer between 1 and 200" };
    }
    limit = v;
  }
  let offset = 0;
  if (params.has("offset")) {
    const v = parseStrictInt(q(params, "offset"));
    if (v === null || v < 0 || v > 10000) {
      return { ok: false, capability, detail: "offset must be an integer between 0 and 10000" };
    }
    offset = v;
  }

  const matched = filterCloudRows(demoCloudFindingRows, shared.filters);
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
    ok: true,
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

export function handleDemoCloudList(params: URLSearchParams): DemoFindingsResult {
  const capability = "security.findings.list";
  const shared = parseSharedCloudFilters(params);
  if (!shared.ok) return { ok: false, capability, detail: shared.detail };
  const resource = q(params, "resource");
  if (params.has("resource") && (resource === "" || resource.length > 512)) {
    return { ok: false, capability, detail: "resource must be 1..512 characters" };
  }
  const query = q(params, "q");
  if (params.has("q") && (query === "" || query.length > 128)) {
    return { ok: false, capability, detail: "q must be 1..128 characters" };
  }
  const sort = params.has("sort") ? q(params, "sort").toLowerCase() : "severity";
  if (params.has("sort") && !VALID_SORTS.has(sort)) {
    return {
      ok: false,
      capability,
      detail: "sort must be one of severity, last_seen_desc, event_count_desc",
    };
  }
  let limit = 50;
  if (params.has("limit")) {
    const v = parseStrictInt(q(params, "limit"));
    if (v === null || v < 1 || v > 200) {
      return { ok: false, capability, detail: "limit must be an integer between 1 and 200" };
    }
    limit = v;
  }
  let offset = 0;
  if (params.has("offset")) {
    const v = parseStrictInt(q(params, "offset"));
    if (v === null || v < 0 || v > 100000) {
      return { ok: false, capability, detail: "offset must be an integer between 0 and 100000" };
    }
    offset = v;
  }

  const matched = filterCloudRows(demoCloudFindingRows, shared.filters, resource, query)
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
    ok: true,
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
