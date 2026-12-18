import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { ObservabilityPage } from "../ObservabilityPage";

function makeClient() {
  const calls: string[] = [];
  const getJson = vi.fn(async (path: string) => {
    calls.push(path);
    return { correlations: [], truncated: false };
  });
  const get = vi.fn(async (path: string) => {
    calls.push(path);
    if (path.startsWith("/api/v0/observability/dashboards")) {
      if (path.includes("cursor=dash-2")) {
        return {
          data: {
            dashboards: [
              {
                asset_id: "dashboard:grafana:d2",
                asset_kind: "dashboard",
                provider: "grafana",
                source_class: "grafana",
                source_instance_id: "grafana-qa",
                provider_object_uid: "d2",
                title: "Postgres Replication Lag",
                name: "pg-lag",
                tags: ["postgres"],
                datasource_uids: [],
                referenced_metrics: ["pg_replication_lag"],
                labels: {},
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
          dashboards: [
            {
              asset_id: "dashboard:grafana:d1",
              asset_kind: "dashboard",
              provider: "grafana",
              source_class: "grafana",
              source_instance_id: "grafana-qa",
              provider_object_uid: "d1",
              title: "Checkout Golden Signals",
              name: "checkout-golden",
              folder_title: "Payments",
              service_name: "checkout-api",
              namespace: "payments",
              tags: ["tier-1"],
              datasource_uids: [],
              referenced_metrics: ["http_requests_total"],
              labels: {},
              observed_at: "2026-12-14T10:00:00Z",
            },
          ],
          count: 1,
          limit: 50,
          truncated: true,
          next_cursor: "dash-2",
        },
        error: null,
        truth: null,
      };
    }
    if (path.startsWith("/api/v0/observability/rules")) {
      return {
        data: {
          rules: [
            {
              asset_id: "active_alert:mimir:r1",
              asset_kind: "active_alert",
              provider: "mimir",
              source_class: "prometheus_mimir",
              source_instance_id: "mimir-qa",
              provider_object_uid: "r1",
              title: "CheckoutHighErrorRate",
              name: "CheckoutHighErrorRate",
              service_name: "checkout-api",
              state: "firing",
              severity: "critical",
              tags: [],
              datasource_uids: [],
              referenced_metrics: ["http_requests_total"],
              labels: {},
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
        signals: [
          {
            asset_id: "traced_service:tempo:checkout-api",
            asset_kind: "traced_service",
            provider: "tempo",
            source_class: "tempo",
            source_instance_id: "tempo-qa",
            provider_object_uid: "checkout-api",
            title: "checkout-api",
            name: "checkout-api",
            service_name: "checkout-api",
            namespace: "payments",
            state: "up",
            tags: [],
            datasource_uids: [],
            referenced_metrics: [],
            labels: {},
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
  return { calls, client: { get, getJson } as unknown as EshuApiClient };
}

describe("Observability 4-tab workbench", () => {
  it("loads only Coverage on initial open, then lazily mounts Dashboards with Next/Previous cursor pagination, Rules (including mimir provider), and Signals", async () => {
    const { calls, client } = makeClient();
    render(
      <MemoryRouter initialEntries={["/observability"]}>
        <Routes>
          <Route element={<ObservabilityPage client={client} />} path="/observability" />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByRole("heading", { name: "Coverage matrix" })).toBeInTheDocument();
    expect(calls.length).toBe(4);
    expect(calls.every((p) => p.includes("/coverage/correlations"))).toBe(true);

    // Switch to Dashboards -> loads dashboards, supports Next/Previous and drops stale cursor on filter change
    fireEvent.click(screen.getByRole("tab", { name: "Dashboards" }));
    expect(await screen.findByText("Checkout Golden Signals")).toBeInTheDocument();
    expect(calls).toContain("/api/v0/observability/dashboards?limit=50");

    // 3-char query guard disables Apply and shows hint
    fireEvent.change(screen.getByLabelText("Search dashboard title (min 3 chars)"), {
      target: { value: "ab" },
    });
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    expect(screen.getByText(/Enter at least 3 characters/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Postgres Replication Lag")).toBeInTheDocument();
    expect(calls).toContain("/api/v0/observability/dashboards?limit=50&cursor=dash-2");

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("Checkout Golden Signals")).toBeInTheDocument();

    // Advance to page 2, then change provider filter -> stale cursor must be dropped
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Postgres Replication Lag")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Provider"), { target: { value: "grafana" } });
    await waitFor(() =>
      expect(calls[calls.length - 1]).toBe(
        "/api/v0/observability/dashboards?limit=50&provider=grafana",
      ),
    );

    // Switch to Rules & Alerts -> supports mimir provider distinctly and exposes aria-pressed on pills
    fireEvent.click(screen.getByRole("tab", { name: "Rules & Alerts" }));
    expect(await screen.findByText("CheckoutHighErrorRate")).toBeInTheDocument();
    const activeAlertsBtn = screen.getByRole("button", { name: "Active alerts" });
    expect(activeAlertsBtn).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(activeAlertsBtn);
    expect(activeAlertsBtn).toHaveAttribute("aria-pressed", "true");
    await waitFor(() =>
      expect(calls).toContain("/api/v0/observability/rules?limit=50&asset_kind=active_alert"),
    );
    fireEvent.change(screen.getByLabelText("Provider"), { target: { value: "mimir" } });
    await waitFor(() =>
      expect(calls[calls.length - 1]).toBe(
        "/api/v0/observability/rules?limit=50&asset_kind=active_alert&provider=mimir",
      ),
    );

    // Switch to Signals & Telemetry -> exposes aria-pressed on pills
    fireEvent.click(screen.getByRole("tab", { name: "Signals & Telemetry" }));
    expect(await screen.findByText("traced service")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "All signals" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(calls).toContain("/api/v0/observability/signals?limit=50");
  });

  it("deep-links directly to ?tab=rules without issuing coverage requests", async () => {
    const { calls, client } = makeClient();
    render(
      <MemoryRouter initialEntries={["/observability?tab=rules"]}>
        <Routes>
          <Route element={<ObservabilityPage client={client} />} path="/observability" />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("CheckoutHighErrorRate")).toBeInTheDocument();
    expect(calls).toEqual(["/api/v0/observability/rules?limit=50"]);
  });

  it("keeps Previous button visible when page 2 fails so users are never stranded", async () => {
    let page2Attempted = false;
    const get = vi.fn(async (path: string) => {
      if (path.includes("cursor=dash-2")) {
        page2Attempted = true;
        return {
          data: null,
          error: { code: "backend_unavailable", message: "page 2 failed" },
          truth: null,
        };
      }
      return {
        data: {
          dashboards: [
            {
              asset_id: "dashboard:grafana:d1",
              asset_kind: "dashboard",
              provider: "grafana",
              source_class: "grafana",
              source_instance_id: "grafana-qa",
              provider_object_uid: "d1",
              title: "Checkout Golden Signals",
              name: "checkout-golden",
              tags: [],
              datasource_uids: [],
              referenced_metrics: [],
              labels: {},
              observed_at: "2026-12-14T10:00:00Z",
            },
          ],
          count: 1,
          limit: 50,
          truncated: true,
          next_cursor: "dash-2",
        },
        error: null,
        truth: null,
      };
    });
    const client = { get, getJson: vi.fn() } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/observability?tab=dashboards"]}>
        <Routes>
          <Route element={<ObservabilityPage client={client} />} path="/observability" />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByText("Checkout Golden Signals")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/Failed to load:.*page 2 failed/)).toBeInTheDocument();
    expect(page2Attempted).toBe(true);
    expect(screen.queryByText(/No observability dashboards match/)).not.toBeInTheDocument();

    const prevBtn = screen.getByRole("button", { name: "Previous" });
    expect(prevBtn).toBeEnabled();
    fireEvent.click(prevBtn);
    expect(await screen.findByText("Checkout Golden Signals")).toBeInTheDocument();
  });

  it("wraps all Observability tables in keyboard-focusable horizontal scroll regions, uses em-dash loading tiles, and formats large coverage counts via fmt()", async () => {
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "observabilityWorkbench.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      // Loading state uses em-dash placeholders on Coverage and Rules stat tiles
      const pendingClient = {
        get: vi.fn(() => new Promise(() => {})),
        getJson: vi.fn(() => new Promise(() => {})),
      } as unknown as EshuApiClient;
      const pendingView = render(
        <MemoryRouter initialEntries={["/observability"]}>
          <Routes>
            <Route element={<ObservabilityPage client={pendingClient} />} path="/observability" />
          </Routes>
        </MemoryRouter>,
      );
      expect(
        Array.from(document.querySelectorAll(".studio-bento-value")).map((n) =>
          n.textContent?.trim(),
        ),
      ).toEqual(["—", "—", "—", "loading"]);
      fireEvent.click(screen.getByRole("tab", { name: "Rules & Alerts" }));
      expect(
        Array.from(document.querySelectorAll(".stat-tile-body strong")).map((n) =>
          n.textContent?.trim(),
        ),
      ).toEqual(["—", "—", "—", "—"]);
      pendingView.unmount();

      // Every table across all four Observability tabs has an accessible horizontal scroll region
      const { client } = makeClient();
      const tabsView = render(
        <MemoryRouter initialEntries={["/observability"]}>
          <Routes>
            <Route element={<ObservabilityPage client={client} />} path="/observability" />
          </Routes>
        </MemoryRouter>,
      );
      for (const name of [
        "Coverage by provider table",
        "Target by signal coverage matrix",
        "Observability coverage correlations table",
      ]) {
        const region = await screen.findByRole("region", { name });
        expect(region).toHaveAttribute("tabindex", "0");
        expect(window.getComputedStyle(region).overflowX).toBe("auto");
      }

      fireEvent.click(screen.getByRole("tab", { name: "Dashboards" }));
      const dashRegion = await screen.findByRole("region", {
        name: "Observability dashboards table",
      });
      expect(dashRegion).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(dashRegion).overflowX).toBe("auto");

      fireEvent.click(screen.getByRole("tab", { name: "Rules & Alerts" }));
      const rulesRegion = await screen.findByRole("region", {
        name: "Observability rules and alerts table",
      });
      expect(rulesRegion).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(rulesRegion).overflowX).toBe("auto");

      fireEvent.click(screen.getByRole("tab", { name: "Signals & Telemetry" }));
      const sigRegion = await screen.findByRole("region", {
        name: "Observability signals table",
      });
      expect(sigRegion).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(sigRegion).overflowX).toBe("auto");
      tabsView.unmount();

      // Fleet-scale coverage counts format compactly via fmt() across KPIs, cards, provider rows, and signal badges
      const bigRows = (
        provider: string,
        coveredCount: number,
        gapCount: number,
      ): Record<string, unknown>[] => {
        const out: Record<string, unknown>[] = [];
        for (let i = 0; i < coveredCount; i++) {
          out.push({
            correlation_id: `${provider}:c:${i}`,
            provider,
            coverage_signal: "dashboard",
            observability_object_ref: `dash-${i}`,
            target_service_ref: "checkout-api",
            coverage_status: "covered",
            freshness_state: "fresh",
          });
        }
        for (let i = 0; i < gapCount; i++) {
          out.push({
            correlation_id: `${provider}:g:${i}`,
            provider,
            coverage_signal: "dashboard",
            observability_object_ref: `gap-${i}`,
            target_service_ref: "checkout-api",
            coverage_status: "missing",
            freshness_state: "stale",
          });
        }
        return out;
      };
      const bigClient = {
        get: vi.fn(),
        getJson: vi.fn(async (path: string) => {
          if (path.includes("provider=grafana")) {
            return { correlations: bigRows("grafana", 1200, 1050), truncated: false };
          }
          if (path.includes("provider=prometheus")) {
            return { correlations: bigRows("prometheus", 150, 0), truncated: false };
          }
          return { correlations: [], truncated: false };
        }),
      } as unknown as EshuApiClient;

      render(
        <MemoryRouter initialEntries={["/observability"]}>
          <Routes>
            <Route element={<ObservabilityPage client={bigClient} />} path="/observability" />
          </Routes>
        </MemoryRouter>,
      );

      // Total 2400 -> 2.4k, covered 1350 -> 1.4k, gaps 1050 -> 1.1k
      await waitFor(() =>
        expect(
          Array.from(document.querySelectorAll(".studio-bento-value")).map((n) =>
            n.textContent?.trim(),
          ),
        ).toEqual(["2.4k", "1.4k", "1.1k", "live"]),
      );
      // Signal source card: grafana 2250 -> 2.3k correlations
      expect(screen.getByText("2.3k correlations")).toBeInTheDocument();
      // By-provider table: grafana total 2.3k, covered 1.2k, gaps 1.1k
      const providerRegion = screen.getByRole("region", { name: "Coverage by provider table" });
      expect(providerRegion.textContent).toContain("2.3k");
      expect(providerRegion.textContent).toContain("1.2k");
      expect(providerRegion.textContent).toContain("1.1k");
      // By-signal badge: dashboard · 2.4k
      expect(screen.getByText("dashboard · 2.4k")).toBeInTheDocument();
    } finally {
      styleEl.remove();
    }
  });

  it("renders em-dash posture tiles instead of zeros when observability coverage is unavailable", async () => {
    const failingClient = {
      get: vi.fn(async () => {
        throw new Error("HTTP 503");
      }),
      getJson: vi.fn(async () => {
        throw new Error("HTTP 503");
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/observability"]}>
        <Routes>
          <Route element={<ObservabilityPage client={failingClient} />} path="/observability" />
        </Routes>
      </MemoryRouter>,
    );

    expect(screen.getByText("Observability · Coverage & Telemetry")).toBeInTheDocument();
    await waitFor(() =>
      expect(
        Array.from(document.querySelectorAll(".studio-bento-value")).map((n) =>
          n.textContent?.trim(),
        ),
      ).toEqual(["—", "—", "—", "unavailable"]),
    );
    const posture = screen.getByRole("region", { name: "Observability coverage posture" });
    expect(posture).toHaveTextContent("API not available");
  });
});
