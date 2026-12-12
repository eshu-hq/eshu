import { describe, expect, it } from "vitest";

import { buildDeployedTargets, collectEnvironments } from "./eshuServiceTargets";

describe("buildDeployedTargets", () => {
  it("expands instance platforms with provenance labels in deterministic order", () => {
    const targets = buildDeployedTargets(
      {
        instances: [
          {
            instance_id: "i-1",
            environment: "prod",
            platforms: [
              {
                platform_id: "platform:eks:prod-us-east-1",
                platform_name: "eks-prod-us-east-1",
                platform_kind: "eks",
              },
              {
                platform_id: "platform:ecs:prod",
                platform_name: "ecs-prod",
                platform_kind: "ecs",
              },
            ],
            materialization_provenance: ["argocd_application", "helm_chart"],
          },
        ],
      },
      {},
    );

    // Stable order: environment, then platform kind (ecs sorts before eks).
    expect(targets).toEqual([
      {
        basis: "runtime",
        environments: ["prod"],
        platformKinds: ["ecs"],
        platformNames: ["ecs-prod"],
        provenance: ["ArgoCD", "Helm"],
      },
      {
        basis: "runtime",
        environments: ["prod"],
        platformKinds: ["eks"],
        platformNames: ["eks-prod-us-east-1"],
        provenance: ["ArgoCD", "Helm"],
      },
    ]);
  });

  it("falls back to top-level instance platform fields, then to an environment-only entry", () => {
    const targets = buildDeployedTargets(
      {
        instances: [
          { environment: "qa", platform_name: "qa-cluster", platform_kind: "kubernetes" },
          { environment: "dev" },
          {},
        ],
      },
      {},
    );

    expect(
      targets.map((t) => [
        t.environments.join(","),
        t.platformKinds.join(","),
        t.platformNames.join(","),
      ]),
    ).toEqual([
      ["dev", "", ""],
      ["qa", "kubernetes", "qa-cluster"],
    ]);
  });

  it("preserves each story deployment lane as a single row without fabricating cross-products", () => {
    const lanes = [
      {
        lane_type: "k8s_gitops",
        environments: ["prod", "qa"],
        runtime_platforms: ["eks-prod", "eks-qa"],
        platform_kinds: ["eks"],
      },
    ];
    const fallback = buildDeployedTargets({}, { deployment_lanes: lanes });
    expect(fallback).toEqual([
      {
        basis: "lane",
        environments: ["prod", "qa"],
        platformKinds: ["eks"],
        platformNames: ["eks-prod", "eks-qa"],
        provenance: ["Kubernetes Gitops"],
      },
    ]);

    const runtime = buildDeployedTargets(
      { instances: [{ environment: "prod", platform_name: "x", platform_kind: "ecs" }] },
      { deployment_lanes: lanes },
    );
    expect(runtime.map((t) => t.basis)).toEqual(["runtime"]);

    const emptyInstances = buildDeployedTargets(
      { instances: [{}, null as never] },
      { deployment_lanes: lanes },
    );
    expect(emptyInstances.map((t) => t.basis)).toEqual(["lane"]);
  });

  it("dedupes identical targets, merges provenance, and orders stably by environment then platform", () => {
    const targets = buildDeployedTargets(
      {
        instances: [
          { environment: "qa", platform_name: "eks-b", platform_kind: "eks" },
          {
            environment: "prod",
            platform_name: "eks-a",
            platform_kind: "eks",
            materialization_provenance: ["helm_chart"],
          },
          {
            environment: "prod",
            platform_name: "eks-a",
            platform_kind: "eks",
            materialization_provenance: ["argocd_application"],
          },
        ],
      },
      {},
    );
    expect(targets).toEqual([
      {
        basis: "runtime",
        environments: ["prod"],
        platformKinds: ["eks"],
        platformNames: ["eks-a"],
        provenance: ["Helm", "ArgoCD"],
      },
      {
        basis: "runtime",
        environments: ["qa"],
        platformKinds: ["eks"],
        platformNames: ["eks-b"],
        provenance: [],
      },
    ]);
  });

  it("tolerates malformed payload members", () => {
    const targets = buildDeployedTargets(
      { instances: "nope" as never },
      { deployment_lanes: 5 as never },
    );
    expect(targets).toEqual([]);
  });
});

describe("collectEnvironments", () => {
  it("unions overview, context, and target environments without blanks or duplicates", () => {
    expect(
      collectEnvironments(
        ["prod"],
        ["qa", "prod"],
        [{ environments: ["dev"] }, { environments: [] }, { environments: ["qa"] }],
      ),
    ).toEqual(["prod", "qa", "dev"]);
  });
});
