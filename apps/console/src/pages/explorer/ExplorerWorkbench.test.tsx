import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  fixtureClient,
  liveModel,
  renderExplorerAt,
  resolveBodies,
} from "./explorerWorkbenchTestSupport";
import type { EshuApiClient } from "../../api/client";
import { ExplorerPage } from "../ExplorerPage";

describe("Explorer workbench tabs (#12816)", () => {
  it("renders three tabs with the graph tab selected by default", async () => {
    const { client } = fixtureClient();
    renderExplorerAt("/explorer?q=checkout-service", client);

    const tabs = screen.getAllByRole("tab");
    expect(tabs.map((tab) => tab.textContent)).toEqual([
      "Graph Explorer",
      "Entity Matches",
      "Context & Relations",
    ]);
    expect(screen.getByRole("tab", { name: "Graph Explorer" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByRole("button", { name: "Radial" })).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Entity / symbol / service name…")).toBeInTheDocument();
    expect(await screen.findByRole("heading", { name: "Inspector" })).toBeInTheDocument();
  });

  it("issues no graph or context request while the Matches tab is active", async () => {
    const { calls, client } = fixtureClient();
    renderExplorerAt("/explorer?tab=matches&q=handleRequest", client);

    expect(await screen.findByTestId("explorer-matches-list")).toBeInTheDocument();
    expect(resolveBodies(calls)).toEqual([{ limit: 10, name: "handleRequest" }]);
    expect(calls.filter((call) => call.method === "GET")).toEqual([]);
    expect(calls.some((call) => call.path === "/api/v0/code/relationships")).toBe(false);
  });

  it("issues only the context read while the Context tab is active", async () => {
    const { calls, client } = fixtureClient();
    renderExplorerAt(
      "/explorer?tab=context&q=checkout-service&entity_id=workload%3Acheckout-service",
      client,
    );

    expect(await screen.findByTestId("explorer-context-list")).toBeInTheDocument();
    expect(calls).toEqual([
      { method: "GET", path: "/api/v0/entities/workload%3Acheckout-service/context" },
    ]);
  });

  it("pages matches two hops forward on Go's next_offset and back again", async () => {
    const { calls, client } = fixtureClient();
    renderExplorerAt("/explorer?tab=matches&q=handleRequest", client);
    const pager = await screen.findByLabelText("Entity matches pagination");
    expect(screen.getByTestId("explorer-matches-total")).toHaveTextContent(
      "Showing 1–10 · at least 11 matches (lower bound)",
    );

    fireEvent.click(within(pager).getByRole("button", { name: "Next" }));
    await screen.findByText(/Showing 11–20/);
    fireEvent.click(
      within(screen.getByLabelText("Entity matches pagination")).getByRole("button", {
        name: "Next",
      }),
    );
    await screen.findByText(/Showing 21–30/);
    fireEvent.click(
      within(screen.getByLabelText("Entity matches pagination")).getByRole("button", {
        name: "Previous",
      }),
    );
    await screen.findByText(/Showing 11–20/);

    expect(resolveBodies(calls)).toEqual([
      { limit: 10, name: "handleRequest" },
      { limit: 10, name: "handleRequest", offset: 10 },
      { limit: 10, name: "handleRequest", offset: 20 },
      { limit: 10, name: "handleRequest", offset: 10 },
    ]);
  });

  it("shows an exact total and no Next on the last page", async () => {
    const { client } = fixtureClient();
    renderExplorerAt("/explorer?tab=matches&q=handleRequest&offset=30", client);

    expect(await screen.findByTestId("explorer-matches-total")).toHaveTextContent(
      "Showing 31–34 · 34 matches (exact)",
    );
    const pager = screen.getByLabelText("Entity matches pagination");
    expect(within(pager).getByRole("button", { name: "Next" })).toBeDisabled();
    expect(within(pager).getByRole("button", { name: "Previous" })).toBeEnabled();
  });

  it("clears the previous page on a failed read and retries the same offset", async () => {
    const { calls, client } = fixtureClient({
      failOnce: (call) =>
        call.path === "/api/v0/entities/resolve" && (call.body as { offset?: number }).offset === 10
          ? new Error("request timed out")
          : null,
    });
    renderExplorerAt("/explorer?tab=matches&q=handleRequest", client);
    expect(await screen.findByText("demo-svc-01")).toBeInTheDocument();

    fireEvent.click(
      within(screen.getByLabelText("Entity matches pagination")).getByRole("button", {
        name: "Next",
      }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("request timed out");
    expect(screen.queryByText("demo-svc-01")).not.toBeInTheDocument();
    expect(screen.queryByTestId("explorer-matches-list")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("demo-svc-11")).toBeInTheDocument();
    expect(resolveBodies(calls).slice(-2)).toEqual([
      { limit: 10, name: "handleRequest", offset: 10 },
      { limit: 10, name: "handleRequest", offset: 10 },
    ]);
  });

  it("surfaces Go's name-first 400 message verbatim", async () => {
    const { client } = fixtureClient();
    renderExplorerAt("/explorer?tab=matches&q=ab", client);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "name-first lookup requires a name of at least 3 characters",
    );
  });

  it("opens a match's context and explores a content entity by its canonical id", async () => {
    const { calls, client } = fixtureClient();
    renderExplorerAt("/explorer?tab=matches&q=handleRequest", client);
    await screen.findByTestId("explorer-matches-list");

    fireEvent.click(screen.getAllByRole("button", { name: "Open context" })[1] as HTMLElement);
    expect(await screen.findByTestId("explorer-context-list")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Context & Relations" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(calls).toContainEqual({
      method: "GET",
      path: "/api/v0/entities/content-entity%3Ademo-handle-request-02/context",
    });

    fireEvent.click(screen.getByRole("tab", { name: "Entity Matches" }));
    await screen.findByTestId("explorer-matches-list");
    fireEvent.click(screen.getAllByRole("button", { name: "Explore graph" })[1] as HTMLElement);
    expect(await screen.findByTestId("explorer-graph-tab")).toBeInTheDocument();
    await waitFor(() =>
      expect(resolveBodies(calls)).toContainEqual({
        limit: 1,
        name: "content-entity:demo-handle-request-02",
      }),
    );
    expect(screen.getByPlaceholderText("Entity / symbol / service name…")).toHaveValue(
      "content-entity:demo-handle-request-02",
    );
    // The direct read must stay on this definition, not re-resolve the shared
    // name and land on the first handleRequest.
    await waitFor(() =>
      expect(calls).toContainEqual({
        body: { entity_id: "content-entity:demo-handle-request-02", max_depth: 1 },
        method: "POST",
        path: "/api/v0/code/relationships",
      }),
    );
  });

  it("moves between tabs with the arrow, Home, and End keys", async () => {
    const { client } = fixtureClient();
    renderExplorerAt("/explorer?q=checkout-service", client);

    const graphTab = screen.getByRole("tab", { name: "Graph Explorer" });
    fireEvent.keyDown(graphTab, { key: "ArrowRight" });
    const matchesTab = screen.getByRole("tab", { name: "Entity Matches" });
    expect(matchesTab).toHaveAttribute("aria-selected", "true");
    expect(matchesTab).toHaveFocus();
    await screen.findByTestId("explorer-matches-tab");

    fireEvent.keyDown(matchesTab, { key: "End" });
    expect(screen.getByRole("tab", { name: "Context & Relations" })).toHaveFocus();
    await screen.findByTestId("explorer-context-tab");
    fireEvent.keyDown(screen.getByRole("tab", { name: "Context & Relations" }), { key: "Home" });
    expect(screen.getByRole("tab", { name: "Graph Explorer" })).toHaveFocus();
    fireEvent.keyDown(screen.getByRole("tab", { name: "Graph Explorer" }), { key: "ArrowLeft" });
    expect(screen.getByRole("tab", { name: "Context & Relations" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("renders and switches tabs without a router", async () => {
    const { calls, client } = fixtureClient();
    render(<ExplorerPage client={client} model={liveModel} defaultQuery="checkout-service" />);

    expect(screen.getByRole("tab", { name: "Graph Explorer" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await waitFor(() =>
      expect(resolveBodies(calls)).toContainEqual({
        limit: 1,
        name: "checkout-service",
        type: "workload",
      }),
    );
    fireEvent.click(screen.getByRole("tab", { name: "Entity Matches" }));
    fireEvent.change(await screen.findByLabelText("Match name"), {
      target: { value: "handleRequest" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Find matches" }));
    expect(await screen.findByTestId("explorer-matches-list")).toBeInTheDocument();
  });

  it("retries a failed center on the same node id instead of re-resolving its label", async () => {
    const bodies: unknown[] = [];
    let failCenter = true;
    const client = {
      postJson: vi.fn(async () => ({
        entities: [
          { id: "workload:demo-api", name: "demo-api", labels: ["Workload"], type: "Workload" },
        ],
      })),
      post: vi.fn(async (_path: string, body: unknown) => {
        bodies.push(body);
        if ((body as { from?: string }).from === "repository:demo-repo" && failCenter) {
          failCenter = false;
          throw new Error("request timed out");
        }
        return {
          data: {
            from: "demo-api",
            evidence: {
              relationships: [
                {
                  entity_id: "repository:demo-repo",
                  entity_name: "demo-repo",
                  entity_labels: ["Repository"],
                  direction: "incoming",
                  relationship_type: "DEFINES",
                },
              ],
            },
          },
          error: null,
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;
    renderExplorerAt("/explorer?q=demo-api", client);

    fireEvent.click(await screen.findByText("demo-repo"));
    fireEvent.click(screen.getByRole("button", { name: "Center graph here →" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("request timed out");
    const resolvesBeforeRetry = vi.mocked(client.postJson).mock.calls.length;

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    expect(bodies.at(-1)).toEqual({ from: "repository:demo-repo", depth: 2 });
    expect(vi.mocked(client.postJson).mock.calls.length).toBe(resolvesBeforeRetry);
  });
});
