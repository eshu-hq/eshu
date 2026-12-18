import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import { CodeGraphCallChainTab } from "./CodeGraphCallChainTab";
import { CodeGraphDivergenceTab } from "./CodeGraphDivergenceTab";
import { CodeGraphFlowTab } from "./CodeGraphFlowTab";
import { CodeGraphHintsTab } from "./CodeGraphHintsTab";
import {
  validateCompare,
  validateDivergenceFindings,
  validateSemanticHints,
} from "./codeGraphTabState";
import type { EshuApiClient } from "../../api/client";
import { demoModel } from "../../console/demoModel";
import { CodeGraphPage } from "../CodeGraphPage";
import {
  clientWithCodeGraphInventory,
  codeGraphInventory,
  codeGraphRepository,
} from "../codeGraphTestFixtures";

function envelope(data: unknown) {
  return { data, error: null, truth: null };
}

function chainClient(): { readonly calls: unknown[]; readonly client: EshuApiClient } {
  const calls: unknown[] = [];
  const client = {
    post: async (path: string, body: unknown) => {
      calls.push({ body, path });
      const offset = Number((body as { offset?: number }).offset ?? 0);
      const limit = Number((body as { limit?: number }).limit ?? 5);
      const rows = Array.from({ length: 12 }, (_, i) => ({
        chain: [
          { id: "e-start", name: "handleCheckout" },
          { id: `e-step-${i + 1}`, name: `step${i + 1}` },
          { id: "e-end", name: "chargeCard" },
        ],
        depth: 2,
      }));
      const page = rows.slice(offset, offset + limit);
      return envelope({
        chains: page,
        count: page.length,
        limit,
        next_offset: offset + page.length < rows.length ? offset + page.length : null,
        offset,
        truncated: offset + page.length < rows.length,
      });
    },
  } as unknown as EshuApiClient;
  return { calls, client };
}

