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
