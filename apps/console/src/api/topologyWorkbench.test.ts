import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  loadTopologyCanvasData,
  loadTopologyCatalogPage,
  loadTopologyDependenciesData,
  loadTopologyNetworkData,
} from "./topologyWorkbench";

const freshTruth = {
  basis: "authoritative_graph",
  capability: "platform_impact.context_overview",
  freshness: { state: "fresh" },
  level: "exact",
  profile: "local_authoritative",
};

describe("loadTopologyCatalogPage", () => {
  it("requests bounded default limit=50 and offset=0 and forwards AbortSignal", async () => {
    const controller = new AbortController();
    const get = vi.fn(async () => ({
      data: {
        count: 2,
        limit: 50,
        next_offset: 50,
        offset: 0,
        services: [
          { id: "svc-2", name: "payments-api", kind: "service", repo_name: "payments-api" },
          { id: "svc-1", name: "checkout-service", kind: "service", repo_name: "checkout-service" },
        ],
        truncated: true,
        workloads_truncated: true,
      },
      error: null,
      truth: freshTruth,
    }));
    const client = { get } as unknown as EshuApiClient;

    const page = await loadTopologyCatalogPage(client, {}, { signal: controller.signal });

    expect(get).toHaveBeenCalledWith("/api/v0/catalog?limit=50&offset=0", {
      signal: controller.signal,
    });
    expect(page.services.map((s) => s.name)).toEqual(["checkout-service", "payments-api"]);
    expect(page.truncated).toBe(true);
    expect(page.nextOffset).toBe(50);
  });

  it("throws on envelope error so callers clear stale rows", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: null,
        error: { code: "invalid_argument", message: "offset exceeds maximum of 10000" },
        truth: null,
      })),
    } as unknown as EshuApiClient;

    await expect(loadTopologyCatalogPage(client, { limit: 50, offset: 0 })).rejects.toThrow(
      /offset exceeds maximum of 10000/,
    );
  });
});

describe("loadTopologyCanvasData", () => {
  const service = {
    environments: ["prod-us-east-1"],
    freshness: "fresh" as const,
    id: "svc:checkout-service",
    kind: "service",
    name: "checkout-service",
    repo: "checkout-service",
    truth: "exact" as const,
  };

  it("merges story and context and preserves partial evidence if one route fails", async () => {
    const client = {
      get: vi.fn(async (path: string) => {
        if (path.includes("/story")) {
          return {
            data: {
              service_identity: { repo_name: "checkout-service", service_name: "checkout-service" },
              upstream_dependencies: [
                { relationship_type: "DEPENDS_ON", target: "ledger-service" },
              ],
            },
            error: null,
            truth: freshTruth,
          };
        }
        throw new Error("context backend unavailable");
      }),
    } as unknown as EshuApiClient;

    const result = await loadTopologyCanvasData(client, service);

    expect(result.topology.meta.serviceName).toBe("checkout-service");
    expect(result.sourcePartialNotice).toMatch(/Service context unavailable/);
    expect(result.limitations.some((line) => line.includes("context backend unavailable"))).toBe(
      true,
    );
  });

  it("throws when both story and context fail", async () => {
    const client = {
      get: vi.fn(async () => {
        throw new Error("graph store offline");
      }),
    } as unknown as EshuApiClient;

    await expect(loadTopologyCanvasData(client, service)).rejects.toThrow(/graph store offline/);
  });
});

describe("loadTopologyNetworkData", () => {
  it("distinguishes server list-cap cuts from upstream read bounds", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: {
          dependents_truncated: true,
          entrypoints: [
            {
              environment: "prod-us-east-1",
              target: "checkout.example.test",
              type: "hostname",
              visibility: "public",
            },
          ],
          hostnames: [
            {
              environment: "prod-us-east-1",
              hostname: "checkout.example.test",
              relative_path: "values/prod.yaml",
            },
          ],
          ingress_posture: {
            edge_count: 1,
            reason: "observed across 1 edge",
            tls_terminated: 1,
            tls_termination: "terminated",
            waf_coverage: "protected",
            waf_protected: 1,
          },
          instances: Array.from({ length: 50 }, (_, i) => ({
            environment: "prod-us-east-1",
            instance_id: `inst-${i + 1}`,
            materialization_provenance: ["argocd"],
            platforms: [{ platform_kind: "eks", platform_name: "cluster-1" }],
          })),
          limitations: ["dependents_truncated"],
          name: "checkout-service",
          network_paths: [
            {
              environment: "prod-us-east-1",
              from: "checkout.example.test",
              from_type: "hostname",
              path_type: "hostname_to_runtime",
              platform_kind: "eks",
              to: "cluster-1",
              to_type: "runtime_platform",
              visibility: "public",
            },
          ],
          partial_reasons: ["dependents_truncated"],
          result_limits: {
            downstream_read_limit: 25,
            entrypoint_count: 1,
            hostname_count: 1,
            instance_count: 62,
            limit: 50,
            network_path_count: 1,
            truncated: true,
          },
        },
        error: null,
        truth: freshTruth,
      })),
    } as unknown as EshuApiClient;

    const data = await loadTopologyNetworkData(client, "checkout-service");

    expect(data.networkPaths).toHaveLength(1);
    expect(data.entrypoints).toHaveLength(1);
    expect(data.hostnames).toHaveLength(1);
    expect(data.platforms).toHaveLength(50);
    expect(data.counts.instances).toBe(62);
    expect(data.ingressPosture?.wafCoverage).toBe("protected");
    expect(data.truncation.listCapSections).toContain("instances");
    expect(data.truncation.upstreamBoundSections).toContain("dependents");
    expect(data.truncation.downstreamReadLimit).toBe(25);
  });
});

describe("loadTopologyDependenciesData", () => {
  it("threads downstream_read_limit and combines upstream, dependents, and consumers", async () => {
    const get = vi.fn(async (path: string) => {
      if (path.includes("/context")) {
        return {
          data: {
            consumer_repositories: [
              {
                consumer_kinds: ["service_reference_consumer"],
                evidence_kinds: ["repository_reference"],
                repo_id: "repo:config-sync",
                repository: "config-sync",
              },
            ],
            dependents: [
              {
                relationship_types: ["DEPENDS_ON"],
                repo_id: "repo:web-storefront",
                repository: "web-storefront",
              },
            ],
            dependents_truncated: false,
            name: "checkout-service",
            result_limits: {
              consumer_count: 1,
              dependent_count: 1,
              downstream_read_limit: 50,
              downstream_render_limit: 50,
              limit: 50,
              truncated: false,
            },
          },
          error: null,
          truth: freshTruth,
        };
      }
      return {
        data: {
          service_identity: { service_name: "checkout-service" },
          upstream_dependencies: [
            {
              confidence: 0.91,
              relationship_type: "DEPLOYS_FROM",
              source: "platform-helm-charts",
              source_repo_id: "repo:platform-helm-charts",
            },
          ],
        },
        error: null,
        truth: freshTruth,
      };
    });
    const client = { get } as unknown as EshuApiClient;

    const data = await loadTopologyDependenciesData(client, "checkout-service", {
      downstreamReadLimit: 50,
    });

    expect(get).toHaveBeenCalledWith(
      "/api/v0/services/checkout-service/context?downstream_read_limit=50",
      {},
    );
    expect(get).toHaveBeenCalledWith(
      "/api/v0/services/checkout-service/story?downstream_read_limit=50",
      {},
    );
    expect(data.upstream).toHaveLength(1);
    expect(data.dependents).toHaveLength(1);
    expect(data.consumers).toHaveLength(1);
    expect(data.all).toHaveLength(3);
  });
});
