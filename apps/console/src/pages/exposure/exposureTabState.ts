// pages/exposure/exposureTabState.ts
// Shared tab definitions, URL parameter parsing/building, cross-tab cleanup
// keys, and badge tone helpers for the /exposure 4-tab workbench (#12795).

import type {
  CloudflareEdgeSection,
  ComputePostureGroupBy,
  SecurityGroupRisk,
} from "../../api/exposureWorkbench";
export type BadgeTone = "neutral" | "teal" | "ember" | "crit" | "warn" | "violet";

export type ExposureTabId = "ingress" | "compute" | "security-groups" | "edge";

export interface ExposureTabDef {
  readonly description: string;
  readonly id: ExposureTabId;
  readonly label: string;
}

export const EXPOSURE_TABS: readonly ExposureTabDef[] = [
  {
    description: "Entrypoint-first service ingress chains, hop evidence, and handler traces",
    id: "ingress",
    label: "Service Ingress Path",
  },
  {
    description: "Internet-exposed compute vulnerability posture, EOL hosts, and fix actionability",
    id: "compute",
    label: "Compute Exposure Posture",
  },
  {
    description: "AWS EC2 security group risk flags, internet rules, and ENI attachments",
    id: "security-groups",
    label: "Security Groups",
  },
  {
    description: "Cloudflare DNS origin-bypass risks, zones, WAF rulesets, and Access apps",
    id: "edge",
    label: "Cloudflare Edge",
  },
];

// Query keys scoped to a single tab; cleared when switching tabs so filters
// never leak across tabs while preserving initial deep links.
export const TAB_SCOPED_QUERY_KEYS: readonly string[] = [
  "service",
  "group_by",
  "account_id",
  "env",
  "region",
  "resource_type",
  "platform",
  "exposure_tier",
  "image_digest",
  "scan_status",
  "eol_only",
  "has_public_exploit",
  "fix_available",
  "risk",
  "include_rules",
  "section",
  "origin_bypass_state",
  "proxied",
  "origin_bypass_risk",
  "q",
  "limit",
  "offset",
];

export const COMPUTE_GROUP_BY_OPTIONS: readonly {
  readonly id: ComputePostureGroupBy;
  readonly label: string;
}[] = [
  { id: "exposure_tier", label: "Exposure tier" },
  { id: "platform", label: "Platform" },
  { id: "account_id", label: "Account" },
  { id: "env", label: "Env" },
  { id: "resource_type", label: "Resource type" },
  { id: "eol_status", label: "EOL status" },
];

export const SECURITY_GROUP_RISK_OPTIONS: readonly {
  readonly id: SecurityGroupRisk;
  readonly label: string;
}[] = [
  { id: "public_non_web", label: "Public non-web" },
  { id: "public_all_egress", label: "Public all egress" },
  { id: "ssh", label: "SSH (22)" },
  { id: "db_ports", label: "DB ports" },
  { id: "unused", label: "Unused" },
];

export const CLOUDFLARE_SECTION_OPTIONS: readonly {
  readonly id: CloudflareEdgeSection;
  readonly label: string;
}[] = [
  { id: "all", label: "All sections" },
  { id: "dns_records", label: "DNS records" },
  { id: "zones", label: "Zones" },
  { id: "waf_rulesets", label: "WAF rulesets" },
  { id: "access_apps", label: "Access apps" },
];

export function parseExposureTab(raw: string | null): ExposureTabId {
  switch (raw?.trim().toLowerCase()) {
    case "compute":
      return "compute";
    case "security-groups":
      return "security-groups";
    case "edge":
      return "edge";
    default:
      return "ingress";
  }
}

export function buildExposureTabSearch(
  current: URLSearchParams,
  nextTab: ExposureTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of TAB_SCOPED_QUERY_KEYS) {
    next.delete(key);
  }
  if (nextTab === "ingress") {
    next.delete("tab");
  } else {
    next.set("tab", nextTab);
  }
  return next;
}

