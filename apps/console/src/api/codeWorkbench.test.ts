import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  loadCallChain,
  loadCodeFlow,
  loadComparePaths,
  loadDivergenceFindings,
  loadDivergenceReport,
  loadRouteCallers,
  loadSemanticCodeHints,
} from "./codeWorkbench";

function envelope(data: unknown) {
  return { data, error: null, truth: null };
}

describe("codeWorkbench loaders", () => {
  it("loads call chains with clamped pagination and forwards the abort signal", async () => {
    const post = vi.fn(async () =>
      envelope({
        chains: [
          {
            chain: [
              { id: "e1", name: "alpha" },
              { id: "e2", name: "beta" },
            ],
            depth: 1,
          },
        ],
        count: 1,
        end: "beta",
        limit: 5,
        next_offset: 1,
        offset: 0,
        repo_id: "repository:r1",
        start: "alpha",
        truncated: true,
      }),
    );
    const client = { post } as unknown as EshuApiClient;
    const signal = new AbortController().signal;
    const page = await loadCallChain(
      client,
      { end: "beta", limit: 500, offset: 0, repoId: "repository:r1", start: "alpha" },
      { signal },
    );
    expect(page.chains[0]?.chain.map((node) => node.name)).toEqual(["alpha", "beta"]);
    expect(page.page.nextOffset).toBe(1);
    expect(post).toHaveBeenCalledWith(
      "/api/v0/code/call-chain",
      expect.objectContaining({ limit: 50, offset: 0, repo_id: "repository:r1", start: "alpha" }),
      { signal },
    );
  });

  it("loads compare paths with matching limit and max_paths", async () => {
    const post = vi.fn(async () =>
      envelope({
        limit: 5,
        next_offset: null,
        offset: 0,
        paths: [{ confidence: 0.9, depth: 2, nodes: [{ id: "e1", name: "alpha" }] }],
        repo_id: "repository:r1",
        truncated: false,
        visited: 7,
      }),
    );
    const client = { post } as unknown as EshuApiClient;
    const page = await loadComparePaths(client, {
      end: "beta",
      limit: 5,
      repoId: "repository:r1",
      start: "alpha",
    });
    expect(page.visited).toBe(7);
    expect(post).toHaveBeenCalledWith(
      "/api/v0/code/call-chain/compare",
      expect.objectContaining({ limit: 5, max_paths: 5, repo_id: "repository:r1" }),
    );
  });

  it("loads route callers and divergence findings with default limit 25", async () => {
    const post = vi.fn(async (path: string) => {
      if (path === "/api/v0/code/routes/callers") {
        return envelope({
          callees: [],
          callers: [{ depth: 1, entity_id: "e1", file_path: "src/a.ts", name: "callerA" }],
          handler: { entity_id: "e0", name: "handlerA" },
          limit: 25,
          next_offset: null,
          offset: 0,
          partial: false,
          route: { framework: "express", method: "GET", path: "/api/a" },
          status: "complete",
          truncated: false,
        });
      }
      return envelope({
        findings: [
          {
            finding_id: "finding:1",
            fingerprint: "fp-1",
            kind: "parallel_implementation.exact",
            members: [{ entity_id: "e1", entity_name: "dupA", file_path: "src/a.ts" }],
            score: 80,
            total_members: 1,
          },
        ],
        kind: "",
        limit: 25,
        next_offset: 25,
        offset: 0,
        repo_id: "repository:r1",
        suppressions: {},
        truncated: true,
      });
    });
    const client = { post } as unknown as EshuApiClient;
    const route = await loadRouteCallers(client, { path: "/api/a", repoId: "repository:r1" });
    expect(route.handler?.name).toBe("handlerA");
    expect(route.callers[0]?.name).toBe("callerA");
    const findings = await loadDivergenceFindings(client, { repoId: "repository:r1" });
    expect(findings.findings[0]?.fingerprint).toBe("fp-1");
    expect(findings.page.nextOffset).toBe(25);
    expect(post).toHaveBeenCalledWith(
      "/api/v0/code/routes/callers",
      expect.objectContaining({ limit: 25, path: "/api/a" }),
    );
  });

  it("loads each code-flow family from its own endpoint and key", async () => {
    const post = vi.fn(async (path: string) => {
      const base = {
        bounds: { count: 1, limit: 25, next_offset: null, offset: 0, truncated: false },
        coverage: { reason: "matched", state: "exact" },
        next_offset: null,
        offset: 0,
        query: { kind: "cfg_summary", repo_id: "repository:r1" },
      };
      if (path.endsWith("taint-path")) {
        return envelope({
          ...base,
          paths: [
            {
              fact_label: "derived_reducer_evidence",
              function_name: "flowFn",
              relative_path: "src/flow.ts",
              sink_kind: "sql_query",
              sink_line: 9,
              source_kind: "http_param",
              source_line: 3,
            },
          ],
        });
      }
      return envelope({
        ...base,
        functions: [
          {
            cfg: { blocks: [{}], edges: [{}] },
            fact_label: "exact_parser_fact",
            function_name: "flowFn",
            function_uid: "uid:1",
            line_number: 3,
            relative_path: "src/flow.ts",
          },
        ],
      });
    });
    const client = { post } as unknown as EshuApiClient;
    const cfg = await loadCodeFlow(client, "cfg-summary", { repoId: "repository:r1" });
    expect(cfg.rows[0]?.functionName).toBe("flowFn");
    const taint = await loadCodeFlow(client, "taint-path", { repoId: "repository:r1" });
    expect(taint.rows[0]?.summary).toContain("http_param");
  });

  it("loads semantic hints from flattened Go public rows and ignores nested payload wrappers", async () => {
    const get = vi.fn(async () =>
      envelope({
        code_hints: [
          {
            fact_id: "fact:1",
            fact_kind: "semantic_code_hint",
            generation_id: "gen:1",
            hint_id: "hint:1",
            hint_text: "Cache this helper.",
            hint_type: "performance",
            observed_at: "2026-01-01T00:00:00Z",
            relationship_kind: "calls",
            scope_id: "repository:r1",
            subject: { entity_id: "content-entity:e1", entity_kind: "Function" },
            truth_basis: "semantic_evidence",
          },
        ],
        count: 1,
        limit: 25,
        next_cursor: "25",
        truncated: true,
      }),
    );
    const client = { get } as unknown as EshuApiClient;
    const page = await loadSemanticCodeHints(client, {
      cursor: "0",
      limit: 25,
      repo: "repository:r1",
    });
    expect(page.hints[0]).toMatchObject({
      factId: "fact:1",
      hintText: "Cache this helper.",
      hintType: "performance",
      relationshipKind: "calls",
      target: "content-entity:e1",
    });
    expect(page.nextCursor).toBe("25");
    expect(get).toHaveBeenCalledWith(
      expect.stringContaining("/api/v0/semantic/code-hints?limit=25&repo=repository%3Ar1"),
    );

    const bogusPayloadClient = {
      get: vi.fn(async () =>
        envelope({
          code_hints: [
            {
              fact_id: "fact:bogus",
              payload: {
                hint_text: "Nested text must not satisfy live contract.",
                hint_type: "performance",
                relationship_kind: "calls",
                subject: { entity_id: "content-entity:bogus" },
              },
            },
          ],
          count: 1,
          limit: 25,
          truncated: false,
        }),
      ),
    } as unknown as EshuApiClient;
    const bogusPage = await loadSemanticCodeHints(bogusPayloadClient, { repo: "repository:r1" });
    expect(bogusPage.hints[0]).toMatchObject({
      factId: "fact:bogus",
      hintText: "",
      hintType: "",
      relationshipKind: "",
      target: "",
    });

    const failing = {
      get: vi.fn(async () => ({
        data: null,
        error: { code: "invalid_argument", message: "limit must be an integer between 1 and 200" },
        truth: null,
      })),
    } as unknown as EshuApiClient;
    await expect(loadSemanticCodeHints(failing, { repo: "repository:r1" })).rejects.toThrow(
      "limit must be an integer between 1 and 200",
    );
  });

  it("uses Go defaults for zero limits and inspects per-kind truncated map on divergence report", async () => {
    const calls: { readonly body: unknown; readonly path: string }[] = [];
    const post = vi.fn(async (path: string, body: unknown) => {
      calls.push({ body, path });
      if (path === "/api/v0/code/divergence/report") {
        const isFirst = calls.filter((c) => c.path === path).length === 1;
        return envelope({
          counts: { "parallel_implementation.exact": 6 },
          limit: 3,
          next_offset: isFirst ? 3 : null,
          offset: 0,
          repo_id: "repository:r1",
          suppressions: {},
          top: {},
          total: 6,
          truncated: {
            "parallel_implementation.exact": isFirst,
            "parallel_implementation.renamed": false,
          },
        });
      }
      return envelope({
        bounds: { count: 0, limit: 25, next_offset: null, offset: 0, truncated: false },
        callees: [],
        callers: [],
        chains: [],
        count: 0,
        coverage: { reason: "matched", state: "exact" },
        functions: [],
        limit: 25,
        next_offset: null,
        offset: 0,
        route: { method: "GET", path: "/api/a" },
        status: "complete",
        truncated: false,
      });
    });
    const client = { post } as unknown as EshuApiClient;
    await loadCallChain(client, { end: "b", limit: 0, repoId: "repository:r1", start: "a" });
    await loadRouteCallers(client, { limit: 0, path: "/api/a", repoId: "repository:r1" });
    await loadCodeFlow(client, "cfg-summary", { limit: 0, repoId: "repository:r1" });
    expect(calls[0]?.body).toMatchObject({ limit: 5 });
    expect(calls[1]?.body).toMatchObject({ limit: 25 });
    expect(calls[2]?.body).toMatchObject({ limit: 25 });

    const truncatedReport = await loadDivergenceReport(client, { repoId: "repository:r1" });
    expect(truncatedReport.page.truncated).toBe(true);
    expect(truncatedReport.truncatedByKind["parallel_implementation.exact"]).toBe(true);
    const completeReport = await loadDivergenceReport(client, { repoId: "repository:r1" });
    expect(completeReport.page.truncated).toBe(false);
  });
});
