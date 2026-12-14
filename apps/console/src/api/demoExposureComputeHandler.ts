// api/demoExposureComputeHandler.ts
// Wire-faithful demo-mode handlers for:
//   - GET /api/v0/security/compute-posture/summary
//   - GET /api/v0/security/compute-posture
// Mirrors Go parameter validation, sorting, rollup grouping, and pagination
// metadata in go/internal/query/security/compute/posture/parse.go and
// go/internal/storage/postgres/cloudposture/posture_rollup.go (#12795).

import { DEMO_COMPUTE_POSTURE_ROWS, type DemoComputePostureRow } from "./demoExposureComputeData";

const MAX_FILTER_LEN = 128;
const MAX_OFFSET = 100000;
const EOL_STATUSES = new Set(["EOL", "END_OF_LIFE", "EXPIRED", "UNSUPPORTED"]);
const VALID_SCAN_STATUSES = new Set([
  "ACTIVE",
  "INACTIVE",
  "UNSUPPORTED",
  "SUSPENDED",
  "TRUNCATED",
  "UNKNOWN",
]);
const VALID_GROUPS = new Set([
  "platform",
  "account_id",
  "env",
  "resource_type",
  "exposure_tier",
  "eol_status",
]);

type HandlerResult =
  | { readonly ok: true; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly detail: string };

interface ParsedComputeFilters {
  readonly accountId: string;
  readonly env: string;
  readonly eolOnly: boolean;
  readonly exposureTier: string;
  readonly fixAvailable: boolean | null;
  readonly hasPublicExploit: boolean | null;
  readonly imageDigest: string;
  readonly platform: string;
  readonly region: string;
  readonly resourceType: string;
  readonly scanStatus: string;
}

function normalizeEnv(raw: string): string | null {
  const upper = raw.trim().toUpperCase();
  if (upper === "") return "";
  if (upper === "PROD" || upper === "PRODUCTION") return "PROD";
  if (upper === "NON-PROD" || upper === "NONPROD" || upper === "NON_PROD") return "NON-PROD";
  if (upper === "UNKNOWN") return "UNKNOWN";
  return null;
}

function parseBoolParam(
  params: URLSearchParams,
  name: string,
):
  | { readonly ok: true; readonly value: boolean | null }
  | { readonly ok: false; readonly detail: string } {
  if (!params.has(name)) return { ok: true, value: null };
  const raw = (params.get(name) ?? "").trim().toLowerCase();
  if (raw === "") return { ok: true, value: null };
  if (raw === "true") return { ok: true, value: true };
  if (raw === "false") return { ok: true, value: false };
  return { ok: false, detail: `${name} must be a boolean (true or false)` };
}

function parseIntRange(
  params: URLSearchParams,
  name: string,
  fallback: number,
  min: number,
  max: number,
): { readonly ok: true; readonly value: number } | { readonly ok: false; readonly detail: string } {
  if (!params.has(name)) return { ok: true, value: fallback };
  const raw = (params.get(name) ?? "").trim();
  if (raw === "") return { ok: true, value: fallback };
  if (!/^-?\d+$/.test(raw)) {
    return { ok: false, detail: `${name} must be an integer between ${min} and ${max}` };
  }
  const parsed = Number.parseInt(raw, 10);
  if (parsed < min || parsed > max) {
    return { ok: false, detail: `${name} must be an integer between ${min} and ${max}` };
  }
  return { ok: true, value: parsed };
}

function parseSharedFilters(
  params: URLSearchParams,
):
  | { readonly ok: true; readonly filters: ParsedComputeFilters }
  | { readonly ok: false; readonly detail: string } {
  const stringKeys = [
    "account_id",
    "region",
    "resource_type",
    "platform",
    "exposure_tier",
    "image_digest",
  ] as const;
  for (const key of stringKeys) {
    const val = (params.get(key) ?? "").trim();
    if (val.length > MAX_FILTER_LEN) {
      return { ok: false, detail: `${key} exceeds maximum length of ${MAX_FILTER_LEN}` };
    }
  }
  const env = normalizeEnv(params.get("env") ?? "");
  if (env === null) {
    return { ok: false, detail: "env must be one of PROD, NON-PROD, or UNKNOWN" };
  }
  const scanRaw = (params.get("scan_status") ?? "").trim().toUpperCase();
  if (scanRaw !== "" && !VALID_SCAN_STATUSES.has(scanRaw)) {
    return {
      ok: false,
      detail:
        "scan_status must be one of ACTIVE, INACTIVE, UNSUPPORTED, SUSPENDED, TRUNCATED, or UNKNOWN",
    };
  }
  const eolOnly = parseBoolParam(params, "eol_only");
  if (!eolOnly.ok) return eolOnly;
  const hasPublicExploit = parseBoolParam(params, "has_public_exploit");
  if (!hasPublicExploit.ok) return hasPublicExploit;
  const fixAvailable = parseBoolParam(params, "fix_available");
  if (!fixAvailable.ok) return fixAvailable;

  return {
    ok: true,
    filters: {
      accountId: (params.get("account_id") ?? "").trim(),
      env,
      eolOnly: eolOnly.value === true,
      exposureTier: (params.get("exposure_tier") ?? "").trim(),
      fixAvailable: fixAvailable.value,
      hasPublicExploit: hasPublicExploit.value,
      imageDigest: (params.get("image_digest") ?? "").trim(),
      platform: (params.get("platform") ?? "").trim(),
      region: (params.get("region") ?? "").trim(),
      resourceType: (params.get("resource_type") ?? "").trim(),
      scanStatus: scanRaw,
    },
  };
}

