import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import { IncidentContextPage } from "../IncidentContextPage";

function LocationProbe(): React.JSX.Element {
  const loc = useLocation();
  return <output data-testid="loc">{loc.pathname + loc.search}</output>;
}

function makeClient() {
  const calls: string[] = [];
  const get = vi.fn(async (path: string) => {
    calls.push(path);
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
              num_loops: 3,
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
    if (path.startsWith("/api/v0/incidents/oncall")) {
      return {
        data: {
          schedules: [
            {
              schedule_id: "PSCH1",
              scope_id: "pd-prod",
              provider: "pagerduty",
              name: "Payments Primary On-Call",
              time_zone: "UTC",
              escalation_policy_ids: ["PEPOL1"],
              current_on_calls: [
                {
                  user_id: "PU1",
                  display_name: "Jordan Lee",
                  escalation_level: 1,
                  escalation_policy_id: "PEPOL1",
                  start: "2026-12-14T00:00:00-05:00",
                  end: "2026-12-14T09:00:00-05:00",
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
    }
    if (path.includes("/context?")) {
      return {
        data: {
          incident: {
            provider: "pagerduty",
            provider_incident_id: "PINC100",
            scope_id: "pd-prod",
            title: "Checkout latency spike",
            status: "triggered",
            urgency: "high",
            service: { id: "PSVC1", summary: "checkout-api" },
          },
          evidence_path: [],
          missing_evidence: [],
          ambiguous_evidence: [],
          related_changes: [],
          timeline: [],
        },
        error: null,
        truth: null,
      };
    }
    if (path.includes("cursor=page-2")) {
      return {
        data: {
          incidents: [
            {
              scope_id: "pd-prod",
              provider: "pagerduty",
              incident_id: "PINC200",
              title: "Search timeout page 2",
              status: "resolved",
              urgency: "low",
              service_id: "PSVC2",
              service_name: "search-api",
              team_ids: [],
              team_names: [],
              alert_count: 1,
              triggering_alerts: [],
              created_at: "2026-12-14T09:00:00Z",
              observed_at: "2026-12-14T09:05:00Z",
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
        incidents: [
          {
            scope_id: "pd-prod",
            provider: "pagerduty",
            incident_id: "PINC100",
            incident_number: "9001",
            title: "Checkout latency spike",
            status: "triggered",
            urgency: "high",
            service_id: "PSVC1",
            service_name: "checkout-api",
            escalation_policy_id: "PEPOL1",
            escalation_policy_name: "Checkout Primary",
            team_ids: ["PT1"],
            team_names: ["Payments"],
            alert_count: 2,
            triggered_by_rule: "HighErrorRate",
            triggering_alerts: [],
            created_at: "2026-12-14T10:00:00-05:00",
            observed_at: "2026-12-14T10:02:00-05:00",
          },
        ],
        count: 1,
        limit: 50,
        truncated: true,
        next_cursor: "page-2",
      },
      error: null,
      truth: null,
    };
  });
  return { calls, client: { get } as unknown as EshuApiClient };
}

function renderWorkbench(entry: string, client: EshuApiClient) {
  const element = (
    <>
      <IncidentContextPage
        client={client}
        model={modelFromSnapshot(emptySnapshot("live"))}
        onOpenService={vi.fn()}
      />
      <LocationProbe />
    </>
  );
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route element={element} path="/incidents" />
        <Route element={element} path="/incidents/:incidentId/context" />
      </Routes>
    </MemoryRouter>,
  );
}

describe("Incidents 4-tab workbench", () => {
  it("loads Fleet Incidents on bare /incidents with zero inactive-tab requests, paginates with cursor, and jumps into Incident Context on click", async () => {
    const { calls, client } = makeClient();
    renderWorkbench("/incidents", client);

    expect(await screen.findByText("Checkout latency spike")).toBeInTheDocument();
    expect(screen.getByText("2026-12-14 15:00:00 UTC")).toBeInTheDocument();
    expect(calls).toEqual(["/api/v0/incidents?limit=50"]);

    // Cursor pagination Next -> Previous
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Search timeout page 2")).toBeInTheDocument();
    expect(calls).toContain("/api/v0/incidents?limit=50&cursor=page-2");

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("Checkout latency spike")).toBeInTheDocument();

    // One-click row inspect -> opens Incident Context tab on canonical URL
    fireEvent.click(screen.getByRole("button", { name: "Inspect →" }));
    await waitFor(() =>
      expect(screen.getByTestId("loc")).toHaveTextContent(
        "/incidents/PINC100/context?provider=pagerduty&scope_id=pd-prod&service_id=PSVC1",
      ),
    );
    expect(await screen.findByTestId("incidents-context-tab")).toBeInTheDocument();
  });

  it("lazily mounts Services & Escalation and On-Call Schedules tabs only when activated", async () => {
    const { calls, client } = makeClient();
    renderWorkbench("/incidents?tab=services", client);

    expect(await screen.findByText("checkout-api")).toBeInTheDocument();
    expect(calls).toEqual(["/api/v0/incidents/services?limit=50"]);

    expect(screen.getByRole("button", { name: "PagerDuty Services" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    // 2-rune emoji query must disable Apply on Services tab too
    fireEvent.change(screen.getByLabelText("Search name (min 3 chars)"), {
      target: { value: "🔥a" },
    });
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    fireEvent.change(screen.getByLabelText("Search name (min 3 chars)"), {
      target: { value: "" },
    });

    fireEvent.click(screen.getByRole("button", { name: "Escalation Policies" }));
    expect(screen.getByRole("button", { name: "Escalation Policies" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(await screen.findByText("Checkout Primary")).toBeInTheDocument();
    expect(calls).toContain("/api/v0/incidents/escalation-policies?limit=50");

    fireEvent.click(screen.getByRole("tab", { name: "On-Call Schedules" }));
    expect(await screen.findByText("Payments Primary On-Call")).toBeInTheDocument();
    expect(screen.getByText("Jordan Lee")).toBeInTheDocument();
    expect(screen.getByText(/until 2026-12-14 14:00 UTC/)).toBeInTheDocument();
    // 2-rune emoji query must disable Apply on On-Call tab too
    fireEvent.change(screen.getByLabelText("Search schedule name (min 3 chars)"), {
      target: { value: "🔥a" },
    });
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    expect(calls).toContain("/api/v0/incidents/oncall?limit=50");
  });

  it("retains keyboard focus across ArrowRight tab navigation, enforces 3-char search guard, and drops stale cursor on filter change", async () => {
    const { calls, client } = makeClient();
    renderWorkbench("/incidents", client);

    expect(await screen.findByText("Checkout latency spike")).toBeInTheDocument();

    // 3-character search guard disables Apply and shows hint
    fireEvent.change(screen.getByLabelText("Search title (min 3 chars)"), {
      target: { value: "ab" },
    });
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    expect(screen.getByText(/Enter at least 3 characters/)).toBeInTheDocument();

    // Advance to page 2, then change status filter -> next request must NOT send stale cursor=page-2
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Search timeout page 2")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Status"), { target: { value: "triggered" } });
    await waitFor(() =>
      expect(calls[calls.length - 1]).toBe("/api/v0/incidents?limit=50&status=triggered"),
    );

    // ArrowRight from Fleet Incidents -> Incident Context keeps keyboard focus on the new tab
    const fleetTab = screen.getByRole("tab", { name: "Fleet Incidents" });
    const ctxTab = screen.getByRole("tab", { name: "Incident Context" });
    fleetTab.focus();
    expect(document.activeElement).toBe(fleetTab);
    fireEvent.keyDown(fleetTab, { key: "ArrowRight" });
    await waitFor(() => expect(ctxTab).toHaveAttribute("aria-selected", "true"));
    expect(document.activeElement).toBe(ctxTab);
  });

  it("wraps all Incidents tables in keyboard-focusable horizontal scroll regions and uses em-dash placeholders before data loads", async () => {
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "incidentsWorkbench.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      // Unloaded Fleet + Context stat tiles render em-dash placeholders, never ASCII hyphens
      const pendingClient = {
        get: vi.fn(() => new Promise(() => {})),
      } as unknown as EshuApiClient;
      const { unmount } = renderWorkbench("/incidents", pendingClient);
      expect(screen.getByText("Operations · Incidents & On-Call")).toBeInTheDocument();
      expect(screen.getByRole("region", { name: "Fleet incidents posture" })).toBeInTheDocument();
      const fleetTileValues = Array.from(document.querySelectorAll(".studio-bento-value")).map(
        (n) => n.textContent?.trim(),
      );
      expect(fleetTileValues).toEqual(["—", "—", "—", "—"]);

      fireEvent.click(screen.getByRole("tab", { name: "Incident Context" }));
      const ctxTileValues = Array.from(document.querySelectorAll(".stat-tile-body strong")).map(
        (n) => n.textContent?.trim(),
      );
      expect(ctxTileValues).toEqual(["—", "—", "—", "—"]);
      unmount();

      // All four tables sit inside named, keyboard-focusable horizontal scroll regions
      const { client } = makeClient();
      renderWorkbench("/incidents", client);
      for (const name of ["Incidents table"]) {
        const region = await screen.findByRole("region", { name });
        expect(region).toHaveAttribute("tabindex", "0");
        expect(window.getComputedStyle(region).overflowX).toBe("auto");
      }

      fireEvent.click(screen.getByRole("tab", { name: "Services & Escalation" }));
      const svcRegion = await screen.findByRole("region", { name: "PagerDuty services table" });
      expect(svcRegion).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(svcRegion).overflowX).toBe("auto");

      fireEvent.click(screen.getByRole("button", { name: "Escalation Policies" }));
      const polRegion = await screen.findByRole("region", { name: "Escalation policies table" });
      expect(polRegion).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(polRegion).overflowX).toBe("auto");

      fireEvent.click(screen.getByRole("tab", { name: "On-Call Schedules" }));
      const onCallRegion = await screen.findByRole("region", { name: "On-call schedules table" });
      expect(onCallRegion).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(onCallRegion).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});
