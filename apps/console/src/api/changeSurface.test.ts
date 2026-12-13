import { loadServiceChangeSurface, normalizeChangeSurfaceInvestigation } from "./changeSurface";
import { EshuApiClient } from "./client";
import { inspectionRequest } from "../test/inspectionRequest";

describe("change-surface investigation adapter", () => {
  it("posts a bounded service-scoped investigation request", async () => {
    const calls: Request[] = [];
    const client = new EshuApiClient({
      baseUrl: "http://localhost:8080",
      fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
        const request = inspectionRequest(input, init);
        calls.push(request);
        return Response.json({
          data: changeSurfacePayload(),
          error: null,
          truth: {
            basis: "hybrid_graph_and_content",
            capability: "platform_impact.change_surface",
            freshness: { state: "fresh" },
            level: "derived",
            profile: "local_authoritative",
          },
        });
      },
    });

    const result = await loadServiceChangeSurface({
      client,
      repoName: "catalog-api",
      serviceName: "catalog-api",
    });

    expect(new URL(calls[0]?.url ?? "").pathname).toBe("/api/v0/impact/change-surface/investigate");
    await expect(calls[0]?.json()).resolves.toMatchObject({
      limit: 16,
      max_depth: 4,
      repo_id: "catalog-api",
      service_name: "catalog-api",
    });
    expect(result.impact.totalCount).toBe(5);
    expect(result.directImpact.map((node) => node.name)).toEqual([
      "sample-communicator",
      "sample-spam-fraud",
    ]);
    expect(result.transitiveImpact.map((node) => node.depth)).toEqual([2, 3]);
    expect(result.codeSurface.symbols[0]?.name).toBe("postLead");
    expect(result.codeSurface.symbols[0]).toMatchObject({
      path: "server/routes/leads.ts",
      repoId: "repository:r_catalog",
    });
    expect(result.nextCalls.map((call) => call.tool)).toContain("find_change_surface");
  });

  it("marks the response empty only when no code or graph surface is present", () => {
    const empty = normalizeChangeSurfaceInvestigation({
      code_surface: {
        changed_files: [],
        evidence_groups: [],
        matched_file_count: 0,
        symbol_count: 0,
        touched_symbols: [],
      },
      direct_impact: [],
      impact_summary: {
        direct_count: 0,
        total_count: 0,
        transitive_count: 0,
      },
      target_resolution: {
        candidates: [],
        input: "",
        status: "not_requested",
        target_type: "",
        truncated: false,
      },
      transitive_impact: [],
    });

    expect(empty.empty).toBe(true);

    const contentOnly = normalizeChangeSurfaceInvestigation({
      code_surface: {
        changed_files: [{ relative_path: "server/routes/leads.ts", repo_id: "catalog-api" }],
        evidence_groups: [],
        matched_file_count: 1,
        symbol_count: 0,
        touched_symbols: [],
      },
      direct_impact: [],
      impact_summary: {
        direct_count: 0,
        total_count: 0,
        transitive_count: 0,
      },
      target_resolution: {
        candidates: [],
        input: "",
        status: "not_requested",
        target_type: "",
        truncated: false,
      },
      transitive_impact: [],
    });

    expect(contentOnly.empty).toBe(false);
  });

  it("keeps unresolved graph targets visible so the UI can explain the gap", () => {
    const unresolved = normalizeChangeSurfaceInvestigation({
      code_surface: {
        changed_files: [],
        evidence_groups: [],
        matched_file_count: 0,
        symbol_count: 0,
        touched_symbols: [],
      },
      direct_impact: [],
      impact_summary: {
        direct_count: 0,
        total_count: 0,
        transitive_count: 0,
      },
      recommended_next_calls: [
        {
          args: { repo_id: "catalog-api", topic: "catalog-api routes" },
          tool: "investigate_code_topic",
        },
      ],
      target_resolution: {
        candidates: [],
        input: "catalog-api",
        status: "no_match",
        target_type: "service",
        truncated: false,
      },
      transitive_impact: [],
    });

    expect(unresolved.empty).toBe(false);
    expect(unresolved.resolution.status).toBe("no_match");
    expect(unresolved.nextCalls[0]?.tool).toBe("investigate_code_topic");
  });
});

function changeSurfacePayload(): Record<string, unknown> {
  return {
    code_surface: {
      changed_files: [
        {
          relative_path: "server/routes/leads.ts",
          repo_id: "catalog-api",
        },
      ],
      coverage: {
        limit: 16,
        query_shape: "content_topic_and_changed_path_surface",
        returned_symbols: 1,
        truncated: false,
      },
      evidence_groups: [
        {
          entity_name: "postLead",
          entity_type: "Function",
          language: "typescript",
          matched_terms: ["lead", "queue"],
          relative_path: "server/routes/leads.ts",
          source_kind: "symbol",
        },
      ],
      matched_file_count: 1,
      source_backends: ["postgres_content_store"],
      symbol_count: 1,
      touched_symbols: [
        {
          entity_id: "entity:post-lead",
          entity_name: "postLead",
          entity_type: "Function",
          language: "typescript",
          relative_path: "server/routes/leads.ts",
          repo_id: "repository:r_catalog",
        },
      ],
      topic: "catalog-api deployment and lead flow",
    },
    coverage: {
      direct_count: 2,
      limit: 16,
      max_depth: 4,
      query_shape: "resolved_change_surface_traversal",
      transitive_count: 2,
      truncated: false,
    },
    direct_impact: [
      {
        depth: 1,
        id: "workload:sample-communicator",
        labels: ["Workload"],
        name: "sample-communicator",
        repo_id: "sample-communicator",
      },
      {
        depth: 1,
        id: "workload:sample-spam-fraud",
        labels: ["Workload"],
        name: "sample-spam-fraud",
        repo_id: "sample-spam-fraud",
      },
    ],
    impact_summary: {
      direct_count: 2,
      total_count: 5,
      transitive_count: 3,
    },
    recommended_next_calls: [
      {
        args: { target: "workload:catalog-api", limit: 16 },
        tool: "find_change_surface",
      },
    ],
    scope: {
      limit: 16,
      max_depth: 4,
      repo_id: "catalog-api",
      target: "catalog-api",
      target_type: "service",
      topic: "catalog-api deployment and lead flow",
    },
    source_backend: "hybrid_graph_and_content",
    target_resolution: {
      candidates: [],
      input: "catalog-api",
      selected: {
        id: "workload:catalog-api",
        labels: ["Workload"],
        name: "catalog-api",
      },
      status: "resolved",
      target_type: "service",
      truncated: false,
    },
    transitive_impact: [
      {
        depth: 2,
        id: "repo:terraform-stack-node10",
        labels: ["Repository"],
        name: "terraform-stack-node10",
        repo_id: "terraform-stack-node10",
      },
      {
        depth: 3,
        id: "resource:queue",
        labels: ["CloudResource"],
        name: "bm.leads.items queue",
      },
    ],
    truncated: false,
  };
}
