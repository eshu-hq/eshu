import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "./client";
import { loadServices, type SectionContext } from "./eshuConsoleSections";

function catalogClient(data: Record<string, unknown>): EshuApiClient {
  return {
    get: async () => ({ data, error: null, truth: null }),
  } as unknown as EshuApiClient;
}

function context(): SectionContext {
  return { truth: {}, repoNames: new Map() };
}

describe("loadServices catalog roster", () => {
  it("never produces duplicate rows when services[] and workloads[] overlap", async () => {
    const checkout = {
      id: "workload:checkout",
      kind: "service",
      name: "checkout",
      repo_id: "repository:r_checkout",
      repo_name: "checkout-service",
    };
    const rows = await loadServices(
      catalogClient({
        services: [checkout, { ...checkout, id: "service:checkout" }],
        workloads: [
          checkout,
          {
            id: "workload:billing-worker",
            kind: "worker",
            name: "billing-worker",
            repo_id: "repository:r_billing",
            repo_name: "billing",
          },
        ],
      }),
      context(),
    );

    expect(rows?.map((row) => row.id)).toEqual(["workload:checkout", "workload:billing-worker"]);
  });

  it("falls back to services[] when workloads[] is absent or empty", async () => {
    const services = [
      { id: "workload:checkout", kind: "service", name: "checkout", repo_name: "checkout-service" },
    ];

    const absent = await loadServices(catalogClient({ services }), context());
    const empty = await loadServices(catalogClient({ services, workloads: [] }), context());

    expect(absent?.map((row) => row.id)).toEqual(["workload:checkout"]);
    expect(empty?.map((row) => row.id)).toEqual(["workload:checkout"]);
  });

  it("drops a repo-less legacy row shadowed by an owned row with the same name", async () => {
    const rows = await loadServices(
      catalogClient({
        workloads: [
          {
            id: "workload:legacy-checkout",
            kind: "service",
            name: " Checkout ",
            environments: ["prod"],
            instance_count: 1,
          },
          {
            id: "workload:checkout",
            kind: "service",
            name: "checkout",
            repo_id: "repository:r_checkout",
            repo_name: "checkout-service",
            environments: ["prod"],
            instance_count: 3,
            materialization_status: "materialized",
          },
        ],
      }),
      context(),
    );

    expect(rows).toHaveLength(1);
    expect(rows?.[0]).toMatchObject({
      id: "workload:checkout",
      repo: "checkout-service",
      repoId: "repository:r_checkout",
      instanceCount: 3,
      materializationStatus: "materialized",
      ownershipStatus: "owned",
    });
  });

  it("drops a stale repo-less ghost shell with no instances and no environments", async () => {
    const rows = await loadServices(
      catalogClient({
        workloads: [
          {
            id: "workload:ghost",
            kind: "service",
            name: "ghost",
            instance_count: 0,
            environments: [],
          },
          { id: "workload:bare-ghost", kind: "service", name: "bare-ghost" },
          {
            id: "workload:checkout",
            kind: "service",
            name: "checkout",
            repo_name: "checkout-service",
            instance_count: 0,
            environments: [],
          },
        ],
      }),
      context(),
    );

    expect(rows?.map((row) => row.id)).toEqual(["workload:checkout"]);
    expect(rows?.[0]?.ownershipStatus).toBe("owned");
  });

  it("keeps a runtime-backed unlinked orphan and marks it unlinked", async () => {
    const rows = await loadServices(
      catalogClient({
        workloads: [
          {
            id: "workload:orphan",
            kind: "worker",
            name: "orphan-worker",
            instance_count: 2,
            environments: ["prod"],
          },
        ],
      }),
      context(),
    );

    expect(rows).toHaveLength(1);
    expect(rows?.[0]).toMatchObject({
      id: "workload:orphan",
      repo: "",
      instanceCount: 2,
      ownershipStatus: "unlinked",
    });
    expect(rows?.[0]?.repoId).toBeUndefined();
  });

  it("prefers the API ownership_status and derives it for unknown values", async () => {
    const rows = await loadServices(
      catalogClient({
        workloads: [
          {
            id: "workload:declared",
            name: "declared",
            repo_name: "declared-repo",
            ownership_status: "unlinked",
          },
          {
            id: "workload:unknown",
            name: "unknown",
            repo_id: "repository:r_unknown",
            ownership_status: "pending",
          },
        ],
      }),
      context(),
    );

    expect(rows?.map((row) => row.ownershipStatus)).toEqual(["unlinked", "owned"]);
  });

  it("harvests repo names from repositories[] and workloads[] for downstream sections", async () => {
    const ctx = context();

    await loadServices(
      catalogClient({
        repositories: [{ id: "repository:r_lib", name: "lib-common" }],
        services: [
          {
            id: "workload:legacy",
            name: "legacy",
            repo_id: "repository:r_legacy",
            repo_name: "legacy",
          },
        ],
        workloads: [
          {
            id: "workload:checkout",
            name: "checkout",
            repo_id: "repository:r_checkout",
            repo_name: "checkout-service",
          },
        ],
      }),
      ctx,
    );

    expect(ctx.repoNames.get("repository:r_lib")).toBe("lib-common");
    expect(ctx.repoNames.get("repository:r_checkout")).toBe("checkout-service");
    expect(ctx.repoNames.get("repository:r_legacy")).toBe("legacy");
  });

  it("keeps non-legacy unlinked workloads and same-name owned siblings across repos", async () => {
    const rows = await loadServices(
      catalogClient({
        workloads: [
          {
            id: "workload:repository:r_alpha:api",
            kind: "service",
            name: "api",
            repo_id: "repository:r_alpha",
            repo_name: "alpha-api",
          },
          {
            id: "workload:repository:r_beta:api",
            kind: "service",
            name: "api",
            repo_id: "repository:r_beta",
            repo_name: "beta-api",
          },
          {
            id: "k8s:cluster-1:default:api",
            kind: "service",
            name: "api",
            instance_count: 0,
            environments: [],
          },
        ],
      }),
      context(),
    );

    expect(rows?.map((row) => ({ id: row.id, ownershipStatus: row.ownershipStatus }))).toEqual([
      { id: "workload:repository:r_alpha:api", ownershipStatus: "owned" },
      { id: "workload:repository:r_beta:api", ownershipStatus: "owned" },
      { id: "k8s:cluster-1:default:api", ownershipStatus: "unlinked" },
    ]);
  });

  it("computes serviceCatalogSummary.count fallback from services[] when workloads[] is empty", async () => {
    const ctx = context();
    await loadServices(
      catalogClient({
        repositories: [{ id: "repository:r_one", name: "one" }],
        services: [{ id: "workload:one", kind: "service", name: "one", repo_name: "one" }],
      }),
      ctx,
    );
    expect(ctx.serviceCatalogSummary?.count).toBe(2);
  });
});