describe("CodeGraph workbench tabs", () => {
  it("paginates call chains two hops forward and back", async () => {
    const { client } = chainClient();
    render(
      <CodeGraphCallChainTab
        client={client}
        defaultStart="handleCheckout"
        repoId="repository:r1"
      />,
    );
    fireEvent.change(screen.getByRole("combobox", { name: "End function" }), {
      target: { value: "chargeCard" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Run call chain" }));
    expect(await screen.findByText(/step1/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/step6/)).toBeInTheDocument();
    expect(screen.queryByText(/step1 →/)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/step11/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText(/step6/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText(/step1/)).toBeInTheDocument();
  });

  it("shows Go validation without issuing a request", async () => {
    const { calls, client } = chainClient();
    render(<CodeGraphCallChainTab client={client} defaultStart="" repoId="repository:r1" />);
    fireEvent.click(screen.getByRole("button", { name: "Run call chain" }));
    expect(await screen.findByText("start or start_entity_id is required")).toBeInTheDocument();
    expect(calls).toHaveLength(0);
  });

  it("clears stale flow rows on a failed refetch and recovers on retry at the same offset", async () => {
    let failNextPage = true;
    const client = {
      post: async (_path: string, body: unknown) => {
        const offset = Number((body as { offset?: number }).offset ?? 0);
        if (offset > 0 && failNextPage) {
          return {
            data: null,
            error: { code: "unavailable", message: "flow backend exploded" },
            truth: null,
          };
        }
        const rows = Array.from({ length: 30 }, (_, i) => ({
          cfg: { blocks: [{}], edges: [{}] },
          fact_label: "exact_parser_fact",
          function_name: `flowFn${i + 1}`,
          function_uid: `uid:${i + 1}`,
          line_number: 10 + i,
          relative_path: `src/flow/fn${i + 1}.ts`,
        }));
        const page = rows.slice(offset, offset + 25);
        return envelope({
          bounds: {
            count: page.length,
            limit: 25,
            next_offset: offset + page.length < 30 ? offset + page.length : null,
            offset,
            truncated: offset + page.length < 30,
          },
          coverage: { reason: "matched", state: "exact" },
          functions: page,
          next_offset: offset + page.length < 30 ? offset + page.length : null,
          offset,
          query: { kind: "cfg_summary", repo_id: "repository:r1" },
        });
      },
    } as unknown as EshuApiClient;
    render(<CodeGraphFlowTab client={client} defaultSymbol="" repoId="repository:r1" />);
    fireEvent.click(screen.getByRole("button", { name: "Load flow" }));
    expect(await screen.findByText("flowFn1")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText(/flow backend exploded/)).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText("flowFn1")).not.toBeInTheDocument());

    failNextPage = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry flow" }));
    expect(await screen.findByText("flowFn26")).toBeInTheDocument();
    expect(screen.queryByText("flowFn1")).not.toBeInTheDocument();
  });

  it("keeps inactive tabs at zero workbench requests until their form runs", async () => {
    const base = clientWithCodeGraphInventory((repoId) =>
      Promise.resolve(codeGraphInventory(repoId, "alphaSymbol")),
    );
    const workbenchCalls: string[] = [];
    const client = {
      get: async (path: string) => {
        workbenchCalls.push(path);
        return envelope({ code_hints: [], count: 0, limit: 25, truncated: false });
      },
      post: async (path: string, body: unknown, options?: unknown) => {
        if (
          path.startsWith("/api/v0/code/") &&
          !path.includes("structure") &&
          !path.includes("relationships") &&
          !path.includes("imports") &&
          !path.includes("call-graph/metrics")
        ) {
          workbenchCalls.push(path);
          return envelope({
            callees: [],
            callers: [{ depth: 1, entity_id: "e1", file_path: "src/a.ts", name: "callerA" }],
            handler: { entity_id: "e0", name: "handlerA" },
            limit: 25,
            next_offset: null,
            offset: 0,
            route: { method: "GET", path: "/api/a" },
            status: "complete",
          });
        }
        return (base.post as (p: string, b: unknown, o?: unknown) => Promise<unknown>)(
          path,
          body,
          options,
        );
      },
    } as unknown as EshuApiClient;
    render(
      <MemoryRouter initialEntries={["/code-graph?repo_id=repository%3Ar1"]}>
        <CodeGraphPage
          client={client}
          model={{ ...demoModel, findings: [], source: "live" }}
          repositories={[codeGraphRepository("repository:r1", "service-one")]}
        />
      </MemoryRouter>,
    );
    expect(await screen.findByRole("tab", { name: "Route Callers" })).toBeInTheDocument();
    expect(workbenchCalls).toHaveLength(0);

    fireEvent.click(screen.getByRole("tab", { name: "Route Callers" }));
    expect(await screen.findByTestId("codegraph-route-callers")).toBeInTheDocument();
    expect(workbenchCalls).toHaveLength(0);

    fireEvent.change(screen.getByRole("textbox", { name: "Route path" }), {
      target: { value: "/api/a" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Trace route" }));
    expect(await screen.findByText("callerA")).toBeInTheDocument();
    expect(workbenchCalls).toEqual(["/api/v0/code/routes/callers"]);

    const routeTab = screen.getByRole("tab", { name: "Route Callers" });
    const panel = screen.getByRole("tabpanel");
    expect(routeTab).toHaveAttribute("id", "codegraph-tab-route-callers");
    expect(routeTab).toHaveAttribute("aria-controls", "codegraph-panel-route-callers");
    expect(panel).toHaveAttribute("id", "codegraph-panel-route-callers");
    expect(panel).toHaveAttribute("aria-labelledby", "codegraph-tab-route-callers");
  });

  it("investigates divergence rows with submitted repoId and includeTests, and retries report/findings independently", async () => {
    let failReport = true;
    let reportCalls = 0;
    let findingsCalls = 0;
    const investigateBodies: unknown[] = [];
    const client = {
      post: async (path: string, body: unknown) => {
        if (path === "/api/v0/code/divergence/report") {
          reportCalls += 1;
          if (failReport) {
            return {
              data: null,
              error: { code: "unavailable", message: "report backend down" },
              truth: null,
            };
          }
          return envelope({
            counts: { "parallel_implementation.exact": 1 },
            limit: 3,
            next_offset: null,
            offset: 0,
            repo_id: "repository:r1",
            suppressions: {},
            top: {},
            total: 1,
            truncated: { "parallel_implementation.exact": false },
          });
        }
        if (path === "/api/v0/code/divergence/findings") {
          findingsCalls += 1;
          return envelope({
            count: 1,
            findings: [
              {
                finding_id: "finding:1",
                fingerprint: "fp-submitted",
                kind: "parallel_implementation.exact",
                members: [{ entity_id: "e1", entity_name: "dupHelper", file_path: "src/a.ts" }],
                score: 90,
                total_members: 2,
              },
            ],
            kind: "",
            limit: 25,
            next_offset: null,
            offset: 0,
            repo_id: "repository:r1",
            suppressions: {},
            truncated: false,
          });
        }
        investigateBodies.push(body);
        return envelope({
          finding: {
            finding_id: "finding:1",
            fingerprint: "fp-submitted",
            kind: "parallel_implementation.exact",
            members: [{ entity_id: "e1", entity_name: "dupHelper", file_path: "src/a.ts" }],
            score: 90,
            total_members: 2,
          },
          next_steps: [],
          repo_id: "repository:r1",
          truncated: false,
        });
      },
    } as unknown as EshuApiClient;

    const { rerender } = render(<CodeGraphDivergenceTab client={client} repoId="repository:r1" />);
    fireEvent.click(screen.getByRole("button", { name: "Load findings" }));
    expect(await screen.findByText("dupHelper")).toBeInTheDocument();
    expect(await screen.findByText(/report backend down/)).toBeInTheDocument();
    expect(reportCalls).toBe(1);
    expect(findingsCalls).toBe(1);

    // Retrying report must NOT refetch findings.
    failReport = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry divergence" }));
    expect(await screen.findByText("total 1")).toBeInTheDocument();
    expect(reportCalls).toBe(2);
    expect(findingsCalls).toBe(1);

    // Switch repoId prop and toggle Include tests WITHOUT re-applying.
    rerender(<CodeGraphDivergenceTab client={client} repoId="repository:r2" />);
    fireEvent.click(screen.getByRole("checkbox", { name: "Include tests" }));
    fireEvent.click(screen.getByRole("button", { name: "dupHelper" }));
    expect(await screen.findByTestId("codegraph-divergence-investigation")).toBeInTheDocument();
    expect(investigateBodies).toEqual([
      {
        fingerprint: "fp-submitted",
        include_tests: false,
        kind: "exact",
        repo_id: "repository:r1",
      },
    ]);
  });

  it("syncs async prop prefills when untouched and enforces Go-exact client limit validation", () => {
    const { rerender: rerenderChain } = render(
      <CodeGraphCallChainTab defaultStart="" repoId="repository:r1" />,
    );
    expect(screen.getByRole("combobox", { name: "Start function" })).toHaveValue("");
    rerenderChain(<CodeGraphCallChainTab defaultStart="handleCheckout" repoId="repository:r1" />);
    expect(screen.getByRole("combobox", { name: "Start function" })).toHaveValue("handleCheckout");
    expect(screen.getByRole("combobox", { name: "Compare start" })).toHaveValue("handleCheckout");

    const { rerender: rerenderFlow } = render(
      <CodeGraphFlowTab defaultSymbol="" repoId="repository:r1" />,
    );
    rerenderFlow(<CodeGraphFlowTab defaultSymbol="chargeCard" repoId="repository:r1" />);
    expect(screen.getByRole("textbox", { name: "Flow symbol" })).toHaveValue("chargeCard");

    const { rerender: rerenderHints } = render(<CodeGraphHintsTab entityId="" repoId="" />);
    rerenderHints(<CodeGraphHintsTab entityId="content-entity:e1" repoId="repository:r1" />);
    expect(screen.getByRole("textbox", { name: "Hint repository" })).toHaveValue("repository:r1");
    expect(screen.getByRole("textbox", { name: "Hint entity ID" })).toHaveValue(
      "content-entity:e1",
    );

    expect(validateSemanticHints({ cursor: "", hasFilter: true, limit: Number.NaN })).toBe(
      "limit must be an integer between 1 and 200",
    );
    expect(validateCompare({ limit: 0, offset: 0, repoId: "repository:r1" })).toBe(
      "limit must be >= 1",
    );
    expect(validateCompare({ limit: -1, offset: 0, repoId: "repository:r1" })).toBe(
      "limit must be >= 1",
    );
    expect(validateCompare({ limit: 21, offset: 0, repoId: "repository:r1" })).toBe(
      "limit must be between 1 and 20",
    );
    expect(
      validateDivergenceFindings({ kind: "", limit: 0, offset: 0, repoId: "repository:r1" }),
    ).toBe("limit must be >= 1");
  });

  it("hides cross-repo pickers until Cross-repo is checked and omits raw endpoint subtitles", () => {
    const { container } = render(
      <CodeGraphCallChainTab
        defaultStart="handleCheckout"
        repoId="repository:r1"
        repositories={[codeGraphRepository("repository:r1", "payments-api")]}
        symbols={[
          {
            detail: "src/checkout.ts",
            entity: "payments-api",
            entityId: "content-entity:e1",
            filePath: "src/checkout.ts",
            id: "content-entity:e1",
            repoId: "repository:r1",
            title: "handleCheckout",
            truth: "exact",
            type: "Code symbol",
          },
        ]}
      />,
    );
    expect(container.textContent).not.toMatch(/POST \/api\/v0\/code\//);
    expect(screen.queryByRole("combobox", { name: "Start repository" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("checkbox", { name: "Cross-repo" }));
    expect(screen.getByRole("combobox", { name: "Start repository" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "End repository" })).toBeInTheDocument();
  });

  it("renders a Retry repositories alert when repository catalog loading fails", () => {
    const retry = vi.fn();
    render(
      <MemoryRouter initialEntries={["/code-graph"]}>
        <CodeGraphPage
          model={demoModel}
          repositories={[]}
          repositoryCatalog={{
            error: "request timed out",
            kind: "unavailable",
            repositories: [],
            retry,
          }}
        />
      </MemoryRouter>,
    );
    expect(screen.getByText(/Repository catalog could not be loaded/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry repositories" }));
    expect(retry).toHaveBeenCalledTimes(1);
  });

  it("auto-selects the top hub function instead of a zero-edge variable and allows clicking hubs to center", async () => {
    const storyTargets: string[] = [];
    const client = {
      post: async (path: string, body: unknown) => {
        if (path === "/api/v0/code/structure/inventory") {
          return envelope({
            results: [
              {
                entity_id: "content-entity:r1:api",
                entity_name: "api",
                entity_type: "Variable",
                file_path: "src/api.ts",
                repo_id: "repository:r1",
              },
              {
                entity_id: "content-entity:r1:handleRequest",
                entity_name: "handleRequest",
                entity_type: "Function",
                file_path: "src/handler.ts",
                repo_id: "repository:r1",
              },
            ],
            truncated: false,
          });
        }
        if (path === "/api/v0/code/call-graph/metrics") {
          return envelope({
            functions: [
              {
                file_path: "src/handler.ts",
                function_id: "content-entity:r1:handleRequest",
                function_name: "handleRequest",
                incoming_calls: 8,
                outgoing_calls: 6,
                repo_id: "repository:r1",
                total_degree: 14,
              },
              {
                file_path: "src/search.ts",
                function_id: "content-entity:r1:searchCatalog",
                function_name: "searchCatalog",
                incoming_calls: 5,
                outgoing_calls: 4,
                repo_id: "repository:r1",
                total_degree: 9,
              },
            ],
          });
        }
        if (path === "/api/v0/code/relationships/story") {
          const entityId = String((body as { readonly entity_id?: string }).entity_id);
          storyTargets.push(entityId);
          return envelope({
            entity_id: entityId,
            labels: ["Function"],
            name: entityId.split(":").pop(),
            relationships: [
              {
                direction: "outgoing",
                target_id: "content-entity:r1:searchCatalog",
                target_name: "searchCatalog",
                type: "CALLS",
              },
            ],
            scope: { repo_id: "repository:r1" },
            target_resolution: {
              entity_id: entityId,
              repo_id: "repository:r1",
              status: "resolved",
            },
          });
        }
        if (path === "/api/v0/code/imports/investigate") {
          return envelope({ cycles: [], truncated: false });
        }
        return envelope({});
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/code-graph?repo_id=repository%3Ar1"]}>
        <CodeGraphPage
          client={client}
          model={{ ...demoModel, findings: [], source: "live" }}
          repositories={[codeGraphRepository("repository:r1", "api-service")]}
        />
      </MemoryRouter>,
    );

    const hubList = await screen.findByTestId("codegraph-hub-functions");
    expect(hubList).toHaveTextContent("handleRequest");
    expect(hubList).toHaveTextContent("14 calls");
    await waitFor(() => {
      expect(storyTargets).toContain("content-entity:r1:handleRequest");
    });
    expect(storyTargets).not.toContain("content-entity:r1:api");

    fireEvent.click(within(hubList).getByRole("button", { name: /searchCatalog/i }));
    await waitFor(() => {
      expect(storyTargets).toContain("content-entity:r1:searchCatalog");
    });
  });

  it("shows human-readable scope in Semantic Code Hints and tucks raw IDs under Advanced scope overrides", () => {
    render(
      <CodeGraphHintsTab
        entityId="content-entity:e1"
        repoId="repository:r1"
        repoName="api-service"
        symbolName="handleRequest"
      />,
    );
    expect(screen.getByText("Scope: api-service · handleRequest")).toBeInTheDocument();
    expect(screen.getByText("Advanced scope overrides")).toBeInTheDocument();
  });

  it("falls back to function-scoped structural inventory when call-graph metrics are unavailable and generic inventory has only variables", async () => {
    const storyTargets: string[] = [];
    const client = {
      post: async (path: string, body: unknown) => {
        if (path === "/api/v0/code/call-graph/metrics") {
          throw new Error("503 unavailable");
        }
        if (path === "/api/v0/code/structure/inventory") {
          const entityKind = (body as { readonly entity_kind?: string }).entity_kind;
          if (entityKind === "function") {
            return envelope({
              results: [
                {
                  entity_id: "content-entity:r1:routeHandler",
                  entity_name: "routeHandler",
                  entity_type: "Function",
                  file_path: "src/routes.ts",
                  repo_id: "repository:r1",
                },
              ],
              truncated: false,
            });
          }
          return envelope({
            results: [
              {
                entity_id: "content-entity:r1:api",
                entity_name: "api",
                entity_type: "Variable",
                file_path: "src/api.ts",
                repo_id: "repository:r1",
              },
            ],
            truncated: true,
          });
        }
        if (path === "/api/v0/code/relationships/story") {
          const entityId = String((body as { readonly entity_id?: string }).entity_id);
          storyTargets.push(entityId);
          return envelope({
            entity_id: entityId,
            labels: ["Function"],
            name: entityId.split(":").pop(),
            relationships: [],
            scope: { repo_id: "repository:r1" },
            target_resolution: {
              entity_id: entityId,
              repo_id: "repository:r1",
              status: "resolved",
            },
          });
        }
        if (path === "/api/v0/code/imports/investigate") {
          return envelope({ cycles: [], truncated: false });
        }
        return envelope({});
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/code-graph?repo_id=repository%3Ar1"]}>
        <CodeGraphPage
          client={client}
          model={{ ...demoModel, findings: [], source: "live" }}
          repositories={[codeGraphRepository("repository:r1", "api-service")]}
        />
      </MemoryRouter>,
    );

    await waitFor(() => {
      expect(storyTargets).toContain("content-entity:r1:routeHandler");
    });
    expect(storyTargets).not.toContain("content-entity:r1:api");
  });
});
