import { describe, expect, it } from "vitest";

import {
  accountRollups,
  classifyCloudIacManagement,
  cloudNetworkGraph,
  distinctCount,
  explorerPath,
  familyForType,
  familyRollups,
  originTone,
  repoLabel,
  repoSourcePath,
} from "./cloudFamilies";
import type { CloudResourceRow } from "../../api/cloudResources";

function row(id: string, overrides: Partial<CloudResourceRow> = {}): CloudResourceRow {
  return {
    id,
    resourceType: "aws_iam_role",
    name: id,
    provider: "aws",
    region: "us-east-1",
    accountId: "acct-1",
    arn: "",
    serviceName: "",
    serviceKind: "",
    state: "",
    managementOrigin: "",
    owningRepoId: "",
    terraformStateAddress: "",
    attributes: {},
    ...overrides,
  };
}

describe("cloud families", () => {
  it("classifies resource types into families", () => {
    expect(familyForType("aws_iam_role").key).toBe("identity");
    expect(familyForType("aws_s3_bucket").key).toBe("storage");
    expect(familyForType("aws_lb").key).toBe("network");
    expect(familyForType("aws_lambda_function").key).toBe("compute");
    expect(familyForType("aws_cloudwatch_metric_alarm").key).toBe("observability");
    expect(familyForType("aws_kms_key").key).toBe("other");
  });

  it("sums weighted type counts into families, largest first", () => {
    const families = familyRollups([
      { resourceType: "aws_iam_role", count: 3 },
      { resourceType: "aws_iam_policy", count: 4 },
      { resourceType: "aws_s3_bucket", count: 10 },
    ]);
    expect(families.map((f) => [f.key, f.count])).toEqual([
      ["storage", 10],
      ["identity", 7],
    ]);
  });

  it("rolls up accounts and distinct values with unknown buckets", () => {
    const rows = [row("a"), row("b"), row("c", { accountId: "", region: "" })];
    expect(accountRollups(rows).map((a) => [a.id, a.count])).toEqual([
      ["acct-1", 2],
      ["unknown", 1],
    ]);
    expect(distinctCount(rows, (r) => r.region)).toBe(2);
  });

  it("builds link helpers and origin tones", () => {
    expect(originTone("declared")).toBe("teal");
    expect(originTone("applied")).toBe("violet");
    expect(originTone("observed")).toBe("ember");
    expect(originTone("")).toBe("neutral");
    expect(repoLabel("repository:checkout-service")).toBe("checkout-service");
    expect(repoLabel("plain")).toBe("plain");
    expect(repoSourcePath("repository:a/b")).toBe("/repositories/repository%3Aa%2Fb/source");
    expect(explorerPath("cloud:aws:x")).toBe("/explorer?q=cloud%3Aaws%3Ax");
  });

  it("lays out one account's page as a deduplicated layered graph", () => {
    const rows = [
      row("r1"),
      row("r2"),
      row("s1", { resourceType: "aws_s3_bucket", region: "us-west-2" }),
      row("other", { accountId: "acct-2" }),
    ];
    const graph = cloudNetworkGraph(rows, "acct-1");
    expect(graph.nodes.map((n) => n.id).sort()).toEqual(
      [
        "account:acct-1",
        "region:us-east-1",
        "region:us-west-2",
        "family:us-east-1:identity",
        "family:us-west-2:storage",
        "r1",
        "r2",
        "s1",
      ].sort(),
    );
    // account->region and region->family edges appear once each.
    expect(graph.edges).toHaveLength(2 + 2 + 3);
    expect(cloudNetworkGraph(rows, "")).toEqual({ nodes: [], edges: [] });
    expect(cloudNetworkGraph(rows, "missing")).toEqual({ nodes: [], edges: [] });
  });

  it("classifies IaC management consistently across Terraform, Terragrunt, Crossplane, Kubernetes, Declared, and Unmanaged", () => {
    expect(
      classifyCloudIacManagement(row("a", { attributes: { controller: "crossplane" } })),
    ).toMatchObject({ shortLabel: "Crossplane", label: "Managed by Crossplane" });
    expect(
      classifyCloudIacManagement(row("b", { attributes: { iac_tool: "terragrunt" } })),
    ).toMatchObject({ shortLabel: "Terragrunt", label: "Managed by Terragrunt" });
    expect(
      classifyCloudIacManagement(row("c", { attributes: { managed_by: "kubernetes" } })),
    ).toMatchObject({ shortLabel: "Kubernetes", label: "Managed by Kubernetes" });
    expect(
      classifyCloudIacManagement(row("d", { terraformStateAddress: "aws_s3_bucket.main" })),
    ).toMatchObject({ shortLabel: "Terraform", label: "Managed by Terraform" });
    expect(
      classifyCloudIacManagement(
        row("e", { managementOrigin: "observed", owningRepoId: "repository:infra" }),
      ),
    ).toMatchObject({ shortLabel: "Declared IaC", label: "Declared in IaC" });
    expect(classifyCloudIacManagement(row("f", { managementOrigin: "observed" }))).toMatchObject({
      shortLabel: "Unmanaged",
      label: "Unmanaged (No IaC observed)",
    });
  });
});
