import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";

import { CodeGraphHintsTab } from "./CodeGraphHintsTab";
import type { EshuApiClient } from "../../api/client";
import { demoModel } from "../../console/demoModel";
import { CodeGraphPage } from "../CodeGraphPage";
import { codeGraphRepository } from "../codeGraphTestFixtures";
import { pickDefaultCodeGraphRepository } from "../useCodeGraphSelection";

function envelope(data: unknown) {
  return { data, error: null, truth: null };
}

describe("CodeGraph hub-function selection, interactive centering, and hints scope", () => {
  it("auto-selects the top hub function, allows clicking hubs or neighbor nodes to center, and hides Center graph here on selected/dead nodes", async () => {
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
                target_id: "content-entity:r1:helperLeaf",
                target_name: "helperLeaf",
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
          model={{
            ...demoModel,
            findings: [
              {
                classification: "unused",
                detail: "src/dead.ts",
                entity: "api-service",
                entityId: "content-entity:r1:deadHelper",
                filePath: "src/dead.ts",
                id: "dead-1",
                repoId: "repository:r1",
                title: "Unreferenced symbol deadHelper",
                truth: "derived",
                type: "Dead code",
              },
            ],
            source: "live",
          }}
          repositories={[codeGraphRepository("repository:r1", "api-service")]}
        />
      </MemoryRouter>,
    );

    const hubList = await screen.findByTestId("codegraph-hub-functions");
    expect(
      within(hubList).getByRole("button", { name: /handleRequest 14 calls/i }),
    ).toBeInTheDocument();
    expect(hubList).toHaveTextContent("handleRequest");
    expect(hubList).toHaveTextContent("14 calls");
    await waitFor(() => {
      expect(storyTargets).toContain("content-entity:r1:handleRequest");
    });
    expect(storyTargets).not.toContain("content-entity:r1:api");

    // Selected root node must NOT render "Center graph here".
    expect(screen.queryByRole("button", { name: "Center graph here" })).not.toBeInTheDocument();

    // Dead sibling node must NOT render "Center graph here".
    const deadSiblingBtn = await screen.findByRole("button", { name: /deadHelper —/i });
    fireEvent.click(deadSiblingBtn);
    expect(screen.queryByRole("button", { name: "Center graph here" })).not.toBeInTheDocument();

    // Clicking a non-selected neighbor node shows "Center graph here" and clicking it centers the graph.
    const neighborBtn = await screen.findByRole("button", { name: /helperLeaf —/i });
    fireEvent.click(neighborBtn);
    const centerBtn = await screen.findByRole("button", { name: "Center graph here" });
    fireEvent.click(centerBtn);
    await waitFor(() => {
      expect(storyTargets).toContain("content-entity:r1:helperLeaf");
    });

    // Clicking a hub function in the list centers directly on it.
    fireEvent.click(within(hubList).getByRole("button", { name: /searchCatalog/i }));
    await waitFor(() => {
      expect(storyTargets).toContain("content-entity:r1:searchCatalog");
    });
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

  it("updates the Semantic Code Hints scope badge when an override is entered under Advanced scope overrides", () => {
    render(
      <CodeGraphHintsTab
        entityId="content-entity:e1"
        repoId="repository:r1"
        repoName="api-service"
        symbolName="handleRequest"
      />,
    );
    expect(screen.getByText("Scope: api-service · handleRequest")).toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: "Hint repository" }), {
      target: { value: "repository:custom" },
    });
    expect(
      screen.getByText("Scope: Custom override (repository:custom · content-entity:e1)"),
    ).toBeInTheDocument();
  });

  it("prefers a reported service repository over alphabetical non-service repos and marks unavailable dead code with em-dash", async () => {
    const testRepo = {
      ...codeGraphRepository("repository:r_test", "Alpha-Playwright"),
      role: "repository" as const,
      roleReported: true,
      workloadCount: 0,
    };
    const serviceNoWorkloads = {
      ...codeGraphRepository("repository:r_svc0", "alpha-service"),
      role: "service" as const,
      roleReported: true,
      workloadCount: 0,
    };
    const serviceRepo = {
      ...codeGraphRepository("repository:r_svc", "payments-api"),
      role: "service" as const,
      roleReported: true,
      workloadCount: 2,
    };
    const libraryRepo = {
      ...codeGraphRepository("repository:r_lib", "shared-sdk"),
      role: "library" as const,
      roleReported: true,
      workloadCount: 0,
    };
    expect(pickDefaultCodeGraphRepository([testRepo, serviceRepo])?.id).toBe("repository:r_svc");
    expect(pickDefaultCodeGraphRepository([serviceNoWorkloads, serviceRepo])?.id).toBe(
      "repository:r_svc",
    );
    expect(pickDefaultCodeGraphRepository([testRepo, libraryRepo])?.id).toBe("repository:r_lib");
    expect(
      pickDefaultCodeGraphRepository([
        codeGraphRepository("repository:r1", "alpha-repo"),
        codeGraphRepository("repository:r2", "beta-repo"),
      ])?.id,
    ).toBe("repository:r1");

    const client = {
      post: async (path: string) => {
        if (path === "/api/v0/code/structure/inventory") {
          return envelope({
            results: [
              {
                entity_id: "content-entity:r_svc:handleOrder",
                entity_name: "handleOrder",
                entity_type: "Function",
                file_path: "src/orders.ts",
                language: "typescript",
                repo_id: "repository:r_svc",
                repo_name: "payments-api",
              },
            ],
            truncated: false,
          });
        }
        if (path === "/api/v0/code/call-graph/metrics") {
          return envelope({ metrics: [] });
        }
        if (path === "/api/v0/code/relationships/story") {
          return envelope({
            edges: [],
            missing_edge_reason: "no_relationships_found",
            target_resolution: {
              entity_id: "content-entity:r_svc:handleOrder",
              repo_id: "repository:r_svc",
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
      <MemoryRouter initialEntries={["/code-graph"]}>
        <CodeGraphPage
          client={client}
          model={{
            ...demoModel,
            findings: [],
            provenance: { ...demoModel.provenance, findings: "unavailable" },
            source: "live",
          }}
          repositories={[testRepo, serviceRepo]}
        />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Dead in this repo · —")).toBeInTheDocument();
    expect(
      screen.getByText("Dead-code scan unavailable from the current API backend."),
    ).toBeInTheDocument();
    expect(screen.queryByText("No dead code in this repository.")).not.toBeInTheDocument();
    expect(screen.getByText("Dead symbols").closest(".stat-tile")).toHaveTextContent("—");
    expect(screen.getByText("Dead symbols").closest(".stat-tile")).toHaveTextContent(
      "API not available",
    );
    expect(screen.getByText("Dead candidates").closest(".kv")).toHaveTextContent("—");
    expect(screen.getByText("Selected repo").closest(".kv")).toHaveTextContent("—");
    expect(screen.getByRole("combobox", { name: "Repository" })).toHaveValue("repository:r_svc");
  });

  it.each([
    {
      deadCount: "0",
      deadTileSub: "none in repo",
      findings: [] as typeof demoModel.findings,
      heading: "Dead in this repo · 0",
      message: "No dead code in this repository.",
      provenance: "empty" as const,
      selectedCount: "0",
    },
    {
      deadCount: "—",
      deadTileSub: "loading",
      findings: [] as typeof demoModel.findings,
      heading: "Dead in this repo · —",
      message: "Loading dead-code candidates…",
      provenance: "loading" as const,
      selectedCount: "—",
    },
    {
      deadCount: "1",
      deadTileSub: "orphaned",
      findings: [
        {
          classification: "unused",
          detail: "src/orders.ts",
          entity: "payments-api",
          entityId: "content-entity:r_svc:staleHelper",
          filePath: "src/orders.ts",
          id: "dead-live-1",
          repoId: "repository:r_svc",
          title: "Unreferenced symbol staleHelper",
          truth: "derived" as const,
          type: "Dead code",
        },
      ],
      heading: "Dead in this repo · 1",
      message: "staleHelper",
      provenance: "live" as const,
      selectedCount: "1",
    },
  ])(
    "renders honest dead-code rail state for $provenance provenance",
    async ({ deadCount, deadTileSub, findings, heading, message, provenance, selectedCount }) => {
      const client = {
        post: async (path: string) => {
          if (path === "/api/v0/code/structure/inventory") {
            return envelope({
              results: [
                {
                  entity_id: "content-entity:r_svc:handleOrder",
                  entity_name: "handleOrder",
                  entity_type: "Function",
                  file_path: "src/orders.ts",
                  language: "typescript",
                  repo_id: "repository:r_svc",
                  repo_name: "payments-api",
                },
              ],
              truncated: false,
            });
          }
          if (path === "/api/v0/code/call-graph/metrics") return envelope({ metrics: [] });
          if (path === "/api/v0/code/relationships/story") {
            return envelope({
              edges: [],
              missing_edge_reason: "no_relationships_found",
              target_resolution: {
                entity_id: "content-entity:r_svc:handleOrder",
                repo_id: "repository:r_svc",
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
        <MemoryRouter initialEntries={["/code-graph?repo_id=repository%3Ar_svc"]}>
          <CodeGraphPage
            client={client}
            model={{
              ...demoModel,
              findings,
              provenance: { ...demoModel.provenance, findings: provenance },
              source: "live",
            }}
            repositories={[codeGraphRepository("repository:r_svc", "payments-api")]}
          />
        </MemoryRouter>,
      );

      expect(await screen.findByText(heading)).toBeInTheDocument();
      expect(screen.getByText(message)).toBeInTheDocument();
      const deadTile = screen.getByText("Dead symbols").closest(".stat-tile");
      expect(deadTile).toHaveTextContent(selectedCount);
      expect(deadTile).toHaveTextContent(deadTileSub);
      expect(screen.getByText("Dead candidates").closest(".kv")).toHaveTextContent(deadCount);
      expect(screen.getByText("Selected repo").closest(".kv")).toHaveTextContent(selectedCount);
    },
  );
});
