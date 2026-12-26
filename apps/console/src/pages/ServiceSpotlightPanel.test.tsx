import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { vi, type MockInstance } from "vitest";

import { ServiceSpotlightPanel } from "./ServiceSpotlightPanel";
import type { ServiceSpotlight } from "../api/serviceSpotlight";

describe("ServiceSpotlightPanel", () => {
  let consoleError: MockInstance<typeof console.error>;

  beforeEach(() => {
    consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    vi.stubGlobal("fetch", emptyCodeTopicFetch());
  });

  afterEach(() => {
    consoleError.mockRestore();
    vi.unstubAllGlobals();
  });

  it("presents deployment lanes before raw evidence details", async () => {
    render(<ServiceSpotlightPanel spotlight={spotlight} />);

    expect(screen.getByRole("heading", { level: 1, name: "catalog-api" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Service Atlas" })).toBeInTheDocument();
    expect(screen.getByText("Partial coverage")).toBeInTheDocument();
    expect(screen.getByText("26 repositories")).toBeInTheDocument();
    expect(screen.getByText("6 evidence families")).toBeInTheDocument();
    expect(screen.getByText("Fresh truth")).toBeInTheDocument();
    expect(screen.getByRole("complementary", { name: "Evidence drilldown" })).toBeInTheDocument();
    expect(screen.getAllByText("38 endpoints").length).toBeGreaterThan(0);
    expect(screen.getByText("44 methods")).toBeInTheDocument();
    expect(screen.getAllByText("2 lanes").length).toBeGreaterThan(0);
    expect(screen.getByText("25 references")).toBeInTheDocument();
    expect(screen.getByText("17 typed dependents")).toBeInTheDocument();
    expect(screen.getAllByText(/Dual deployment/i).length).toBeGreaterThan(0);
    expect(screen.queryByRole("heading", { name: "Traffic path" })).not.toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: "Investigation coverage" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "API endpoints" })).not.toBeInTheDocument();

    const relationshipMap = screen.getByRole("group", { name: "catalog-api relationship map" });
    expect(within(relationshipMap).getByText("catalog-api")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Deployment flow" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByRole("button", { name: "Config dependencies" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reset view" })).toBeInTheDocument();

    expect(screen.getAllByText("dev, prod, qa, platform-prod, ops-test").length).toBeGreaterThan(0);
    expect(screen.getAllByText("7 items").length).toBeGreaterThan(0);
    expect(screen.getAllByText("DEPLOYS_FROM").length).toBeGreaterThan(0);
    expect(screen.queryByText("Lane evidence")).not.toBeInTheDocument();
    expect(within(relationshipMap).getByText("terraform-stack-node10")).toBeInTheDocument();
    expect(within(relationshipMap).getByText("iac-eks-argocd")).toBeInTheDocument();
    expect(
      within(relationshipMap).queryByText("terraform-stack-marketplace"),
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Config dependencies" }));

    const configRelationshipMap = screen.getByRole("group", {
      name: "catalog-api relationship map",
    });
    expect(
      within(configRelationshipMap).getByText("terraform-stack-marketplace"),
    ).toBeInTheDocument();
    expect(within(configRelationshipMap).getAllByText("READS_CONFIG_FROM").length).toBeGreaterThan(
      0,
    );
    expect(within(configRelationshipMap).queryByText("iac-eks-argocd")).not.toBeInTheDocument();

    expect(
      screen.queryByRole("heading", { name: "Repos that mention it" }),
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /^Impact review\b/ }));

    expect(screen.getByRole("heading", { name: "Investigation coverage" })).toBeInTheDocument();
    expect(screen.getByText("Partial")).toBeInTheDocument();
    expect(screen.getByText("26 with evidence of 26 checked")).toBeInTheDocument();
    expect(screen.getAllByText("API Surface").length).toBeGreaterThan(0);
    expect(screen.getAllByText("38 endpoint(s) across 0 spec file(s)").length).toBeGreaterThan(0);
    expect(screen.getByText("Service story")).toBeInTheDocument();
    expect(screen.getAllByText("retrieve the full one-call dossier").length).toBeGreaterThan(0);
    expect(screen.getByRole("heading", { name: "Impact review" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /^Traffic and config\b/ }));

    expect(screen.getByRole("heading", { name: "Traffic path" })).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "catalog-api traffic path" })).toBeInTheDocument();
    expect(screen.getAllByText("catalog-api.prod.example.internal").length).toBeGreaterThan(0);
    expect(screen.getAllByText("CloudFront distribution").length).toBeGreaterThan(1);
    expect(screen.getAllByText("origin-alb-primary").length).toBeGreaterThan(1);
    expect(screen.getAllByText("prod").length).toBeGreaterThan(1);
    expect(screen.getByText("CloudFront distribution E123")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Configuration influence" })).toBeInTheDocument();
    expect(screen.getByText("image.tag")).toBeInTheDocument();
    expect(screen.getByText("resources.limits.cpu")).toBeInTheDocument();
    expect(screen.getAllByText("iac-eks-argocd").length).toBeGreaterThan(0);
    expect(screen.getAllByText(/clusters\/prod\/catalog-api\/values.yaml/).length).toBeGreaterThan(
      0,
    );
    expect(screen.getByText("get_file_lines from line 17")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /^API and relationships\b/ }));

    const deploymentSources = screen.getByRole("region", { name: "Deployment sources" });
    expect(
      within(deploymentSources).getByRole("heading", { name: "Deployment sources" }),
    ).toBeInTheDocument();
    expect(within(deploymentSources).queryByText("READS_CONFIG_FROM")).not.toBeInTheDocument();
    expect(
      within(deploymentSources).queryByText("terraform-stack-marketplace"),
    ).not.toBeInTheDocument();

    const dependencyGraph = screen.getByRole("region", { name: "Config and dependency graph" });
    expect(
      within(dependencyGraph).getByRole("heading", { name: "Config and dependency graph" }),
    ).toBeInTheDocument();
    expect(within(dependencyGraph).getByText("Runtime provisioning")).toBeInTheDocument();
    expect(within(dependencyGraph).getByText("Configuration access")).toBeInTheDocument();
    expect(within(dependencyGraph).getAllByText("Terraform resource").length).toBeGreaterThan(0);
    expect(within(dependencyGraph).getByText("READS_CONFIG_FROM")).toBeInTheDocument();
    expect(within(dependencyGraph).getByText("terraform-stack-marketplace")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Repos that mention it" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Typed dependents" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Upstream relationships" })).toBeInTheDocument();
    expect(screen.getAllByText("ArgoCD").length).toBeGreaterThan(0);
    expect(screen.getByText("25 observed")).toBeInTheDocument();
    expect(screen.getByText("17 observed")).toBeInTheDocument();

    const search = screen.getByRole("searchbox", { name: "Search API endpoints" });
    fireEvent.change(search, { target: { value: "listing" } });
    expect(screen.getByText("/getListing")).toBeInTheDocument();
    expect(screen.queryByText("/_version")).not.toBeInTheDocument();
    expect(consoleError).not.toHaveBeenCalledWith(
      expect.stringContaining("Encountered two children with the same key"),
    );
    await waitFor(() => expect(globalThis.fetch).toHaveBeenCalled());
  });

  it("adds bounded code-topic evidence when the MCP contract returns topic results", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        Response.json({
          data: {
            coverage: {
              empty: false,
              limit: 6,
              returned_count: 3,
              searched_terms: ["api", "handlers", "dependencies"],
              truncated: false,
            },
            evidence_groups: [
              {
                language: "json",
                matched_terms: ["api", "dependencies"],
                rank: 1,
                recommended_next_calls: [
                  {
                    args: {
                      relative_path: "package-lock.json",
                      repo_id: "catalog-api",
                    },
                    tool: "get_file_lines",
                  },
                ],
                relative_path: "package-lock.json",
                score: 99,
                source_kind: "file",
              },
              {
                entity_name: "getListing",
                entity_type: "Function",
                language: "typescript",
                matched_terms: ["api", "handlers"],
                rank: 2,
                recommended_next_calls: [
                  {
                    args: {
                      end_line: 44,
                      relative_path: "server/handlers/listing.ts",
                      repo_id: "catalog-api",
                      start_line: 12,
                    },
                    tool: "get_file_lines",
                  },
                  {
                    args: {
                      direction: "both",
                      entity_id: "content-entity:e_listing",
                      limit: 25,
                      repo_id: "catalog-api",
                    },
                    tool: "get_code_relationship_story",
                  },
                ],
                relative_path: "server/handlers/listing.ts",
                score: 32,
                source_kind: "symbol",
              },
              {
                language: "typescript",
                matched_terms: ["api", "handlers"],
                rank: 3,
                recommended_next_calls: [],
                relative_path: "server/routes/listing.ts",
                score: 18,
                source_kind: "file",
              },
            ],
            matched_files: [
              {
                language: "json",
                relative_path: "package-lock.json",
              },
              {
                language: "typescript",
                relative_path: "server/handlers/listing.ts",
              },
            ],
            matched_symbols: [
              {
                entity_name: "getListing",
                entity_type: "Function",
                language: "typescript",
                rank: 1,
                relative_path: "server/handlers/listing.ts",
              },
            ],
            recommended_next_calls: [
              {
                args: {
                  relative_path: "package-lock.json",
                  repo_id: "catalog-api",
                },
                tool: "get_file_lines",
              },
            ],
            topic: "catalog-api API handlers",
          },
          error: null,
          truth: {
            basis: "content_index",
            capability: "code_search.topic_investigation",
            freshness: { state: "fresh" },
            level: "derived",
            profile: "production",
          },
        }),
      ),
    );

    render(<ServiceSpotlightPanel spotlight={spotlight} />);
    fireEvent.click(screen.getByRole("button", { name: /^Impact review\b/ }));

    expect(
      await screen.findByRole("heading", { name: "Code paths Eshu found" }),
    ).toBeInTheDocument();
    expect(screen.getByText("2")).toBeInTheDocument();
    expect(screen.getAllByText("getListing").length).toBeGreaterThan(0);
    expect(screen.getAllByText("server/handlers/listing.ts").length).toBeGreaterThan(0);
    expect(screen.queryByText("package-lock.json")).not.toBeInTheDocument();
    expect(screen.getByText("Source lines")).toBeInTheDocument();
    expect(screen.getByText("Code relationship story")).toBeInTheDocument();
  });
});

