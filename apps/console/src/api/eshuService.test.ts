import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { loadServiceSpotlight, spotlightFromRow } from "./eshuService";
import type { ServiceRow } from "../console/types";

interface FakeEnvelope {
  readonly data: unknown;
  readonly error: unknown;
  readonly truth: unknown;
}

function envelope(data: unknown, level = "exact"): FakeEnvelope {
  return { data, error: null, truth: { level, freshness: { state: "fresh" } } };
}

function fakeClient(routes: Readonly<Record<string, FakeEnvelope | Error>>): {
  readonly client: EshuApiClient;
  readonly get: ReturnType<typeof vi.fn>;
} {
  const get = vi.fn(async (path: string) => {
    const hit = routes[path];
    if (hit === undefined) throw new Error(`unexpected GET ${path}`);
    if (hit instanceof Error) throw hit;
    return hit;
  });
  return { client: { get } as unknown as EshuApiClient, get };
}

describe("loadServiceSpotlight", () => {
  it("rejects story error envelopes instead of fabricating a live service story", async () => {
    const client = {
      get: async () => ({
        data: null,
        error: {
          code: "unsupported_capability",
          message: "service story unavailable",
        },
        truth: null,
      }),
    } as unknown as EshuApiClient;

    await expect(loadServiceSpotlight(client, "catalog-api")).rejects.toThrow(
      "unsupported_capability",
    );
  });

  it("forwards service_id to the story read and fetches workload context by id", async () => {
    const { client, get } = fakeClient({
      "/api/v0/services/checkout%20api/story?service_id=workload%3Acheckout%2Fa": envelope({}),
      "/api/v0/workloads/workload%3Acheckout%2Fa/context": envelope({
        id: "workload:checkout/a",
      }),
    });

    await loadServiceSpotlight(client, "checkout api", "workload:checkout/a");

    expect(get).toHaveBeenCalledWith(
      "/api/v0/services/checkout%20api/story?service_id=workload%3Acheckout%2Fa",
    );
    expect(get).toHaveBeenCalledWith("/api/v0/workloads/workload%3Acheckout%2Fa/context");
  });

  it("keeps the plain story and service context URLs when no service id is given", async () => {
    const { client, get } = fakeClient({
      "/api/v0/services/checkout-api/story": envelope({}),
      "/api/v0/services/checkout-api/context": envelope({}),
    });

    await loadServiceSpotlight(client, "checkout-api");

    expect(get).toHaveBeenCalledWith("/api/v0/services/checkout-api/story");
    expect(get).toHaveBeenCalledWith("/api/v0/services/checkout-api/context");
  });

  it("maps identity, deployed targets, IaC references, and limitations from story and context", async () => {
    const { client } = fakeClient({
      "/api/v0/services/ledger-nightly-reconcile/story": envelope({
        story: "Nightly reconcile job.",
        service_identity: { kind: "cronjob", repo_id: "repository:r_id", repo_name: "id-name" },
        repository: { id: "repository:r_ledger", name: "ledger" },
        deployment_overview: { environments: ["prod"] },
        provisioning_source_chains: [
          {
            repository: "platform-iac",
            repo_id: "repository:r_iac",
            relationship_types: ["PROVISIONS_PLATFORM"],
            evidence_kinds: ["terraform_module"],
            sample_paths: ["terraform/ledger/main.tf"],
          },
        ],
        limitations: ["dependents_truncated"],
        dependencies: ["db"],
      }),
      "/api/v0/services/ledger-nightly-reconcile/context": envelope({
        kind: "worker",
        environments: ["qa"],
        instances: [
          {
            environment: "dev",
            platforms: [
              { platform_id: "p:eks-dev", platform_name: "eks-dev", platform_kind: "eks" },
            ],
            materialization_provenance: ["helm_chart"],
          },
        ],
        infrastructure: [
          { type: "HelmChart", name: "ledger", file_path: "charts/ledger/Chart.yaml" },
          { type: "KustomizeOverlay", name: "prod", file_path: "overlays/prod/kustomization.yaml" },
        ],
        partial_reasons: ["infrastructure_truncated"],
        limitations: ["dependents_truncated"],
        dependencies: [{ name: "queue" }],
      }),
    });

    const spot = await loadServiceSpotlight(client, "ledger-nightly-reconcile");

    expect(spot).toMatchObject({
      name: "ledger-nightly-reconcile",
      kind: "worker",
      repo: "ledger",
      repoId: "repository:r_ledger",
      source: "live",
      story: "Nightly reconcile job.",
      dependencies: ["db", "queue"],
    });
    expect(spot.environments).toEqual(["prod", "qa", "dev"]);
    expect(spot.deployedTargets).toEqual([
      {
        basis: "runtime",
        environments: ["dev"],
        platformKinds: ["eks"],
        platformNames: ["eks-dev"],
        provenance: ["Helm"],
      },
    ]);
    expect(spot.iacReferences.map((ref) => `${ref.family}:${ref.filePath}:${ref.repoId}`)).toEqual([
      "Terraform:terraform/ledger/main.tf:repository:r_iac",
      "Helm:charts/ledger/Chart.yaml:repository:r_ledger",
      "Kustomize:overlays/prod/kustomization.yaml:repository:r_ledger",
    ]);
    expect(spot.limitations).toEqual(["infrastructure_truncated", "dependents_truncated"]);
  });

  it("falls back to identity then context for kind and repository", async () => {
    const { client } = fakeClient({
      "/api/v0/services/a/story": envelope({
        service_identity: { kind: "service", repo_id: "repository:r_id", repo_name: "id-name" },
      }),
      "/api/v0/services/a/context": envelope({
        repo_id: "repository:r_ctx",
        repo_name: "ctx-name",
      }),
      "/api/v0/services/b/story": envelope({}),
      "/api/v0/services/b/context": envelope({
        kind: "worker",
        repo_id: "repository:r_ctx",
        repo_name: "ctx-name",
      }),
    });

    expect(await loadServiceSpotlight(client, "a")).toMatchObject({
      kind: "service",
      repo: "id-name",
      repoId: "repository:r_id",
    });
    expect(await loadServiceSpotlight(client, "b")).toMatchObject({
      kind: "worker",
      repo: "ctx-name",
      repoId: "repository:r_ctx",
    });
  });

  it("reports an unlinked workload with empty repo fields and no fabricated deployment data", async () => {
    const { client } = fakeClient({
      "/api/v0/services/orphan/story": envelope({}),
      "/api/v0/services/orphan/context": envelope({}),
    });

    const spot = await loadServiceSpotlight(client, "orphan");

    expect(spot).toMatchObject({
      repo: "",
      repoId: "",
      kind: "",
      environments: [],
      deployedTargets: [],
      iacReferences: [],
    });
    expect(spot.limitations).toEqual([]);
  });

  it("surfaces a limitation when the optional context read throws", async () => {
    const { client } = fakeClient({
      "/api/v0/services/ctx-down/story": envelope({
        repository: { id: "repository:r_x", name: "x" },
      }),
      "/api/v0/services/ctx-down/context": new Error("boom"),
    });

    const spot = await loadServiceSpotlight(client, "ctx-down");

    expect(spot.deployedTargets).toEqual([]);
    expect(spot.limitations).toEqual([
      "Service context could not be loaded; deployment targets, cloud resources, endpoints, and IaC references may be incomplete.",
    ]);
  });

  it("surfaces a limitation when the optional context read resolves with an error envelope", async () => {
    const { client } = fakeClient({
      "/api/v0/services/ctx-err/story": envelope({
        repository: { id: "repository:r_x", name: "x" },
      }),
      "/api/v0/services/ctx-err/context": {
        data: null,
        error: { code: "degraded", message: "context store unavailable" },
        truth: null,
      },
    });

    const spot = await loadServiceSpotlight(client, "ctx-err");

    expect(spot.deployedTargets).toEqual([]);
    expect(spot.limitations).toEqual([
      "Service context could not be loaded; deployment targets, cloud resources, endpoints, and IaC references may be incomplete.",
    ]);
  });

  it("drops mismatched workload context and records a limitation when ctx.id disagrees with serviceId", async () => {
    const { client } = fakeClient({
      "/api/v0/services/shared-api/story?service_id=workload%3Aus%3Ashared-api": envelope({
        service_identity: {
          service_id: "workload:us:shared-api",
          repo_id: "repository:r_us",
          repo_name: "us-repo",
        },
      }),
      "/api/v0/workloads/workload%3Aus%3Ashared-api/context": envelope({
        id: "workload:eu:shared-api",
        instances: [{ environment: "eu-prod", platform_name: "eks-eu", platform_kind: "eks" }],
        infrastructure: [{ type: "HelmChart", name: "eu", file_path: "eu/Chart.yaml" }],
      }),
    });

    const spot = await loadServiceSpotlight(client, "shared-api", "workload:us:shared-api");

    expect(spot.deployedTargets).toEqual([]);
    expect(spot.iacReferences).toEqual([]);
    expect(spot.limitations).toEqual([
      "Service context resolved to a different workload than the selected service; context-derived deployment targets, cloud resources, endpoints, and IaC references were omitted.",
    ]);
  });

  it("maps cloud resources and endpoints from story and context and surfaces truncation", async () => {
    const { client } = fakeClient({
      "/api/v0/services/checkout/story": envelope({
        repository: { id: "repository:r_checkout", name: "checkout" },
        cloud_resources: [
          {
            id: "cloud:alb",
            name: "checkout-alb",
            resource_type: "aws_lb",
            provider: "aws",
            environment: "prod",
            region: "us-east-1",
            account_id: "111111111111",
          },
        ],
        hostnames: [{ hostname: "checkout.example.com", environment: "prod" }],
      }),
      "/api/v0/services/checkout/context": envelope({
        cloud_resources: [
          {
            id: "cloud:ecs",
            name: "checkout-ecs-service",
            resource_type: "aws_ecs_service",
            provider: "aws",
            environment: "prod",
            region: "us-east-1",
            account_id: "111111111111",
          },
        ],
        uncorrelated_cloud_resources: [
          { id: "cloud:cand", name: "maybe-queue", provider: "aws", resource_service: "sqs" },
        ],
        uncorrelated_cloud_resources_truncated: true,
        entrypoints: [
          {
            type: "hostname",
            target: "checkout.example.com",
            environment: "prod",
            visibility: "public",
            relative_path: "k8s/ingress.yaml",
          },
        ],
      }),
    });

    const spot = await loadServiceSpotlight(client, "checkout");

    expect(spot.cloudResources.map((resource) => resource.id)).toEqual([
      "cloud:ecs",
      "cloud:alb",
      "cloud:cand",
    ]);
    expect(spot.cloudResources.find((resource) => resource.id === "cloud:cand")?.correlated).toBe(
      false,
    );
    expect(spot.endpoints).toEqual([
      {
        target: "checkout.example.com",
        kind: "hostname",
        environment: "prod",
        visibility: "public",
        filePath: "k8s/ingress.yaml",
      },
    ]);
    expect(spot.limitations).toContain("uncorrelated_cloud_resources_truncated");
  });

  it("drops context cloud resources and endpoints on workload id mismatch", async () => {
    const { client } = fakeClient({
      "/api/v0/services/shared/story?service_id=workload%3Aus": envelope({
        cloud_resources: [{ id: "cloud:story", name: "story-resource", provider: "aws" }],
        entrypoints: [{ type: "hostname", target: "story.example.com" }],
      }),
      "/api/v0/workloads/workload%3Aus/context": envelope({
        id: "workload:eu",
        cloud_resources: [{ id: "cloud:eu", name: "eu-resource", provider: "aws" }],
        entrypoints: [{ type: "hostname", target: "eu.example.com" }],
      }),
    });

    const spot = await loadServiceSpotlight(client, "shared", "workload:us");

    expect(spot.cloudResources.map((resource) => resource.id)).toEqual(["cloud:story"]);
    expect(spot.endpoints.map((endpoint) => endpoint.target)).toEqual(["story.example.com"]);
  });

  it("guards non-string story text and non-object counts defensively", async () => {
    const { client } = fakeClient({
      "/api/v0/services/weird/story": envelope({
        story: { nested: true },
        summary: "Fallback summary.",
      }),
      "/api/v0/services/weird/context": envelope({
        counts: ["bad"] as unknown,
      }),
    });

    const spot = await loadServiceSpotlight(client, "weird");

    expect(spot.story).toBe("Fallback summary.");
    expect(spot.stats).toEqual([
      { label: "Environments", value: "0" },
      { label: "Dependencies", value: "0" },
    ]);
  });
});

describe("spotlightFromRow", () => {
  it("seeds the new fields from a catalog row without inventing deployment data", () => {
    const row: ServiceRow = {
      id: "workload:a",
      name: "a",
      kind: "cronjob",
      repo: "ledger",
      repoId: "repository:r_ledger",
      environments: ["prod"],
      truth: "exact",
      freshness: "fresh",
    };

    expect(spotlightFromRow(row)).toMatchObject({
      kind: "cronjob",
      repo: "ledger",
      repoId: "repository:r_ledger",
      deployedTargets: [],
      iacReferences: [],
      cloudResources: [],
      endpoints: [],
      limitations: [],
      source: "demo",
      environments: ["prod"],
    });
    expect(spotlightFromRow({ ...row, repoId: undefined }).repoId).toBe("");
  });
});