function isEol(row: DemoComputePostureRow): boolean {
  return EOL_STATUSES.has(row.eol_status.toUpperCase());
}

function fixSum(row: DemoComputePostureRow): number {
  return row.fix_os_update + row.fix_kernel_reboot + row.fix_app_dep;
}

function filterRows(
  rows: readonly DemoComputePostureRow[],
  f: ParsedComputeFilters,
): DemoComputePostureRow[] {
  return rows.filter((row) => {
    if (f.accountId && row.account_id !== f.accountId) return false;
    if (f.env && (row.env || "UNKNOWN").toUpperCase() !== f.env) return false;
    if (f.region && row.region !== f.region) return false;
    if (f.resourceType && row.resource_type !== f.resourceType) return false;
    if (f.platform && !row.platform.toLowerCase().includes(f.platform.toLowerCase())) return false;
    if (f.exposureTier && !row.exposure_tier.toLowerCase().includes(f.exposureTier.toLowerCase())) {
      return false;
    }
    if (f.imageDigest && !row.image_digest.toLowerCase().includes(f.imageDigest.toLowerCase())) {
      return false;
    }
    if (f.scanStatus && row.scan_status.toUpperCase() !== f.scanStatus) return false;
    if (f.eolOnly && !isEol(row)) return false;
    if (f.hasPublicExploit === true && row.public_exploit_count <= 0) return false;
    if (f.hasPublicExploit === false && row.public_exploit_count > 0) return false;
    if (f.fixAvailable === true && fixSum(row) <= 0) return false;
    if (f.fixAvailable === false && fixSum(row) > 0) return false;
    return true;
  });
}

function groupKey(row: DemoComputePostureRow, groupBy: string): string {
  switch (groupBy) {
    case "platform":
      return row.platform || "UNKNOWN";
    case "account_id":
      return row.account_id || "UNKNOWN";
    case "env":
      return row.env || "UNKNOWN";
    case "resource_type":
      return row.resource_type || "UNKNOWN";
    case "eol_status":
      return row.eol_status || "UNKNOWN";
    default:
      return row.exposure_tier || "UNKNOWN";
  }
}

