import { describe, expect, it } from "vitest";

import {
  impactEntityIndex,
  impactEntityLinks,
  impactPivotHref,
  repositorySourceHref,
  type ImpactEntityFacts,
} from "./impactEntityPivots";
import type { ImpactReview } from "../../api/impactReviewTypes";
import type { GraphNode } from "../../console/types";

const search = new URLSearchParams(
  "kind=service&target=checkout-service&repoId=r&environment=prod&depth=3&tab=deployment&scope_id=s1",
);

function node(overrides: Partial<GraphNode>): GraphNode {
  return { col: 0, id: "node", kind: "service", label: "node", ...overrides };
}

describe("impactEntityLinks", () => {
  it("offers every pivot for an evidence-backed service", () => {
    const facts: ImpactEntityFacts = { kind: "service", name: "payments-api" };
    const links = impactEntityLinks(
      node({ id: "svc:payments", label: "payments-api" }),
      facts,
      search,
    );
    expect(links.explorer).toBe("/explorer?q=svc%3Apayments");
    expect(links.investigate).toBe(
      "/impact?kind=service&target=payments-api&environment=prod&depth=3&scope_id=s1",
    );
    expect(links.serviceStory).toBe("/service-story/payments-api");
    expect(links.repositorySource).toBeUndefined();
  });

  it("does not trust the change-surface 'service' label fallback without evidence", () => {
    const links = impactEntityLinks(node({ id: "thing:1", label: "Mystery" }), undefined, search);
    expect(links.explorer).toBe("/explorer?q=thing%3A1");
    expect(links.investigate).toBeUndefined();
    expect(links.serviceStory).toBeUndefined();
    expect(links.repositorySource).toBeUndefined();
  });

  it("builds repository source and a name pivot for canonical repository ids", () => {
    const links = impactEntityLinks(
      node({ id: "repository:ledger-service", kind: "repo", label: "ledger-service" }),
      undefined,
      search,
    );
    expect(links.repositorySource).toBe("/repositories/repository%3Aledger-service/source");
    expect(links.investigate).toContain("kind=repository&target=ledger-service");
    expect(links.serviceStory).toBeUndefined();
  });

  it("pivots cloud resources by id and workloads by name", () => {
    expect(
      impactEntityLinks(
        node({ id: "cloud:frontend-lb", kind: "aws", label: "lb" }),
        undefined,
        search,
      ).investigate,
    ).toContain("kind=resource&target=cloud%3Afrontend-lb");
    const workload = impactEntityLinks(
      node({ id: "workload:checkout", kind: "workload", label: "checkout-service" }),
      { kind: "workload", name: "checkout-service" },
      search,
    );
    expect(workload.investigate).toContain("kind=workload&target=checkout-service");
    expect(workload.serviceStory).toBe("/service-story/checkout-service");
  });

  it("encodes source paths and omits empty ones", () => {
    expect(repositorySourceHref("repository:a b", "src/x y.ts")).toBe(
      "/repositories/repository%3Aa%20b/source?path=src%2Fx%20y.ts",
    );
    expect(repositorySourceHref("repository:a", "")).toBe("/repositories/repository%3Aa/source");
    expect(impactPivotHref("repository", "x", new URLSearchParams())).toBe(
      "/impact?kind=repository&target=x",
    );
  });

  it("omits service-story links when a deployment trace lacks a service name", () => {
    const review = {
      blast: { reason: "skipped", source: "/api/v0/impact/blast-radius", status: "skipped" },
      changeSurface: {
        error: "unavailable",
        source: "/api/v0/impact/change-surface/investigate",
        status: "unavailable",
      },
      deploymentTrace: {
        data: {
          cloudResources: [],
          deploymentSources: [],
          repoId: "",
          repoName: "",
          serviceName: "",
          workloadId: "workload:checkout",
        },
        source: "/api/v0/impact/trace-deployment-chain",
        status: "ready",
        truth: null,
      },
    } as unknown as ImpactReview;
    const index = impactEntityIndex(review);
    const links = impactEntityLinks(
      node({ id: "workload:checkout", kind: "workload", label: "workload:checkout" }),
      index.get("workload:checkout"),
      search,
    );
    expect(links.serviceStory).toBeUndefined();
  });
});
