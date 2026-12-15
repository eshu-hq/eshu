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
              provider: "prometheus",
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
  it("loads only Coverage on initial open, then lazily mounts Dashboards with cursor pagination, Rules, and Signals", async () => {
    const { calls, client } = makeClient();
    render(
      <MemoryRouter initialEntries={["/observability"]}>
        <Routes>
          <Route element={<ObservabilityPage client={client} />} path="/observability" />
        </Routes>
      </MemoryRouter>,
    );

    expect(await screen.findByRole("heading", { name: "Coverage matrix" })).toBeInTheDocument();
    expect(calls.every((p) => p.includes("/coverage/correlations"))).toBe(true);

    // Switch to Dashboards -> loads dashboards and supports cursor Next/Previous
    fireEvent.click(screen.getByRole("tab", { name: "Dashboards" }));
    expect(await screen.findByText("Checkout Golden Signals")).toBeInTheDocument();
    expect(calls).toContain("/api/v0/observability/dashboards?limit=50");

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Postgres Replication Lag")).toBeInTheDocument();
    expect(calls).toContain("/api/v0/observability/dashboards?limit=50&cursor=dash-2");

    // Switch to Rules & Alerts
    fireEvent.click(screen.getByRole("tab", { name: "Rules & Alerts" }));
    expect(await screen.findByText("CheckoutHighErrorRate")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Active alerts" }));
    await waitFor(() =>
      expect(calls).toContain("/api/v0/observability/rules?limit=50&asset_kind=active_alert"),
    );

    // Switch to Signals & Telemetry
    fireEvent.click(screen.getByRole("tab", { name: "Signals & Telemetry" }));
    expect(await screen.findByText("traced service")).toBeInTheDocument();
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
});
