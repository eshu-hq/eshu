import { describe, expect, it } from "vitest";

import {
  asList,
  humanizeProvenance,
  humanizeProvenanceList,
  text,
  uniqueStrings,
} from "./eshuServiceContext";
import type { ContextResponse, StoryResponse } from "./eshuServiceContext";

describe("text", () => {
  it("trims strings and drops non-strings", () => {
    expect(text("  eks-prod ")).toBe("eks-prod");
    expect(text(42)).toBe("");
    expect(text(undefined)).toBe("");
    expect(text(null)).toBe("");
  });
});

describe("asList", () => {
  it("returns arrays unchanged and everything else as an empty list", () => {
    expect(asList([1, 2])).toEqual([1, 2]);
    expect(asList(undefined)).toEqual([]);
    expect(asList("nope")).toEqual([]);
    expect(asList({ a: 1 })).toEqual([]);
  });
});

describe("uniqueStrings", () => {
  it("drops blanks and duplicates while keeping first-seen order", () => {
    expect(uniqueStrings(["b", "", "a", "b", " ", "a"])).toEqual(["b", "a"]);
  });
});

describe("humanizeProvenance", () => {
  it.each([
    ["helm_chart", "Helm"],
    ["kustomize_overlay", "Kustomize"],
    ["argocd_application", "ArgoCD"],
    ["argocd_applicationset", "ArgoCD"],
    ["terraform_ecs_service", "Terraform ECS"],
    ["k8s_deployment", "Kubernetes"],
    ["dockerfile_runtime", "Dockerfile"],
  ])("maps %s to %s", (token, label) => {
    expect(humanizeProvenance(token)).toBe(label);
  });

  it("formats unknown tokens as title-cased words with known acronyms upper-cased", () => {
    expect(humanizeProvenance("cloudformation_stack")).toBe("Cloudformation Stack");
    expect(humanizeProvenance("terraform-eks-node-group")).toBe("Terraform EKS Node Group");
    expect(humanizeProvenance("  ")).toBe("");
  });
});

describe("cloud and endpoint wire fields", () => {
  it("accepts cloud resources and endpoints on both story and context responses", () => {
    const story: StoryResponse = {
      cloud_resources: [{ id: "cloud:1", resource_type: "aws_ecs_service", provider: "aws" }],
      uncorrelated_cloud_resources: [{ id: "cloud:2", candidate_status: "ambiguous_anchor" }],
      uncorrelated_cloud_resources_truncated: true,
      hostnames: [{ hostname: "api.example.com", environment: "prod" }],
      entrypoints: [{ type: "hostname", target: "api.example.com", visibility: "public" }],
    };
    const ctx: ContextResponse = {
      cloud_resources: [{ id: "cloud:3", name: "fn", resource_type: "aws_lambda_function" }],
      entrypoints: [{ type: "docs_route", target: "/prod/docs" }],
    };
    expect(story.cloud_resources?.[0]?.resource_type).toBe("aws_ecs_service");
    expect(story.uncorrelated_cloud_resources_truncated).toBe(true);
    expect(ctx.cloud_resources?.[0]?.name).toBe("fn");
    expect(ctx.entrypoints?.[0]?.target).toBe("/prod/docs");
  });
});

describe("humanizeProvenanceList", () => {
  it("dedupes labels that several tokens map to", () => {
    expect(
      humanizeProvenanceList(["argocd_application", "argocd_applicationset", "helm_chart"]),
    ).toEqual(["ArgoCD", "Helm"]);
  });
});
