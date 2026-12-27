import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import axe from "axe-core";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ServiceSpotlight } from "./api/serviceSpotlight";
import { App } from "./App";
import { GraphCanvas } from "./components/GraphCanvas";
import { SuggestedQuestions } from "./components/SuggestedQuestions";
import { CloudResourceTable } from "./pages/cloud/CloudResourceTable";
import { RepositoryCoverageTile } from "./pages/DeadCodeRepositoryCoverageTile";
import { ServiceChangeSurfacePanel } from "./pages/ServiceChangeSurfacePanel";
import { ServiceSpotlightPanel } from "./pages/ServiceSpotlightPanel";
import { ServiceTrafficPathPanel } from "./pages/ServiceTrafficPathPanel";
import { ServiceDeploymentLaneMap } from "./visualization/ServiceDeploymentLaneMap";

const ROUTES_TO_AUDIT = [
  "/catalog",
  "/cloud",
  "/cloud?tab=inventory",
  "/cloud?tab=topology",
  "/cloud-drift?provider=aws&scope_id=aws:123456789012:us-east-1",
  "/cloud-drift?tab=terraform&tf_scope_id=state_snapshot:s3:demo-prod",
  "/code-graph",
  "/dashboard",
  "/dead-code",
  "/dependencies",
  "/explorer",
  "/exposure",
  "/findings",
  "/iac",
  "/iac?tab=modules",
  "/iac?tab=providers",
  "/images",
  "/impact?kind=service&target=checkout-service",
  "/impact?kind=service&target=checkout-service&tab=deployment",
  "/replatforming?scope_kind=account&account_id=123456789012",
  "/repositories",
  "/repositories/repository:checkout-service/source",
  "/sbom",
  "/secrets-iam",
  "/service-report/checkout-service",
  "/service-story/checkout-service",
  "/topology",
  "/vulnerabilities",
  "/workspace/services/checkout-api",
] as const;

function createStubCanvas2dContext(): CanvasRenderingContext2D {
  let lastText = "";
  const ctx = {
    canvas: { width: 100, height: 20 },
    font: "",
    textBaseline: "top",
    clearRect: () => undefined,
    fillText: (text: string) => {
      lastText = String(text);
    },
    measureText: (text: string) => ({ width: Math.max(10, String(text).length * 8) }),
    getImageData: (_x: number, _y: number, w: number, h: number) => {
      const data = new Uint8ClampedArray(Math.max(1, w * h) * 4);
      const alpha = lastText.length % 255 || 1;
      for (let i = 0; i < data.length; i += 4) {
        data[i + 3] = alpha;
      }
      return { data };
    },
  };
  return ctx as unknown as CanvasRenderingContext2D;
}

const stubRect = {
  width: 100,
  height: 24,
  top: 0,
  left: 0,
  right: 100,
  bottom: 24,
  x: 0,
  y: 0,
  toJSON: () => ({}),
} as DOMRect;

async function auditLabelContentName(container: HTMLElement, label: string): Promise<string[]> {
  const results = await axe.run(container, {
    runOnly: { type: "rule", values: ["label-content-name-mismatch"] },
  });
  const failures: string[] = [];
  for (const violation of results.violations) {
    for (const node of violation.nodes) {
      failures.push(`${label} :: ${node.target.join(" ")} :: ${node.html}`);
    }
  }
  return failures;
}

