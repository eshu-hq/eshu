// pages/security/securityTriageFormat.ts
// Pure formatting and keyboard helpers shared by Security Command tabs.

import type React from "react";

import type { SecurityFindingRow } from "../../api/securityCommandTypes";

export function extractCveId(f: SecurityFindingRow): string | null {
  if (f.cve_id) return f.cve_id;
  const match = `${f.title} ${f.finding_type}`.match(/CVE-\d{4}-\d{4,7}/i);
  return match ? match[0].toUpperCase() : null;
}

export function handleRowKeyDown(
  event: React.KeyboardEvent<HTMLTableRowElement>,
  onSelect: () => void,
): void {
  if (event.target !== event.currentTarget) return;
  if (event.key === "Enter" || event.key === " ") {
    event.preventDefault();
    onSelect();
  }
}

export function severityPillClass(sev: string): string {
  switch (sev.toUpperCase()) {
    case "CRITICAL":
      return "sec-pill sec-pill-crit";
    case "HIGH":
      return "sec-pill sec-pill-high";
    case "MEDIUM":
      return "sec-pill sec-pill-med";
    case "LOW":
      return "sec-pill sec-pill-ok";
    default:
      return "sec-pill";
  }
}

export function formatShortTime(ts?: string): string {
  if (!ts) return "—";
  const parsed = Date.parse(ts);
  if (Number.isNaN(parsed)) return ts;
  return new Date(parsed).toISOString().replace("T", " ").slice(0, 16) + "Z";
}