export function demoComputePostureSummary(
  params: URLSearchParams,
  rows: readonly DemoComputePostureRow[] = DEMO_COMPUTE_POSTURE_ROWS,
): HandlerResult {
  const shared = parseSharedFilters(params);
  if (!shared.ok) return shared;
  const groupByRaw =
    (params.get("group_by") ?? "exposure_tier").trim().toLowerCase() || "exposure_tier";
  if (!VALID_GROUPS.has(groupByRaw)) {
    return {
      ok: false,
      detail:
        "group_by must be one of platform, account_id, env, resource_type, exposure_tier, or eol_status",
    };
  }
  const limit = parseIntRange(params, "limit", 50, 1, 200);
  if (!limit.ok) return limit;
  const offset = parseIntRange(params, "offset", 0, 0, MAX_OFFSET);
  if (!offset.ok) return offset;

  const matched = filterRows(rows, shared.filters);
  const totals = {
    critical_count: 0,
    critical_with_exploit_and_fix_count: 0,
    eol_resources: 0,
    fix_app_dep: 0,
    fix_kernel_reboot: 0,
    fix_os_update: 0,
    high_count: 0,
    informational_count: 0,
    low_count: 0,
    medium_count: 0,
    no_fix_yet: 0,
    public_exploit_count: 0,
    total_findings_count: 0,
    total_resources: matched.length,
    with_fix_available: 0,
    with_public_exploit: 0,
  };
  const bucketMap = new Map<string, Record<string, number | string>>();

  for (const r of matched) {
    const eol = isEol(r) ? 1 : 0;
    const hasExp = r.public_exploit_count > 0 ? 1 : 0;
    const hasFix = fixSum(r) > 0 ? 1 : 0;
    totals.eol_resources += eol;
    totals.with_public_exploit += hasExp;
    totals.with_fix_available += hasFix;
    totals.critical_count += r.critical_count;
    totals.high_count += r.high_count;
    totals.medium_count += r.medium_count;
    totals.low_count += r.low_count;
    totals.informational_count += r.informational_count;
    totals.total_findings_count += r.total_findings_count;
    totals.public_exploit_count += r.public_exploit_count;
    totals.critical_with_exploit_and_fix_count += r.critical_with_exploit_and_fix_count;
    totals.fix_os_update += r.fix_os_update;
    totals.fix_kernel_reboot += r.fix_kernel_reboot;
    totals.fix_app_dep += r.fix_app_dep;
    totals.no_fix_yet += r.no_fix_yet;

    const key = groupKey(r, groupByRaw);
    const existing = bucketMap.get(key) ?? {
      critical_count: 0,
      eol_resource_count: 0,
      fix_app_dep: 0,
      fix_kernel_reboot: 0,
      fix_os_update: 0,
      high_count: 0,
      key,
      low_count: 0,
      medium_count: 0,
      no_fix_yet: 0,
      public_exploit_count: 0,
      resource_count: 0,
      total_findings_count: 0,
      with_fix_available_count: 0,
      with_public_exploit_count: 0,
    };
    existing.resource_count = Number(existing.resource_count) + 1;
    existing.eol_resource_count = Number(existing.eol_resource_count) + eol;
    existing.with_public_exploit_count = Number(existing.with_public_exploit_count) + hasExp;
    existing.with_fix_available_count = Number(existing.with_fix_available_count) + hasFix;
    existing.critical_count = Number(existing.critical_count) + r.critical_count;
    existing.high_count = Number(existing.high_count) + r.high_count;
    existing.medium_count = Number(existing.medium_count) + r.medium_count;
    existing.low_count = Number(existing.low_count) + r.low_count;
    existing.total_findings_count = Number(existing.total_findings_count) + r.total_findings_count;
    existing.public_exploit_count = Number(existing.public_exploit_count) + r.public_exploit_count;
    existing.fix_os_update = Number(existing.fix_os_update) + r.fix_os_update;
    existing.fix_kernel_reboot = Number(existing.fix_kernel_reboot) + r.fix_kernel_reboot;
    existing.fix_app_dep = Number(existing.fix_app_dep) + r.fix_app_dep;
    existing.no_fix_yet = Number(existing.no_fix_yet) + r.no_fix_yet;
    bucketMap.set(key, existing);
  }

  const allGroups = [...bucketMap.values()].sort((a, b) => {
    if (Number(a.resource_count) !== Number(b.resource_count)) {
      return Number(b.resource_count) - Number(a.resource_count);
    }
    if (Number(a.critical_count) !== Number(b.critical_count)) {
      return Number(b.critical_count) - Number(a.critical_count);
    }
    if (Number(a.high_count) !== Number(b.high_count)) {
      return Number(b.high_count) - Number(a.high_count);
    }
    return String(a.key).localeCompare(String(b.key));
  });

  const page = allGroups.slice(offset.value, offset.value + limit.value);
  const truncated = offset.value + page.length < allGroups.length;
  const nextOffset =
    truncated && offset.value + page.length <= MAX_OFFSET ? offset.value + page.length : null;

  return {
    ok: true,
    data: {
      group_by: groupByRaw,
      groups: page,
      limit: limit.value,
      ...(nextOffset !== null ? { next_offset: nextOffset } : {}),
      offset: offset.value,
      pagination: {
        has_more: truncated,
        limit: limit.value,
        offset: offset.value,
        returned: page.length,
        total_count: allGroups.length,
        total_count_accuracy: "exact",
      },
      totals,
      truncated,
    },
  };
}

export function demoComputePostureList(
  params: URLSearchParams,
  rows: readonly DemoComputePostureRow[] = DEMO_COMPUTE_POSTURE_ROWS,
): HandlerResult {
  const shared = parseSharedFilters(params);
  if (!shared.ok) return shared;
  const limit = parseIntRange(params, "limit", 25, 1, 100);
  if (!limit.ok) return limit;
  const offset = parseIntRange(params, "offset", 0, 0, MAX_OFFSET);
  if (!offset.ok) return offset;

  const matched = filterRows(rows, shared.filters).sort((a, b) => {
    if (a.critical_count !== b.critical_count) return b.critical_count - a.critical_count;
    if (a.high_count !== b.high_count) return b.high_count - a.high_count;
    return (
      a.resource_id.localeCompare(b.resource_id) ||
      a.account_id.localeCompare(b.account_id) ||
      a.resource_type.localeCompare(b.resource_type)
    );
  });

  const page = matched.slice(offset.value, offset.value + limit.value);
  const truncated = offset.value + page.length < matched.length;
  const nextOffset =
    truncated && offset.value + page.length <= MAX_OFFSET ? offset.value + page.length : null;

  return {
    ok: true,
    data: {
      count: page.length,
      items: page,
      limit: limit.value,
      ...(nextOffset !== null ? { next_offset: nextOffset } : {}),
      offset: offset.value,
      pagination: {
        has_more: truncated,
        limit: limit.value,
        offset: offset.value,
        returned: page.length,
        total_count: matched.length,
        total_count_accuracy: "exact",
      },
      scoped: false,
      truncated,
    },
  };
}
