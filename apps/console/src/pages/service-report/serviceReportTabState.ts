// pages/service-report/serviceReportTabState.ts
// Shared tab definitions, URL parsing/building, and cross-tab cleanup keys for
// the /service-report investigation workbench. Mirrors the exposure workbench
// standard: the default tab owns the bare route (no ?tab=), inactive tabs
// issue zero requests, and tab-scoped filter keys are cleared on switch.

export type ServiceReportTabId = "packet" | "context" | "gaps";

export interface ServiceReportTabDef {
  readonly description: string;
  readonly id: ServiceReportTabId;
  readonly label: string;
}

export const SERVICE_REPORT_TABS: readonly ServiceReportTabDef[] = [
  {
    description: "Bounded investigation packet with findings, scope, and citations",
    id: "packet",
    label: "Investigation Packet & Citations",
  },
  {
    description: "Bounded runtime context, infrastructure, and cloud rows",
    id: "context",
    label: "Runtime Context & Infrastructure",
  },
  {
    description: "Coverage gaps, truncation bounds, and raw packet sections",
    id: "gaps",
    label: "Evidence Gaps & Raw Sections",
  },
];

// Query keys scoped to a single tab; cleared when switching tabs so client-side
// pagination and filters never leak across tabs while deep links survive.
export const SERVICE_REPORT_TAB_SCOPED_KEYS: readonly string[] = ["page", "section", "q", "limit"];

export function parseServiceReportTab(raw: string | null): ServiceReportTabId {
  switch (raw?.trim().toLowerCase()) {
    case "context":
      return "context";
    case "gaps":
      return "gaps";
    default:
      return "packet";
  }
}

export function buildServiceReportTabSearch(
  current: URLSearchParams,
  nextTab: ServiceReportTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of SERVICE_REPORT_TAB_SCOPED_KEYS) {
    next.delete(key);
  }
  if (nextTab === "packet") {
    next.delete("tab");
  } else {
    next.set("tab", nextTab);
  }
  return next;
}
