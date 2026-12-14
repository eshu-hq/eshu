// pages/findings/findingsTabState.ts
// URL query-param state, 4-tab definitions, and pure formatting helpers for
// the Security Findings & Scanning Alerts Workbench (#12791).

import {
  SECURITY_FINDING_SEVERITIES,
  SECURITY_FINDING_SORTS,
  SECURITY_FINDING_STATUSES,
  SECURITY_FINDING_SUMMARY_GROUPS,
  type SecurityFindingSort,
  type SecurityFindingSummaryGroupBy,
} from "../../api/findingsWorkbench";

export type FindingsWorkbenchTab = "worklist" | "cloud" | "code" | "secrets";

export const FINDINGS_WORKBENCH_TABS: readonly {
  readonly id: FindingsWorkbenchTab;
  readonly label: string;
}[] = [
  { id: "worklist", label: "Unified Worklist" },
  { id: "cloud", label: "Cloud Security Findings" },
  { id: "code", label: "Code Scanning" },
  { id: "secrets", label: "Secret Scanning" },
];

export const CLOUD_GROUP_BY_OPTIONS: readonly {
  readonly id: SecurityFindingSummaryGroupBy;
  readonly label: string;
}[] = [
  { id: "account_id", label: "Account" },
  { id: "source_service", label: "Source service" },
  { id: "severity", label: "Severity" },
  { id: "finding_type", label: "Finding type" },
  { id: "resource_type", label: "Resource type" },
  { id: "category", label: "Category" },
];

export const CLOUD_SEVERITY_OPTIONS: readonly {
  readonly label: string;
  readonly value: string;
}[] = [
  { value: "", label: "All severities" },
  ...SECURITY_FINDING_SEVERITIES.map((s) => ({ value: s, label: s })),
];

export const CLOUD_STATUS_OPTIONS: readonly {
  readonly label: string;
  readonly value: string;
}[] = SECURITY_FINDING_STATUSES.map((s) => ({
  value: s,
  label: s === "ACTIVE" ? "Active" : s === "ARCHIVED" ? "Archived" : "All statuses",
}));

export const CLOUD_SORT_OPTIONS: readonly {
  readonly label: string;
  readonly value: SecurityFindingSort;
}[] = [
  { value: "severity", label: "Severity (highest first)" },
  { value: "last_seen_desc", label: "Last seen (newest)" },
  { value: "event_count_desc", label: "Event count (highest)" },
];

export interface FindingsQueryState {
  readonly accountId: string;
  readonly category: string;
  readonly dedupedOnly: boolean;
  readonly exploitAvailable: boolean;
  readonly findingType: string;
  readonly fixAvailable: boolean;
  readonly groupBy: SecurityFindingSummaryGroupBy;
  readonly limit: string;
  readonly provider: string;
  readonly query: string;
  readonly region: string;
  readonly repositoryId: string;
  readonly resolution: string;
  readonly resource: string;
  readonly ruleId: string;
  readonly scopeId: string;
  readonly secretType: string;
  readonly severity: string;
  readonly sort: SecurityFindingSort;
  readonly sourceService: string;
  readonly state: string;
  readonly status: string;
  readonly tab: FindingsWorkbenchTab;
  readonly validity: string;
}

const VALID_TABS = new Set<string>(FINDINGS_WORKBENCH_TABS.map((t) => t.id));
const VALID_GROUPS = new Set<string>(SECURITY_FINDING_SUMMARY_GROUPS);
const VALID_SORTS = new Set<string>(SECURITY_FINDING_SORTS);

export function tabFromSearch(params: URLSearchParams): FindingsWorkbenchTab {
  const raw = (params.get("tab") ?? "").trim().toLowerCase();
  return VALID_TABS.has(raw) ? (raw as FindingsWorkbenchTab) : "worklist";
}

function groupByFromSearch(params: URLSearchParams): SecurityFindingSummaryGroupBy {
  const raw = (params.get("group_by") ?? "").trim().toLowerCase();
  return VALID_GROUPS.has(raw) ? (raw as SecurityFindingSummaryGroupBy) : "account_id";
}

function sortFromSearch(params: URLSearchParams): SecurityFindingSort {
  const raw = (params.get("sort") ?? "").trim().toLowerCase();
  return VALID_SORTS.has(raw) ? (raw as SecurityFindingSort) : "severity";
}

