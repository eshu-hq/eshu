import { describe, expect, it } from "vitest";

import {
  buildCloudResources,
  buildEndpoints,
  cloudResourcesTruncated,
  serviceCloudResourceKey,
  serviceEndpointKey,
} from "./eshuServiceCloud";

describe("buildCloudResources", () => {
  it("maps correlated ECS, ALB, SQS, RDS, and Lambda resources from context and story", () => {
    const resources = buildCloudResources(
      {
        cloud_resources: [
          {
            id: "cloud:ecs-service",
            name: "checkout-ecs-service",
            resource_type: "aws_ecs_service",
            provider: "aws",
            environment: "prod",
            region: "us-east-1",
            account_id: "111111111111",
            relationship_basis: "terraform_reference",
          },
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
      },
      {
        cloud_resources: [
          {
            id: "cloud:task-def",
            name: "checkout-task-definition",
            resource_type: "aws_ecs_task_definition",
            provider: "aws",
            environment: "prod",
            region: "us-east-1",
            account_id: "111111111111",
          },
          {
            id: "cloud:sqs",
            name: "checkout-queue",
            kind: "aws_sqs_queue",
            provider: "aws",
            environment: "prod",
            region: "us-east-1",
            account_id: "111111111111",
          },
          {
            id: "cloud:rds",
            resource_id: "checkout-db",
            resource_type: "aws_db_instance",
            provider: "aws",
            environment: "prod",
            region: "us-west-2",
            account_id: "111111111111",
          },
          {
            id: "cloud:lambda",
            name: "checkout-fn",
            resource_type: "aws_lambda_function",
            provider: "aws",
            environment: "prod",
            region: "us-east-1",
            account_id: "111111111111",
          },
        ],
      },
    );

    expect(resources).toHaveLength(6);
    expect(resources.every((resource) => resource.correlated)).toBe(true);
    expect(resources.map((resource) => resource.name)).toContain("checkout-ecs-service");
    expect(resources.map((resource) => resource.name)).toContain("checkout-task-definition");
    expect(resources.map((resource) => resource.name)).toContain("checkout-db");
    const ecs = resources.find((resource) => resource.id === "cloud:ecs-service");
    expect(ecs).toMatchObject({
      provider: "aws",
      resourceType: "aws_ecs_service",
      region: "us-east-1",
      accountId: "111111111111",
      environment: "prod",
      basis: "terraform_reference",
    });
    const sqs = resources.find((resource) => resource.id === "cloud:sqs");
    expect(sqs?.resourceType).toBe("aws_sqs_queue");
  });

  it("labels uncorrelated resources as candidates with correlated false", () => {
    const resources = buildCloudResources(
      {
        uncorrelated_cloud_resources: [
          {
            id: "cloud:candidate",
            name: "maybe-queue",
            resource_service: "sqs",
            provider: "aws",
            environment: "prod",
            region: "us-east-1",
            account_id: "111111111111",
            candidate_status: "ambiguous_anchor",
          },
        ],
      },
      {},
    );

    expect(resources).toEqual([
      expect.objectContaining({
        id: "cloud:candidate",
        name: "maybe-queue",
        resourceType: "sqs",
        correlated: false,
        basis: "ambiguous_anchor",
      }),
    ]);
  });

  it("lets a correlated resource win over the same uncorrelated resource by id and by arn", () => {
    const byId = buildCloudResources(
      {
        cloud_resources: [{ id: "cloud:shared", name: "shared", provider: "aws" }],
        uncorrelated_cloud_resources: [{ id: "cloud:shared", name: "shared", provider: "aws" }],
      },
      {},
    );
    expect(byId).toHaveLength(1);
    expect(byId[0]?.correlated).toBe(true);

    const arn = "arn:aws:ecs:us-east-1:111111111111:service/checkout";
    const byArn = buildCloudResources(
      {
        cloud_resources: [{ id: "cloud:a", name: "checkout", arn, provider: "aws" }],
        uncorrelated_cloud_resources: [{ id: "cloud:b", name: "other-name", arn, provider: "aws" }],
      },
      {},
    );
    expect(byArn).toHaveLength(1);
    expect(byArn[0]?.correlated).toBe(true);
    expect(byArn[0]?.id).toBe("cloud:a");
  });

  it("drops empty and malformed rows", () => {
    const resources = buildCloudResources(
      {
        cloud_resources: [
          {},
          { id: "  " },
          null as never,
          "nope" as never,
          { name: "kept", provider: "aws" },
        ],
        uncorrelated_cloud_resources: "nope" as never,
      },
      { cloud_resources: undefined },
    );
    expect(resources.map((resource) => resource.name)).toEqual(["kept"]);
  });

  it("sorts deterministically with correlated first, then provider, type, environment, name", () => {
    const resources = buildCloudResources(
      {
        uncorrelated_cloud_resources: [
          { id: "u1", name: "aaa", provider: "aws", resource_type: "aws_sqs_queue" },
        ],
        cloud_resources: [
          { id: "c2", name: "zzz", provider: "gcp", resource_type: "google_pubsub" },
          {
            id: "c1",
            name: "bbb",
            provider: "aws",
            resource_type: "aws_lambda_function",
            environment: "prod",
          },
          {
            id: "c0",
            name: "aaa",
            provider: "aws",
            resource_type: "aws_lambda_function",
            environment: "dev",
          },
        ],
      },
      {},
    );
    expect(resources.map((resource) => resource.id)).toEqual(["c0", "c1", "c2", "u1"]);
  });

  it("keeps distinct correlated ids separate and still dedupes identical id-less rows", () => {
    const distinctIds = buildCloudResources(
      {
        cloud_resources: [
          { id: "cloud:1", name: "shared-svc", provider: "aws", resource_type: "aws_ecs_service" },
          { id: "cloud:2", name: "shared-svc", provider: "aws", resource_type: "aws_ecs_service" },
        ],
      },
      {},
    );
    expect(distinctIds.map((resource) => resource.id)).toEqual(["cloud:1", "cloud:2"]);

    const idLess = buildCloudResources(
      {
        cloud_resources: [{ name: "bare-resource" }, { name: "bare-resource" }],
      },
      {},
    );
    expect(idLess).toHaveLength(1);
  });

  it("reports truncation whenever either response flags it, even with empty or correlated-only rows", () => {
    expect(cloudResourcesTruncated({ uncorrelated_cloud_resources_truncated: true }, {})).toBe(
      true,
    );
    expect(cloudResourcesTruncated({}, { uncorrelated_cloud_resources_truncated: true })).toBe(
      true,
    );
    expect(cloudResourcesTruncated({ uncorrelated_cloud_resources_truncated: false }, {})).toBe(
      false,
    );
    expect(cloudResourcesTruncated({}, {})).toBe(false);
  });

  it("builds stable keys", () => {
    const [resource] = buildCloudResources(
      {
        cloud_resources: [
          { id: "c1", name: "svc", provider: "aws", resource_type: "aws_ecs_service" },
        ],
      },
      {},
    );
    expect(resource).toBeDefined();
    if (!resource) return;
    expect(serviceCloudResourceKey(resource)).toContain("c1");
    expect(serviceCloudResourceKey(resource)).toBe(serviceCloudResourceKey({ ...resource }));
  });
});

describe("buildEndpoints", () => {
  it("unions entrypoints and hostnames and keeps the richer entrypoint on a duplicate hostname", () => {
    const endpoints = buildEndpoints(
      {
        entrypoints: [
          {
            type: "hostname",
            target: "checkout.example.com",
            environment: "prod",
            visibility: "public",
            relative_path: "k8s/ingress.yaml",
          },
        ],
        hostnames: [
          { hostname: "checkout.example.com", environment: "prod", relative_path: "other.yaml" },
        ],
      },
      {
        hostnames: [{ hostname: "internal.example.com", environment: "prod" }],
        entrypoints: [
          {
            type: "docs_route",
            target: "/prod/docs",
            environment: "prod",
            visibility: "internal",
          },
        ],
      },
    );

    expect(endpoints).toHaveLength(3);
    const checkout = endpoints.find((endpoint) => endpoint.target === "checkout.example.com");
    expect(checkout).toMatchObject({
      kind: "hostname",
      visibility: "public",
      filePath: "k8s/ingress.yaml",
    });
    expect(endpoints.find((endpoint) => endpoint.target === "/prod/docs")).toMatchObject({
      kind: "docs_route",
      visibility: "internal",
    });
    expect(endpoints.find((endpoint) => endpoint.target === "internal.example.com")).toMatchObject({
      kind: "hostname",
      visibility: "",
    });
  });

  it("merges missing path, visibility, and specific kind when a bare entrypoint arrives first", () => {
    const endpoints = buildEndpoints(
      {
        entrypoints: [{ type: "hostname", target: "api.example.com", environment: "prod" }],
        hostnames: [
          {
            hostname: "api.example.com",
            environment: "prod",
            relative_path: "charts/api/values-prod.yaml",
          },
        ],
      },
      {
        entrypoints: [
          {
            type: "docs_route",
            target: "api.example.com",
            environment: "prod",
            visibility: "public",
          },
        ],
      },
    );

    expect(endpoints).toEqual([
      {
        target: "api.example.com",
        kind: "docs_route",
        environment: "prod",
        visibility: "public",
        filePath: "charts/api/values-prod.yaml",
      },
    ]);
  });

  it("keeps the same hostname in different environments and drops malformed rows", () => {
    const endpoints = buildEndpoints(
      {
        hostnames: [
          { hostname: "api.example.com", environment: "prod" },
          { hostname: "api.example.com", environment: "qa" },
          { hostname: "  " },
          null as never,
        ],
        entrypoints: [{ target: "" }, "nope" as never],
      },
      {},
    );
    expect(endpoints.map((endpoint) => endpoint.environment).sort()).toEqual(["prod", "qa"]);
  });

  it("sorts named environments first and public before internal, then target", () => {
    const endpoints = buildEndpoints(
      {
        entrypoints: [
          { type: "hostname", target: "z.example.com", visibility: "public" },
          {
            type: "hostname",
            target: "b.example.com",
            environment: "prod",
            visibility: "internal",
          },
          { type: "hostname", target: "a.example.com", environment: "prod", visibility: "public" },
        ],
      },
      {},
    );
    expect(endpoints.map((endpoint) => endpoint.target)).toEqual([
      "a.example.com",
      "b.example.com",
      "z.example.com",
    ]);
    const [first] = endpoints;
    expect(first).toBeDefined();
    if (first) expect(serviceEndpointKey(first)).toContain("a.example.com");
  });
});
