import { describe, expect, it } from "vitest";

import { EshuApiClient } from "./client";
import { availableImpactGraphs, selectImpactGraph } from "./impactGraph";
import { loadImpactReview } from "./impactReview";
import {
  ambiguousChangeSurface,
  deploymentTracePayload,
  directRuntimeTopology,
  loadDeploymentReview,
  nonEmptyChangeSurface,
} from "./impactReviewDeploymentGraph.testSupport";
import type { ImpactReview } from "./impactReviewTypes";

function optionsFor(review: ImpactReview) {
  return availableImpactGraphs(
    review.input.target,
    review.input.targetKind,
    review.blast,
    review.changeSurface,
    review.deploymentTrace,
    { graph: review.graph, presentation: review.graphPresentation },
  );
}

function runtimeTrace(): Record<string, unknown> {
  return deploymentTracePayload({
    instances: [
      {
        environment: "prod",
        instance_id: "instance:catalog:prod",
        platforms: [
          {
            platform_id: "platform:ecs:catalog-ecs",
            platform_kind: "ecs",
            platform_name: "catalog-ecs",
            ...directRuntimeTopology("instance:catalog:prod", "platform:ecs:catalog-ecs"),
          },
        ],
      },
    ],
    topology_edges: [
      {
        relationship_type: "DEFINES",
        source_id: "repository:r_catalog",
        target_id: "workload:catalog-api",
      },
      {
        relationship_type: "INSTANCE_OF",
        source_id: "instance:catalog:prod",
        target_id: "workload:catalog-api",
      },
    ],
  });
}

function agreeingChangeSurface(): Record<string, unknown> {
  return {
    ...nonEmptyChangeSurface(),
    target_resolution: {
      input: "catalog-api",
      selected: {
        id: "workload:catalog-api",
        labels: ["Workload"],
        name: "catalog-api",
        repo_id: "repository:r_catalog",
      },
      status: "resolved",
      target_type: "service",
      truncated: false,
    },
  };
}

describe("availableImpactGraphs", () => {
  it("offers change surface and the verified deployment chain when identities agree", async () => {
    const review = await loadDeploymentReview(
      runtimeTrace(),
      "fresh",
      "exact",
      agreeingChangeSurface(),
    );
    const options = optionsFor(review);

    expect(options.map((option) => option.mode)).toEqual(["change_surface", "deployment_trace"]);
    expect(options.map((option) => option.label)).toEqual(["Change surface", "Deployment chain"]);
    expect(review.graphPresentation.mode).toBe("change_surface");
    const deployment = options[1];
    expect(
      deployment?.presentation.limitations.some((limit) => limit.includes("not selected")),
    ).toBe(false);
    expect(deployment?.presentation.mode).toBe("deployment_trace");
    expect(deployment?.presentation.truthLevel).toBe("exact");
    expect(deployment?.graph.nodes.some((node) => node.id === "workload:catalog-api")).toBe(true);
  });

  it("reuses the default selection unchanged as the first matching option", async () => {
    const review = await loadDeploymentReview(runtimeTrace());
    const recomputed = selectImpactGraph(
      review.input.target,
      review.input.targetKind,
      review.blast,
      review.changeSurface,
      review.deploymentTrace,
    );
    const options = availableImpactGraphs(
      review.input.target,
      review.input.targetKind,
      review.blast,
      review.changeSurface,
      review.deploymentTrace,
    );
    const defaultOption = options.find((option) => option.mode === recomputed.presentation.mode);
    expect(defaultOption?.graph).toEqual(recomputed.graph);
    expect(defaultOption?.presentation).toEqual(recomputed.presentation);
  });

  it("never offers an unverified deployment graph when workload identities disagree", async () => {
    const review = await loadDeploymentReview(
      deploymentTracePayload({ ...runtimeTrace(), workload_id: "workload:other" }),
      "fresh",
      "exact",
      agreeingChangeSurface(),
    );
    const options = optionsFor(review);

    expect(options.map((option) => option.mode)).toEqual(["change_surface"]);
    expect(options[0]?.presentation.limitations).toContain(
      "deployment topology not selected because trace and change-surface workload identities disagree",
    );
  });

  it("keeps the ambiguity limitation and withholds the deployment option", async () => {
    const review = await loadDeploymentReview(
      runtimeTrace(),
      "fresh",
      "exact",
      ambiguousChangeSurface(),
    );
    const options = optionsFor(review);

    expect(options.some((option) => option.mode === "deployment_trace")).toBe(false);
    expect(review.graphPresentation.limitations).toContain(
      "deployment topology not selected because the service target is ambiguous",
    );
    expect(options.every((option) => option.presentation.limitations.length > 0)).toBe(true);
  });

  it("offers blast radius and change surface for a repository anchor", async () => {
    const client = new EshuApiClient({
      baseUrl: "http://localhost:8080",
      fetcher: async (input: RequestInfo | URL): Promise<Response> => {
        const path = new URL(new Request(input).url).pathname;
        const truth = {
          basis: "hybrid",
          capability: "test",
          freshness: { state: "fresh" },
          level: "exact",
          profile: "local_authoritative",
        };
        if (path === "/api/v0/impact/blast-radius") {
          return Response.json({
            data: {
              affected: [{ hops: 1, repo: "payments-api", repo_id: "repository:payments-api" }],
              affected_count: 1,
              limit: 25,
              target: "checkout-service",
              target_type: "repository",
              truncated: false,
            },
            error: null,
            truth,
          });
        }
        return Response.json({ data: nonEmptyChangeSurface(), error: null, truth });
      },
    });
    const review = await loadImpactReview(client, {
      target: "checkout-service",
      targetKind: "repository",
    });
    const options = optionsFor(review);

    expect(review.graphPresentation.mode).toBe("blast_radius");
    expect(options.map((option) => option.mode)).toEqual(["change_surface", "blast_radius"]);
    expect(options[1]?.presentation).toBe(review.graphPresentation);
  });
});
