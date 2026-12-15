import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  loadEscalationPolicies,
  loadFleetIncidents,
  loadOnCallSchedules,
  loadPagerDutyServices,
} from "./incidentFleet";

describe("incidentFleet API loaders", () => {
  it("loads fleet incidents with filter encoding, cursor pagination, and min-3 q guard", async () => {
    const get = vi.fn(async (_path: string) => ({
      data: {
        incidents: [
          {
            scope_id: "pagerduty:account:acme",
            provider: "pagerduty",
            incident_id: "PINC100",
            incident_number: "4201",
            title: "Checkout latency spike",
            status: "triggered",
            severity: "sev1",
            urgency: "high",
            service_id: "PSVC1",
            service_name: "checkout-api",
            escalation_policy_id: "PEPOL1",
            escalation_policy_name: "Checkout Primary",
            team_ids: ["PT1"],
            team_names: ["Payments"],
            alert_count: 3,
            triggered_by_rule: "HighErrorRate",
            sanitized_html_url: "https://pagerduty.example/incidents/PINC100",
            triggering_alerts: [
              {
                alert_id: "PAL1",
                status: "triggered",
                severity: "critical",
                summary: "5xx rate > 5%",
                source: "mimir",
                rule_name: "HighErrorRate",
              },
            ],
            created_at: "2026-12-14T10:00:00Z",
            observed_at: "2026-12-14T10:02:00Z",
          },
        ],
        count: 1,
        limit: 50,
        truncated: true,
        next_cursor: "cur-2",
        pagination: {
          mode: "cursor",
          returned: 1,
          limit: 50,
          has_more: true,
          next_cursor: "cur-2",
        },
      },
      error: null,
      truth: null,
    }));
    const client = { get } as unknown as EshuApiClient;

    // Short q (< 3 chars) must be omitted so Go doesn't reject with 400 minLength=3.
    const page1 = await loadFleetIncidents(client, {
      q: "ab",
      status: "triggered",
      urgency: "high",
      limit: 500, // clamped to 200
    });
    expect(get).toHaveBeenCalledWith(
      "/api/v0/incidents?limit=200&status=triggered&urgency=high",
      undefined,
    );
    expect(page1.rows).toHaveLength(1);
    expect(page1.rows[0]?.incidentId).toBe("PINC100");
    expect(page1.rows[0]?.serviceName).toBe("checkout-api");
    expect(page1.rows[0]?.alertCount).toBe(3);
    expect(page1.rows[0]?.triggeringAlerts[0]?.ruleName).toBe("HighErrorRate");
    expect(page1.truncated).toBe(true);
    expect(page1.nextCursor).toBe("cur-2");

    await loadFleetIncidents(client, { q: "latency", cursor: "cur-2", limit: 25 });
    expect(get).toHaveBeenLastCalledWith(
      "/api/v0/incidents?limit=25&q=latency&cursor=cur-2",
      undefined,
    );

    // Lower clamp (0 or negative -> 1) and Unicode codepoint guard (2 runes with emoji omitted).
    await loadFleetIncidents(client, { q: "🔥a", limit: 0 });
    expect(get).toHaveBeenLastCalledWith("/api/v0/incidents?limit=1", undefined);
    await loadFleetIncidents(client, { limit: -5 });
    expect(get).toHaveBeenLastCalledWith("/api/v0/incidents?limit=1", undefined);
  });

  it("loads PagerDuty services, escalation policies, and on-call schedules", async () => {
    const get = vi.fn(async (path: string) => {
      if (path.startsWith("/api/v0/incidents/services")) {
        return {
          data: {
            services: [
              {
                service_id: "PSVC1",
                scope_id: "pd-prod",
                entity_kind: "service",
                provider: "pagerduty",
                name: "checkout-api",
                status: "active",
                declared_match_state: "matched",
                escalation_policy_id: "PEPOL1",
                escalation_policy_name: "Checkout Primary",
                team_ids: ["PT1"],
                team_names: ["Payments"],
                observed_at: "2026-12-14T10:00:00Z",
              },
            ],
            count: 1,
            limit: 50,
            truncated: false,
          },
          error: null,
          truth: null,
        };
      }
      if (path.startsWith("/api/v0/incidents/escalation-policies")) {
        return {
          data: {
            escalation_policies: [
              {
                escalation_policy_id: "PEPOL1",
                scope_id: "pd-prod",
                provider: "pagerduty",
                name: "Checkout Primary",
                num_loops: 2,
                service_ids: ["PSVC1"],
                service_names: ["checkout-api"],
                team_ids: ["PT1"],
                team_names: ["Payments"],
                observed_at: "2026-12-14T10:00:00Z",
              },
            ],
            count: 1,
            limit: 50,
            truncated: false,
          },
          error: null,
          truth: null,
        };
      }
      return {
        data: {
          schedules: [
            {
              schedule_id: "PSCH1",
              scope_id: "pd-prod",
              provider: "pagerduty",
              name: "Payments Primary On-Call",
              time_zone: "America/New_York",
              escalation_policy_ids: ["PEPOL1"],
              current_on_calls: [
                {
                  user_id: "PU1",
                  display_name: "Alex Rivera",
                  escalation_level: 1,
                  escalation_policy_id: "PEPOL1",
                  start: "2026-12-14T08:00:00Z",
                  end: "2026-12-15T08:00:00Z",
                },
              ],
              team_ids: ["PT1"],
              team_names: ["Payments"],
              observed_at: "2026-12-14T10:00:00Z",
            },
          ],
          count: 1,
          limit: 50,
          truncated: false,
        },
        error: null,
        truth: null,
      };
    });
    const client = { get } as unknown as EshuApiClient;

    const svcs = await loadPagerDutyServices(client, { q: "check" });
    expect(svcs.rows[0]?.name).toBe("checkout-api");
    expect(svcs.rows[0]?.declaredMatchState).toBe("matched");

    const pols = await loadEscalationPolicies(client, { serviceId: "PSVC1" });
    expect(pols.rows[0]?.numLoops).toBe(2);
    expect(pols.rows[0]?.serviceNames).toEqual(["checkout-api"]);

    const scheds = await loadOnCallSchedules(client, { q: "Payments" });
    expect(scheds.rows[0]?.currentOnCalls[0]?.displayName).toBe("Alex Rivera");
    expect(scheds.rows[0]?.currentOnCalls[0]?.escalationLevel).toBe(1);
  });

  it("throws EshuEnvelopeError when the backend returns an envelope error", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: null,
        error: { code: "invalid_cursor", message: "cursor does not match filters" },
        truth: null,
      })),
    } as unknown as EshuApiClient;

    await expect(loadFleetIncidents(client, { cursor: "bad" })).rejects.toThrow(
      /invalid_cursor: cursor does not match filters/,
    );
  });
});
