import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  loadObservabilityDashboards,
  loadObservabilityRules,
  loadObservabilitySignals,
} from "./observabilityAssets";

describe("observabilityAssets API loaders", () => {
  it("loads dashboards with min-3 q guard, limit clamping, and cursor pagination", async () => {
    const get = vi.fn(async (_path: string) => ({
      data: {
        dashboards: [
          {
            asset_id: "dashboard:grafana-qa:dash-1",
            asset_kind: "dashboard",
            provider: "grafana",
            source_class: "grafana",
            source_instance_id: "grafana-qa",
            provider_object_uid: "dash-1",
            title: "Checkout API Golden Signals",
            name: "checkout-api-golden-signals",
            folder_title: "Payments",
            service_name: "checkout-api",
            namespace: "payments",
            cluster_name: "eks-qa",
            tags: ["golden-signals", "tier-1"],
            datasource_uids: ["mimir-main"],
            referenced_metrics: ["http_requests_total", "http_request_duration_seconds_bucket"],
            labels: { team: "payments" },
            observed_at: "2026-12-14T10:00:00Z",
            scope_id: "grafana:qa",
          },
        ],
        count: 1,
        limit: 50,
        truncated: true,
        next_cursor: "cur-dash-2",
      },
      error: null,
      truth: null,
    }));
    const client = { get } as unknown as EshuApiClient;

    const page = await loadObservabilityDashboards(client, {
      q: "ab", // omitted (< 3 chars)
      provider: "grafana",
      limit: 999, // clamped to 200
    });
    expect(get).toHaveBeenCalledWith(
      "/api/v0/observability/dashboards?limit=200&provider=grafana",
      undefined,
    );
    expect(page.rows).toHaveLength(1);
    expect(page.rows[0]?.title).toBe("Checkout API Golden Signals");
    expect(page.rows[0]?.folderTitle).toBe("Payments");
    expect(page.rows[0]?.referencedMetrics).toEqual([
      "http_requests_total",
      "http_request_duration_seconds_bucket",
    ]);
    expect(page.truncated).toBe(true);
    expect(page.nextCursor).toBe("cur-dash-2");

    await loadObservabilityDashboards(client, { q: "checkout", cursor: "cur-dash-2", limit: 25 });
    expect(get).toHaveBeenLastCalledWith(
      "/api/v0/observability/dashboards?limit=25&q=checkout&cursor=cur-dash-2",
      undefined,
    );
  });

  it("loads rules and signals with asset_kind, state, and severity filters", async () => {
    const get = vi.fn(async (path: string) => {
      if (path.startsWith("/api/v0/observability/rules")) {
        return {
          data: {
            rules: [
              {
                asset_id: "active_alert:mimir:a1",
                asset_kind: "active_alert",
                provider: "prometheus",
                source_class: "prometheus_mimir",
                source_instance_id: "mimir-qa",
                provider_object_uid: "a1",
                title: "HighErrorRate",
                name: "HighErrorRate",
                service_name: "checkout-api",
                namespace: "payments",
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
    const client = { get } as unknown as EshuApiClient;

    const rules = await loadObservabilityRules(client, {
      assetKind: "active_alert",
      state: "firing",
      severity: "critical",
    });
    expect(get).toHaveBeenCalledWith(
      "/api/v0/observability/rules?limit=50&asset_kind=active_alert&state=firing&severity=critical",
      undefined,
    );
    expect(rules.rows[0]?.state).toBe("firing");
    expect(rules.rows[0]?.severity).toBe("critical");

    const signals = await loadObservabilitySignals(client, {
      assetKind: "traced_service",
      provider: "tempo",
    });
    expect(get).toHaveBeenLastCalledWith(
      "/api/v0/observability/signals?limit=50&asset_kind=traced_service&provider=tempo",
      undefined,
    );
    expect(signals.rows[0]?.assetKind).toBe("traced_service");
    expect(signals.rows[0]?.provider).toBe("tempo");
  });

  it("throws EshuEnvelopeError on envelope failures", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: null,
        error: { code: "invalid_cursor", message: "cursor mismatch" },
        truth: null,
      })),
    } as unknown as EshuApiClient;

    await expect(loadObservabilityRules(client, { cursor: "bad" })).rejects.toThrow(
      /invalid_cursor: cursor mismatch/,
    );
  });
});