export function queryStateFromSearch(params: URLSearchParams): FindingsQueryState {
  const rawStatus = (params.get("status") ?? "").trim().toUpperCase();
  const status =
    rawStatus === "ACTIVE" || rawStatus === "ARCHIVED" || rawStatus === "ALL"
      ? rawStatus
      : "ACTIVE";
  return {
    tab: tabFromSearch(params),
    groupBy: groupByFromSearch(params),
    sort: sortFromSearch(params),
    status,
    severity: (params.get("severity") ?? "").trim(),
    accountId: (params.get("account_id") ?? "").trim(),
    region: (params.get("region") ?? "").trim(),
    sourceService: (params.get("source_service") ?? "").trim(),
    category: (params.get("category") ?? "").trim(),
    findingType: (params.get("finding_type") ?? "").trim(),
    resource: (params.get("resource") ?? "").trim(),
    query: (params.get("q") ?? "").trim(),
    exploitAvailable: params.get("exploit_available") === "true",
    fixAvailable: params.get("fix_available") === "true",
    dedupedOnly: params.get("deduped_only") === "true",
    repositoryId: (params.get("repository_id") ?? "").trim(),
    state: (params.get("state") ?? "").trim(),
    ruleId: (params.get("rule_id") ?? "").trim(),
    secretType: (params.get("secret_type") ?? "").trim(),
    validity: (params.get("validity") ?? "").trim(),
    resolution: (params.get("resolution") ?? "").trim(),
    provider: (params.get("provider") ?? "").trim(),
    scopeId: (params.get("scope_id") ?? "").trim(),
    limit: (params.get("limit") ?? "50").trim() || "50",
  };
}

export function buildFindingsSearchParams(
  current: URLSearchParams,
  patch: Readonly<Record<string, string | null | undefined>>,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const [key, value] of Object.entries(patch)) {
    const trimmed = (value ?? "").trim();
    if (
      trimmed === "" ||
      (key === "tab" && trimmed === "worklist") ||
      (key === "group_by" && trimmed === "account_id") ||
      (key === "sort" && trimmed === "severity") ||
      (key === "status" && trimmed === "ACTIVE") ||
      (key === "limit" && trimmed === "50")
    ) {
      next.delete(key);
    } else {
      next.set(key, trimmed);
    }
  }
  return next;
}

export function clampFindingsLimit(raw: string, fallback = 50, max = 200): number {
  const parsed = Number(raw.trim());
  if (!Number.isFinite(parsed)) return fallback;
  return Math.max(1, Math.min(max, Math.trunc(parsed)));
}

export function severityTone(severity: string): "crit" | "warn" | "teal" | "neutral" {
  const norm = severity.trim().toLowerCase();
  if (norm === "critical" || norm === "high" || norm === "error") return "crit";
  if (norm === "medium" || norm === "warning") return "warn";
  if (norm === "low" || norm === "note") return "teal";
  return "neutral";
}

export function alertStateTone(state: string): "crit" | "teal" | "warn" | "neutral" {
  const norm = state.trim().toLowerCase();
  if (norm === "open" || norm === "active") return "crit";
  if (norm === "fixed" || norm === "resolved" || norm === "archived") return "teal";
  if (norm === "dismissed") return "warn";
  return "neutral";
}

export function validityTone(validity: string): "crit" | "teal" | "neutral" {
  const norm = validity.trim().toLowerCase();
  if (norm === "active") return "crit";
  if (norm === "inactive") return "teal";
  return "neutral";
}

export const TAB_SCOPED_QUERY_KEYS: readonly string[] = [
  "group_by",
  "sort",
  "status",
  "severity",
  "account_id",
  "region",
  "source_service",
  "category",
  "finding_type",
  "resource",
  "q",
  "exploit_available",
  "fix_available",
  "deduped_only",
  "repository_id",
  "state",
  "rule_id",
  "secret_type",
  "validity",
  "resolution",
  "provider",
  "scope_id",
  "limit",
];

export function isUnknownBucket(value: string): boolean {
  const norm = value.trim().toLowerCase();
  return norm === "" || norm === "unknown" || norm === "unattributed" || norm === "uncategorized";
}

export function shortSha(sha: string): string {
  const trimmed = sha.trim();
  if (trimmed.length <= 12) return trimmed;
  return trimmed.slice(0, 12);
}

export function formatIsoDate(value: string): string {
  const trimmed = value.trim();
  if (!trimmed) return "—";
  return trimmed.replace("T", " ").replace(/Z$/, " UTC");
}
