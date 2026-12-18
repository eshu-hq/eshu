// pages/vuln/vulnTabState.ts
// URL-owned tab selection and CVE resolution helpers for the 3-tab
// Vulnerability Detail Workbench.

import type { VulnDetail } from "../../api/vulnerability";

export type VulnDetailTab = "overview" | "correlation" | "evidence";

export interface VulnDetailTabEntry {
  readonly id: VulnDetailTab;
  readonly label: string;
}

export const VULN_DETAIL_TABS: readonly VulnDetailTabEntry[] = [
  { id: "overview", label: "Overview & impact" },
  { id: "correlation", label: "6-stage correlation" },
  { id: "evidence", label: "Source & CPE evidence" },
];

export function vulnTabFromSearch(params: URLSearchParams): VulnDetailTab {
  const raw = (params.get("tab") ?? "").trim().toLowerCase();
  if (raw === "correlation" || raw === "evidence") return raw;
  return "overview";
}

export function vulnSearchWithTab(params: URLSearchParams, next: VulnDetailTab): URLSearchParams {
  const copy = new URLSearchParams(params);
  if (next === "overview") {
    copy.delete("tab");
  } else {
    copy.set("tab", next);
  }
  return copy;
}

const CVE_PATTERN = /^CVE-\d{4}-\d{4,}$/i;

export function resolveCorrelationCveId(id: string, detail: VulnDetail | null): string | null {
  const trimmed = id.trim();
  if (CVE_PATTERN.test(trimmed)) return trimmed.toUpperCase();
  if (detail) {
    for (const candidate of detail.cveIds) {
      const clean = candidate.trim();
      if (CVE_PATTERN.test(clean)) return clean.toUpperCase();
    }
  }
  return null;
}

export function formatOrdinal(n: number): string {
  const mod100 = n % 100;
  if (mod100 >= 11 && mod100 <= 13) return `${n}th`;
  switch (n % 10) {
    case 1:
      return `${n}st`;
    case 2:
      return `${n}nd`;
    case 3:
      return `${n}rd`;
    default:
      return `${n}th`;
  }
}

export function cweHref(cwe: string): string | null {
  const match = cwe.match(/CWE-(\d+)/i);
  return match ? `https://cwe.mitre.org/data/definitions/${match[1]}.html` : null;
}

export interface VulnBadgePresentation {
  readonly label: string;
  readonly tone: "crit" | "warn" | "teal" | "neutral";
}

function humanizeToken(raw: string): string {
  const spaced = raw.trim().replaceAll(/[_-]+/g, " ").replaceAll(/\s+/g, " ");
  if (!spaced) return "—";
  return spaced.charAt(0).toUpperCase() + spaced.slice(1);
}

// Translates backend impact_status tokens into plain-English labels.
export function formatImpactStatus(status: string): VulnBadgePresentation {
  switch (status.trim().toLowerCase()) {
    case "affected_exact":
    case "vulnerable":
      return { label: "Vulnerable", tone: "crit" };
    case "affected_derived":
    case "affected_range":
      return { label: "Likely vulnerable", tone: "warn" };
    case "not_affected_known_fixed":
      return { label: "Patched", tone: "teal" };
    case "not_affected":
      return { label: "Not affected", tone: "teal" };
    case "unknown":
      return { label: "Needs review", tone: "warn" };
    default:
      return { label: humanizeToken(status), tone: "warn" };
  }
}

// Translates backend runtime_reachability tokens into human-readable exposure
// badges so engineers immediately know whether code calls the package or if
// usage is unverified.
export function formatExposureLabel(value: string | null): VulnBadgePresentation | null {
  if (!value || !value.trim()) return null;
  const norm = value.trim().toLowerCase();
  switch (norm) {
    case "package_api_call":
    case "package_api_scip_call":
    case "python_parser_call":
    case "python_scip_call":
      return { label: "Called in code", tone: "crit" };
    case "package_api_import":
    case "python_parser_import":
    case "python_parser_decorator":
    case "package_import_reachable":
      return { label: "Imported in code", tone: "warn" };
    case "package_api_reexport":
      return { label: "Re-exported", tone: "warn" };
    case "package_api_unknown":
    case "package_api_missing_evidence":
    case "unknown":
      return { label: "Usage unknown", tone: "warn" };
    case "package_api_ambiguous":
      return { label: "Usage ambiguous", tone: "warn" };
    case "deployed_image":
    case "deployed_active":
      return { label: "Deployed in runtime", tone: "crit" };
    case "image_os_package":
      return { label: "In container OS", tone: "warn" };
    case "image_sbom":
      return { label: "In container SBOM", tone: "warn" };
    case "host_sbom":
    case "ami_sbom":
      return { label: "In host SBOM", tone: "warn" };
    case "ssm_host":
      return { label: "Installed on host", tone: "crit" };
    case "manifest_dependency":
      return { label: "Declared in manifest", tone: "neutral" };
    case "jvm_package_api_reachable":
      return { label: "Called in JVM code", tone: "crit" };
    case "not_called":
      return { label: "Not called", tone: "teal" };
    case "known_fixed":
      return { label: "Fixed", tone: "teal" };
    default:
      if (norm.includes("not_reachable")) return { label: "Not reachable", tone: "teal" };
      if (norm.includes("active") || norm.includes("deployed") || norm.includes("reachable")) {
        return { label: "Reachable in code", tone: "crit" };
      }
      if (norm.includes("unknown") || norm.includes("unverified")) {
        return { label: "Usage unknown", tone: "warn" };
      }
      return { label: humanizeToken(value), tone: "neutral" };
  }
}

function safeDecodeURIComponent(segment: string): string {
  try {
    return decodeURIComponent(segment);
  } catch {
    return segment;
  }
}

// Strips registry URI / purl prefixes (e.g. "npm://registry.npmjs.org/axios",
// "pkg:npm/%40babel/core") for display while callers retain the raw ID for API filters.
export function formatPackageDisplayName(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return raw;
  const registryMatch = trimmed.match(/^[a-z0-9+.-]+:\/\/[^/]+\/(.+)$/i);
  if (registryMatch?.[1]) return safeDecodeURIComponent(registryMatch[1]);
  const purlMatch = trimmed.match(/^pkg:[^/]+\/(.+)$/i);
  if (purlMatch?.[1]) return safeDecodeURIComponent(purlMatch[1]);
  return trimmed;
}

// Detects synthetic internal workload/repository keys (e.g. "workload:repository:r_bb00046d")
// so row subtitles stay human-readable.
export function isSyntheticWorkloadId(value: string | undefined | null): boolean {
  if (!value) return true;
  const trimmed = value.trim();
  return (
    trimmed === "" ||
    trimmed.startsWith("workload:repository:") ||
    trimmed.startsWith("repository:")
  );
}