export function parseComputeGroupBy(raw: string | null): ComputePostureGroupBy {
  switch (raw?.trim().toLowerCase()) {
    case "platform":
      return "platform";
    case "account_id":
      return "account_id";
    case "env":
      return "env";
    case "resource_type":
      return "resource_type";
    case "eol_status":
      return "eol_status";
    default:
      return "exposure_tier";
  }
}

export function parseCloudflareSection(raw: string | null): CloudflareEdgeSection {
  switch (raw?.trim().toLowerCase()) {
    case "dns_records":
      return "dns_records";
    case "zones":
      return "zones";
    case "waf_rulesets":
      return "waf_rulesets";
    case "access_apps":
      return "access_apps";
    default:
      return "all";
  }
}

export function parseOptionalBoolFilter(raw: string | null): "" | "true" | "false" {
  const v = raw?.trim().toLowerCase();
  if (v === "true" || v === "false") return v;
  return "";
}

export function parsePositiveLimit(raw: string | null, fallback: number, max = 100): number {
  const n = Number(raw);
  if (!Number.isFinite(n)) return fallback;
  const i = Math.trunc(n);
  if (i < 1 || i > max) return fallback;
  return i;
}

export function parseNonNegativeOffset(raw: string | null): number {
  const n = Number(raw);
  if (!Number.isFinite(n)) return 0;
  const i = Math.trunc(n);
  return i >= 0 && i <= 100000 ? i : 0;
}

export function isUnknownBucket(key: string): boolean {
  const normalized = key.trim().toLowerCase();
  return (
    normalized === "" ||
    normalized === "unknown" ||
    normalized === "unattributed" ||
    normalized === "uncategorized"
  );
}

// List endpoint GET /api/v0/security/compute-posture does not accept an
// eol_status filter (only eol_only=true|false), so eol_status summary buckets
// are informational rollups only.
export function isRollupOnlyComputeGroup(groupBy: ComputePostureGroupBy): boolean {
  return groupBy === "eol_status";
}

export function exposureTierTone(tier: string): BadgeTone {
  const upper = tier.trim().toUpperCase();
  if (upper.includes("DIRECT") || upper === "PUBLIC") return "crit";
  if (upper.includes("EDGE") || upper.includes("PUBLIC")) return "warn";
  if (upper === "PRIVATE" || upper === "INTERNAL") return "teal";
  return "neutral";
}

export function eolStatusTone(status: string): BadgeTone {
  const upper = status.trim().toUpperCase();
  if (
    upper === "EOL" ||
    upper === "END_OF_LIFE" ||
    upper === "EXPIRED" ||
    upper === "UNSUPPORTED"
  ) {
    return "crit";
  }
  if (upper.includes("APPROACHING") || upper.includes("EXTENDED")) return "warn";
  if (upper === "ACTIVE" || upper === "SUPPORTED") return "teal";
  return "neutral";
}

export function riskFlagTone(flag: string): BadgeTone {
  switch (flag.trim().toLowerCase()) {
    case "ssh":
    case "db_ports":
    case "public_non_web":
      return "crit";
    case "public_all_egress":
      return "warn";
    default:
      return "neutral";
  }
}

export function bypassStateTone(state: string, risk: boolean): BadgeTone {
  const lower = state.trim().toLowerCase();
  if (risk || lower === "bypass_risk") return "crit";
  if (lower === "protected") return "teal";
  return "neutral";
}

export function formatRulePorts(
  protocol: string,
  fromPort: number | null,
  toPort: number | null,
): string {
  if (protocol === "-1" || protocol.toLowerCase() === "all") return "all ports";
  if (fromPort === null && toPort === null) return "any";
  if (fromPort !== null && (toPort === null || toPort === fromPort)) return String(fromPort);
  if (fromPort === null && toPort !== null) return String(toPort);
  return `${fromPort}-${toPort}`;
}

export function shortDigest(digest: string): string {
  const trimmed = digest.trim();
  if (trimmed.length <= 24) return trimmed;
  return `${trimmed.slice(0, 19)}…`;
}