function emptyCodeTopicFetch(): ReturnType<typeof vi.fn> {
  return vi.fn(async () =>
    Response.json({
      data: {
        coverage: {
          empty: true,
          limit: 6,
          returned_count: 0,
          searched_terms: [],
          truncated: false,
        },
        evidence_groups: [],
        matched_files: [],
        matched_symbols: [],
        recommended_next_calls: [],
        topic: "empty",
      },
      error: null,
      truth: {
        basis: "content_index",
        capability: "code_search.topic_investigation",
        freshness: { state: "fresh" },
        level: "derived",
        profile: "production",
      },
    }),
  );
}

const spotlight: ServiceSpotlight = {
  api: {
    endpointCount: 38,
    endpoints: [
      {
        methods: ["get"],
        operationIds: ["getListing"],
        path: "/getListing",
        sourcePaths: ["specs/index.yaml"],
      },
      {
        methods: ["get"],
        operationIds: ["getVersion"],
        path: "/_version",
        sourcePaths: ["catalog-specs.yaml"],
      },
      {
        methods: ["get"],
        operationIds: ["getVersion"],
        path: "/_version",
        sourcePaths: ["openapi/catalog-specs.yaml"],
      },
    ],
    methodCount: 44,
    sourcePaths: ["catalog-specs.yaml", "specs/index.yaml"],
  },
  consumers: [
    {
      consumerKinds: ["service_reference_consumer"],
      matchedValues: ["catalog-api"],
      relationshipTypes: [],
      repository: "terraform-stack-node10",
      samplePaths: ["environments/prod/ecs.tf"],
    },
  ],
  configInfluence: {
    coverage: {
      limit: 25,
      queryShape: "deployment_config_influence_story",
      truncated: false,
    },
    repositories: [
      { name: "catalog-api", roles: ["service_owner"] },
      { name: "iac-eks-argocd", roles: ["configuration_artifact", "deployment_source"] },
    ],
    sections: [
      {
        count: 1,
        items: [
          {
            evidenceKind: "helm_values_reference",
            label: "values.yaml",
            path: "clusters/prod/catalog-api/values.yaml",
            repoName: "iac-eks-argocd",
            value: "shared values",
          },
        ],
        label: "Values layers",
      },
      {
        count: 1,
        items: [
          {
            evidenceKind: "helm_values_reference",
            label: "image.tag",
            path: "clusters/prod/catalog-api/values.yaml",
            repoName: "iac-eks-argocd",
            value: "ghcr.io/items/catalog-api:1.2.3",
          },
        ],
        label: "Image tags",
      },
      {
        count: 0,
        items: [],
        label: "Runtime settings",
      },
      {
        count: 1,
        items: [
          {
            evidenceKind: "kubernetes_resource_limit",
            label: "resources.limits.cpu",
            path: "charts/catalog-api/templates/deployment.yaml",
            repoName: "helm-charts",
            value: "500m",
          },
        ],
        label: "Resource limits",
      },
      {
        count: 1,
        items: [
          {
            evidenceKind: "kubernetes_resource",
            label: "Deployment",
            path: "",
            repoName: "",
            value: "catalog-api",
          },
        ],
        label: "Rendered targets",
      },
      {
        count: 1,
        items: [
          {
            action: "get_file_lines",
            evidenceKind: "helm_values_reference",
            label: "values.yaml",
            line: 17,
            path: "clusters/prod/catalog-api/values.yaml",
            repoName: "iac-eks-argocd",
            value: "",
          },
        ],
        label: "Read first",
      },
    ],
    serviceName: "catalog-api",
    summary: "catalog-api is influenced by 1 values layer and 1 image tag source.",
  },
  graphDependents: [
    {
      consumerKinds: ["graph_provisioning_consumer"],
      matchedValues: ["catalog-api"],
      relationshipTypes: ["DEPLOYS_FROM"],
      repository: "iac-eks-argocd",
      samplePaths: [],
    },
  ],
  dependencies: [
    {
      evidenceCount: 4,
      rationale: "Reusable workflow owns deployment logic.",
      targetName: "core-engineering-automation",
      type: "DEPLOYS_FROM",
    },
  ],
  deploymentGraph: { links: [], nodes: [] },
  lanes: [
    {
      environments: ["dev", "prod", "qa", "platform-prod", "ops-test"],
      evidenceCount: 7,
      label: "Kubernetes",
      relationshipTypes: ["DEPLOYS_FROM"],
      resolvedCount: 3,
      sourceRepos: ["catalog-api", "iac-eks-argocd", "helm-charts"],
    },
    {
      environments: ["dev", "prod", "qa"],
      evidenceCount: 1,
      label: "ECS",
      relationshipTypes: ["PROVISIONS_DEPENDENCY_FOR"],
      resolvedCount: 1,
      sourceRepos: ["terraform-stack-node10"],
    },
  ],
  name: "catalog-api",
  hostnames: [
    {
      environment: "prod",
      hostname: "catalog-api.prod.example.internal",
      path: "config/production.json",
    },
  ],
  trafficPaths: [
    {
      edge: "CloudFront distribution",
      environment: "prod",
      evidenceKind: "aws_cloudfront_distribution",
      hostname: "catalog-api.prod.example.internal",
      origin: "origin-alb-primary",
      reason: "CloudFront distribution E123",
      runtime: "ECS prod",
      sourceRepo: "terraform-stack-node10",
      visibility: "public",
      workload: "catalog-api",
    },
  ],
  relationshipCounts: { downstream: 42, graphDependents: 17, references: 25, upstream: 35 },
  relationshipClusters: [
    {
      description: "Repos and artifacts that deploy this service into a runtime.",
      evidenceCount: 7,
      kind: "deployment",
      label: "Deployment sources",
      relationshipTypes: ["DEPLOYS_FROM"],
      repositories: [
        {
          evidenceKinds: ["ARGOCD_APPLICATIONSET_DEPLOY_SOURCE"],
          paths: ["applicationsets/api-node/kustomization.yaml"],
          relationshipTypes: ["DEPLOYS_FROM"],
          repository: "iac-eks-argocd",
          technology: "argocd",
        },
        {
          evidenceKinds: ["HELM_VALUES_REFERENCE"],
          paths: ["argocd/catalog-api/overlays/qa/values.yaml"],
          relationshipTypes: ["DEPLOYS_FROM"],
          repository: "helm-charts",
          technology: "helm",
        },
      ],
      technology: "kubernetes",
    },
    {
      description: "Infrastructure resources that provision runtime dependencies for this service.",
      evidenceCount: 1,
      kind: "runtime_provisioning",
      label: "Runtime provisioning",
      relationshipTypes: ["PROVISIONS_DEPENDENCY_FOR"],
      repositories: [
        {
          evidenceKinds: ["TERRAFORM_ECS_SERVICE"],
          paths: ["environments/dev/ecs.tf"],
          relationshipTypes: ["PROVISIONS_DEPENDENCY_FOR"],
          repository: "terraform-stack-node10",
          technology: "terraform",
        },
      ],
      technology: "terraform",
    },
    {
      description:
        "Repos that read, grant, or depend on this service's config such as SSM parameters.",
      evidenceCount: 2,
      kind: "configuration_access",
      label: "Configuration access",
      relationshipTypes: ["READS_CONFIG_FROM"],
      repositories: [
        {
          evidenceKinds: ["TERRAFORM_IAM_PERMISSION"],
          paths: ["environments/dev/resources.tf"],
          relationshipTypes: ["READS_CONFIG_FROM"],
          repository: "terraform-stack-marketplace",
          technology: "terraform",
        },
        {
          evidenceKinds: ["TERRAFORM_IAM_PERMISSION"],
          paths: ["environments/dev/resources.tf"],
          relationshipTypes: ["READS_CONFIG_FROM"],
          repository: "terraform-stack-datax",
          technology: "terraform",
        },
      ],
      technology: "terraform",
    },
  ],
  repoName: "catalog-api",
  trust: { basis: "hybrid", freshness: "fresh", level: "derived", profile: "production" },
  investigation: {
    coverage: {
      reason: "evidence was found, but Eshu cannot prove exhaustive coverage",
      repositoryCount: 26,
      repositoriesWithEvidence: 26,
      state: "partial",
      truncated: false,
    },
    evidenceFamilies: [
      "api_surface",
      "deployment_lanes",
      "documentation",
      "downstream_consumers",
      "support",
      "upstream_dependencies",
    ],
    findings: [
      {
        family: "api_surface",
        path: "api_surface",
        summary: "38 endpoint(s) across 0 spec file(s)",
      },
    ],
    nextCalls: [
      {
        arguments: { workload_id: "catalog-api" },
        reason: "retrieve the full one-call dossier",
        tool: "get_service_story",
      },
    ],
    repositories: [
      {
        evidenceFamilies: ["api_surface", "deployment_lanes"],
        name: "catalog-api",
        roles: ["service_owner"],
      },
    ],
  },
  summary:
    "catalog-api exposes 38 endpoint(s), runs through 2 deployment lane(s), has 35 upstream relationship(s), and 42 downstream relationship(s).",
};
