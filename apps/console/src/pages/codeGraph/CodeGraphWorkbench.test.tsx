import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import { CodeGraphCallChainTab } from "./CodeGraphCallChainTab";
import { CodeGraphFlowTab } from "./CodeGraphFlowTab";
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
    fireEvent.change(screen.getByRole("textbox", { name: "End function" }), {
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
          !path.includes("imports")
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
  });
});
