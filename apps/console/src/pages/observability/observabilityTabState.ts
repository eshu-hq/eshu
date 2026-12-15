// pages/observability/observabilityTabState.ts
// URL query-string state helpers for the 4-tab /observability workbench.

export type ObservabilityTabId = "coverage" | "dashboards" | "rules" | "signals";

export interface ObservabilityTabDef {
  readonly id: ObservabilityTabId;
  readonly label: string;
  readonly description: string;
}

export const OBSERVABILITY_TABS: readonly ObservabilityTabDef[] = [
  {
    id: "coverage",
    label: "Coverage & Matrix",
    description:
      "Signal sources, provider breakdown, target × signal matrix, and coverage correlations.",
  },
  {
    id: "dashboards",
    label: "Dashboards",
    description: "Browse fleet Grafana dashboards, folders, tags, and referenced metrics.",
  },
  {
    id: "rules",
    label: "Rules & Alerts",
    description: "Inspect alert rules, recording rules, and active firing alerts across providers.",
  },
  {
    id: "signals",
    label: "Signals & Telemetry",
    description: "Browse log streams, traced services, service graph edges, and scrape targets.",
  },
] as const;

export function parseObservabilityTab(raw: string | null): ObservabilityTabId {
  if (raw === "coverage" || raw === "dashboards" || raw === "rules" || raw === "signals") {
    return raw;
  }
  return "coverage";
}

export function buildObservabilityTabSearch(nextTab: ObservabilityTabId): URLSearchParams {
  const next = new URLSearchParams();
  if (nextTab !== "coverage") {
    next.set("tab", nextTab);
  }
  return next;
}
