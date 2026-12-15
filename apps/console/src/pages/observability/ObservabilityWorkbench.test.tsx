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

  it("wraps the By provider coverage table in an accessible horizontal scroll region", async () => {
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "observabilityWorkbench.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      const { client } = makeClient();
      render(
        <MemoryRouter initialEntries={["/observability"]}>
          <Routes>
            <Route element={<ObservabilityPage client={client} />} path="/observability" />
          </Routes>
        </MemoryRouter>,
      );

      const region = await screen.findByRole("region", { name: "Coverage by provider table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});
