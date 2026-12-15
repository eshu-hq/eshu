// pages/incidents/incidentsTabState.ts
// URL query-string state helpers for the 4-tab /incidents workbench.

export type IncidentsTabId = "fleet" | "context" | "services" | "oncall";

export interface IncidentsTabDef {
  readonly id: IncidentsTabId;
  readonly label: string;
  readonly description: string;
}

export const INCIDENTS_TABS: readonly IncidentsTabDef[] = [
  {
    id: "fleet",
    label: "Fleet Incidents",
    description:
      "Browse observed incidents across PagerDuty and incident providers with cursor pagination.",
  },
  {
    id: "context",
    label: "Incident Context",
    description:
      "Inspect code-to-cloud evidence path, missing/ambiguous slots, related changes, and timeline.",
  },
  {
    id: "services",
    label: "Services & Escalation",
    description: "Browse PagerDuty technical/business services and escalation policies.",
  },
  {
    id: "oncall",
    label: "On-Call Schedules",
    description: "Inspect active on-call schedules and redacted responder shifts.",
  },
] as const;

export function parseIncidentsTab(raw: string | null, hasIncidentAnchor: boolean): IncidentsTabId {
  if (raw === "fleet" || raw === "context" || raw === "services" || raw === "oncall") {
    return raw;
  }
  return hasIncidentAnchor ? "context" : "fleet";
}

export function buildIncidentsTabSearch(
  current: URLSearchParams,
  nextTab: IncidentsTabId,
): URLSearchParams {
  const next = new URLSearchParams();
  if (nextTab === "context") {
    for (const key of [
      "incident_id",
      "incidentId",
      "provider",
      "scope_id",
      "scopeId",
      "service_id",
      "serviceId",
      "since",
      "until",
      "limit",
    ]) {
      const value = current.get(key);
      if (value !== null) next.set(key, value);
    }
  }
  if (nextTab !== "fleet") {
    next.set("tab", nextTab);
  }
  return next;
}