describe("WCAG 2.5.3 label-content-name-mismatch across console surfaces", () => {
  let svgUaStyle: HTMLStyleElement | null = null;

  beforeEach(() => {
    // jsdom 31 scopes its HTML UA stylesheet to the XHTML namespace, leaving
    // SVG <title>/<desc>/<metadata> with initial `display: inline` instead of
    // non-rendered per SVG 2 §5.1.1. Restore the browser SVG UA rule so axe-core
    // does not concatenate hidden SVG <title> text into visible button labels.
    svgUaStyle = document.createElement("style");
    svgUaStyle.textContent = "svg title, svg desc, svg metadata { display: none; }";
    document.head.appendChild(svgUaStyle);
    const stubCtx = createStubCanvas2dContext();
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(() => stubCtx);
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(() => stubRect);
    vi.spyOn(Element.prototype, "getClientRects").mockImplementation(
      () => [stubRect] as unknown as DOMRectList,
    );
  });

  afterEach(() => {
    svgUaStyle?.remove();
    svgUaStyle = null;
    window.localStorage.clear();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("reports zero label-content-name-mismatch violations across mounted demo routes", async () => {
    const failures: string[] = [];

    for (const path of ROUTES_TO_AUDIT) {
      window.localStorage.setItem(
        "eshu.console.environment",
        JSON.stringify({ mode: "demo", apiBaseUrl: "", recentApiBaseUrls: [] }),
      );
      vi.stubGlobal(
        "fetch",
        vi.fn(async () => {
          throw new Error("demo must not call network fetch");
        }),
      );

      const { container, unmount } = render(
        <MemoryRouter initialEntries={[path]}>
          <App />
        </MemoryRouter>,
      );

      await waitFor(
        () => {
          expect(container.querySelector("nav")).not.toBeNull();
          expect(container.querySelector("[data-page-loading]")).toBeNull();
          expect(container.querySelector("main")).not.toBeNull();
        },
        { timeout: 10_000 },
      );
      await act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 0));
      });

      failures.push(...(await auditLabelContentName(container, path)));
      unmount();
    }

    expect(failures, failures.join("\n")).toEqual([]);
  }, 120_000);

  it("reports zero label-content-name-mismatch violations on remediated widget components", async () => {
    const spotlight: ServiceSpotlight = {
      api: { endpointCount: 1, endpoints: [], methodCount: 1, sourcePaths: [] },
      consumers: [],
      dependencies: [],
      deploymentGraph: { links: [], nodes: [] },
      graphDependents: [],
      hostnames: [],
      investigation: {
        coverage: {
          reason: "bounded fixture evidence",
          repositoriesWithEvidence: 1,
          repositoryCount: 1,
          state: "partial",
          truncated: false,
        },
        evidenceFamilies: ["deployment_lanes"],
        findings: [],
        nextCalls: [],
        repositories: [],
      },
      lanes: [
        {
          environments: ["prod"],
          evidenceCount: 1,
          label: "Kubernetes GitOps",
          relationshipTypes: ["DEPLOYS_FROM"],
          resolvedCount: 1,
          sourceRepos: ["helm-charts"],
        },
      ],
      name: "checkout-service",
      relationshipClusters: [],
      relationshipCounts: { downstream: 1, graphDependents: 1, references: 1, upstream: 1 },
      repoName: "checkout-service",
      summary: "checkout-service service story.",
      trafficPaths: [],
      trust: { basis: "hybrid", freshness: "fresh", level: "derived", profile: "production" },
    };

    const { container } = render(
      <MemoryRouter>
        <div>
          <SuggestedQuestions
            questions={[
              {
                href: "/impact",
                id: "q1",
                kind: "security",
                question: "Which services expose CVE-2024-0001?",
                reason: "Reachable critical finding",
                source: "vulnerabilities",
              },
            ]}
          />
          <RepositoryCoverageTile count={3} expanded={false} onToggle={() => undefined} />
          <CloudResourceTable
            emptyText="None"
            onSelect={() => undefined}
            rows={[
              {
                accountId: "123456789012",
                arn: "arn:aws:iam::123456789012:role/role-a",
                attributes: {},
                id: "cloud:aws:iam_role:role-a",
                managementOrigin: "declared_iac",
                name: "role-a",
                owningRepoId: "repository:checkout-service",
                provider: "aws",
                region: "us-east-1",
                resourceType: "aws_iam_role",
                serviceKind: "service",
                serviceName: "checkout-service",
                state: "active",
                terraformStateAddress: "aws_iam_role.role_a",
              },
            ]}
            selectedId=""
          />
          <GraphCanvas
            graph={{
              edges: [],
              nodes: [
                {
                  col: 0,
                  hero: true,
                  id: "svc:checkout",
                  kind: "service",
                  label: "checkout-service",
                  sub: "sample/checkout",
                },
                {
                  col: 1,
                  id: "vuln:cve-2024-0001",
                  kind: "vuln",
                  label: "CVE-2024-0001",
                  sub: "critical · lodash",
                },
              ],
            }}
            onSelect={() => undefined}
          />
          <ServiceDeploymentLaneMap spotlight={spotlight} />
          <ServiceSpotlightPanel spotlight={spotlight} />
          <ServiceTrafficPathPanel
            paths={[
              {
                edge: "cloudfront:E1234567890",
                environment: "prod",
                evidenceKind: "network_path",
                hostname: "catalog-api.prod.example.internal",
                origin: "abcdefghij1234567890abcdefghij",
                reason: "CloudFront routes production traffic to origin",
                runtime: "eks:prod-us-east-1",
                sourceRepo: "platform/checkout-service",
                visibility: "public",
                workload: "checkout-service",
              },
            ]}
            serviceName="checkout-service"
          />
        </div>
      </MemoryRouter>,
    );

    const failures = await auditLabelContentName(container, "remediated-widgets");
    expect(failures, failures.join("\n")).toEqual([]);
  });

  it("reports zero label-content-name-mismatch violations on ServiceChangeSurfacePanel SVG nodes", async () => {
    window.localStorage.setItem(
      "eshu.console.environment",
      JSON.stringify({
        apiBaseUrl: "http://127.0.0.1:8080",
        mode: "private",
        recentApiBaseUrls: [],
      }),
    );
    vi.stubGlobal(
      "fetch",
      vi.fn(async () =>
        Response.json({
          data: {
            code_surface: {
              changed_files: [{ relative_path: "server/routes/leads.ts", repo_id: "catalog-api" }],
              coverage: {
                limit: 16,
                query_shape: "content_topic_and_changed_path_surface",
                returned_symbols: 1,
                truncated: false,
              },
              evidence_groups: [],
              matched_file_count: 1,
              source_backends: ["postgres_content_store"],
              symbol_count: 1,
              touched_symbols: [],
              topic: "checkout-service impact",
            },
            coverage: {
              direct_count: 1,
              limit: 16,
              max_depth: 4,
              query_shape: "resolved_change_surface_traversal",
              transitive_count: 1,
              truncated: false,
            },
            direct_impact: [
              {
                depth: 1,
                id: "workload:sample-communicator-service",
                labels: ["Workload"],
                name: "sample-communicator-service",
                repo_id: "sample-communicator",
              },
            ],
            impact_summary: { direct_count: 1, total_count: 2, transitive_count: 1 },
            recommended_next_calls: [],
            scope: {
              limit: 16,
              max_depth: 4,
              repo_id: "checkout-service",
              target: "checkout-service",
              target_type: "service",
              topic: "checkout-service impact",
            },
            target_resolution: {
              input: "checkout-service",
              selected: {
                id: "workload:checkout-service",
                labels: ["Workload"],
                name: "checkout-service",
              },
              status: "resolved",
              target_type: "service",
              truncated: false,
            },
            transitive_impact: [
              {
                depth: 2,
                id: "repo:terraform-stack-node10-prod",
                labels: ["Repository"],
                name: "terraform-stack-node10-prod",
                repo_id: "terraform-stack-node10-prod",
              },
            ],
          },
          error: null,
          truth: {
            basis: "hybrid_graph_and_content",
            capability: "platform_impact.change_surface",
            freshness: { state: "fresh" },
            level: "derived",
            profile: "local_authoritative",
          },
        }),
      ),
    );

    const spotlight: ServiceSpotlight = {
      api: { endpointCount: 0, endpoints: [], methodCount: 0, sourcePaths: [] },
      consumers: [],
      dependencies: [],
      deploymentGraph: { links: [], nodes: [] },
      graphDependents: [],
      hostnames: [],
      investigation: {
        coverage: {
          reason: "bounded fixture evidence",
          repositoriesWithEvidence: 1,
          repositoryCount: 1,
          state: "partial",
          truncated: false,
        },
        evidenceFamilies: [],
        findings: [],
        nextCalls: [],
        repositories: [],
      },
      lanes: [],
      name: "checkout-service",
      relationshipClusters: [],
      relationshipCounts: { downstream: 0, graphDependents: 0, references: 0, upstream: 0 },
      repoName: "checkout-service",
      summary: "checkout-service service story.",
      trafficPaths: [],
      trust: { basis: "hybrid", freshness: "fresh", level: "derived", profile: "production" },
    };

    const { container } = render(
      <MemoryRouter>
        <ServiceChangeSurfacePanel spotlight={spotlight} />
      </MemoryRouter>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Run scoped impact review" }));
    await waitFor(() => {
      expect(container.querySelectorAll(".change-surface-node").length).toBeGreaterThan(0);
    });

    const failures = await auditLabelContentName(container, "service-change-surface");
    expect(failures, failures.join("\n")).toEqual([]);
  });
});
