// Workbench proofs for /nodes (#12818): lazy tabs, zero requests until a node
// is selected, the context inspector's provenance and truncation disclosure,
// not-found recovery, and keyboard tab navigation.
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "../api/client";
import { DEMO_BUSY_NODE_ID } from "../api/demoNodesWorkbench";
import { renderNodes, rowNames } from "../test/nodesPageHarness";
import { nodesWorkbenchClient } from "../test/nodesWorkbenchClient";

const BUSY = encodeURIComponent(DEMO_BUSY_NODE_ID);

describe("Nodes workbench lazy tabs", () => {
  it("issues zero entity-context requests until a node is selected", async () => {
    const fake = nodesWorkbenchClient();
    const { container } = renderNodes(fake.client, "/nodes?kind=services");
    await waitFor(() => expect(rowNames(container).length).toBeGreaterThan(0));
    expect(fake.contextCalls()).toEqual([]);
    expect(screen.queryByLabelText("Node context")).not.toBeInTheDocument();
  });

  it("makes zero requests of any kind on the context tab with no selection", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, "/nodes?tab=context");
    expect(await screen.findByTestId("nodes-context-tab")).toBeInTheDocument();
    expect(screen.getByText(/to load its live context and provenance/)).toBeInTheDocument();
    // Let any stray effect or lazy chunk settle before asserting silence.
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(fake.calls).toEqual([]);
    expect(screen.queryByTestId("nodes-inventory-tab")).not.toBeInTheDocument();
  });

  it("does not read the inventory while the context tab is active", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, `/nodes?tab=context&entity=${BUSY}`);
    expect(await screen.findByLabelText("Node context")).toBeInTheDocument();
    await screen.findByText(/Showing 50 of 63 relationships/);
    expect(fake.inventoryCalls()).toEqual([]);
    expect(fake.contextCalls()).toEqual([`/api/v0/entities/${BUSY}/context`]);
  });

  it("opens the inspector when a row is selected and reads context exactly once", async () => {
    const fake = nodesWorkbenchClient();
    const { container } = renderNodes(fake.client, "/nodes?kind=services");
    await waitFor(() => expect(rowNames(container)).toContain("payments-api"));

    fireEvent.click(screen.getByRole("button", { name: "payments-api" }));

    const region = await screen.findByLabelText("Node context");
    await within(region).findByRole("heading", { name: "payments-api" });
    expect(fake.contextCalls()).toEqual(["/api/v0/entities/workload%3Apayments-api/context"]);
    expect(screen.getByTestId("location")).toHaveTextContent("entity=workload%3Apayments-api");
    expect(screen.getByRole("button", { name: "payments-api" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    const link = within(region).getByRole("link", { name: "Open in Graph Explorer" });
    expect(link).toHaveAttribute("href", "/explorer?q=payments-api");

    fireEvent.click(
      within(
        screen.getByRole("heading", { name: "Entity context" }).closest(".panel") as HTMLElement,
      ).getByRole("button", { name: "Close" }),
    );
    await waitFor(() => expect(screen.queryByLabelText("Node context")).not.toBeInTheDocument());
    expect(screen.getByTestId("location")).not.toHaveTextContent("entity=");
  });

  it("carries the selection from the inventory tab into the context tab", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, `/nodes?kind=services&entity=${BUSY}`);
    await screen.findByText(/Showing 50 of 63 relationships/);
    fireEvent.click(screen.getByRole("tab", { name: "Entity Context & Provenance" }));
    expect(await screen.findByTestId("nodes-context-tab")).toBeInTheDocument();
    expect(screen.getByLabelText("Entity ID")).toHaveValue(DEMO_BUSY_NODE_ID);
    await screen.findByText(/Showing 50 of 63 relationships/);
    expect(screen.getByTestId("location")).toHaveTextContent("tab=context");
  });
});

describe("Nodes context and provenance", () => {
  it("discloses the relationship cap, truth provenance, and metadata", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, `/nodes?tab=context&entity=${BUSY}`);
    expect(
      await screen.findByText("Showing 50 of 63 relationships (server cap 50)."),
    ).toBeInTheDocument();
    const provenance = screen.getByLabelText("Provenance");
    expect(within(provenance).getByText("Truth level").nextSibling).toHaveTextContent("exact");
    expect(within(provenance).getByText("Freshness").nextSibling).toHaveTextContent("fresh");
    expect(within(provenance).getByText("Capability").nextSibling).toHaveTextContent(
      "code_search.fuzzy_symbol",
    );
    expect(within(provenance).getByLabelText("Entity metadata")).toHaveTextContent("demo_fixture");
    const relationships = screen.getByLabelText("Relationships");
    expect(within(relationships).getAllByRole("row")).toHaveLength(51);
  });

  it("states a complete relationship list plainly", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, "/nodes?tab=context&entity=workload%3Apayments-api");
    expect(await screen.findByText("Showing all 3 relationships.")).toBeInTheDocument();
  });

  it("surfaces partial-evidence reasons and an incomplete relationship build", async () => {
    const client = {
      get: async () => ({
        error: null,
        truth: {
          level: "partial",
          capability: "code_search.fuzzy_symbol",
          freshness: { state: "stale" },
          profile: "production",
        },
        data: {
          id: "workload:x",
          name: "x",
          labels: ["Workload"],
          relationships: [],
          relationships_complete: false,
          relationships_truncation_reason: "k8s_resource_candidate_scan_truncated_at_5000",
          result_limits: { limit: 50, relationship_count: 0, truncated: false },
          partial_reasons: ["content_store_unavailable"],
        },
      }),
    } as unknown as EshuApiClient;
    renderNodes(client, "/nodes?tab=context&entity=workload%3Ax");
    expect(await screen.findByText(/Relationship build incomplete/)).toHaveTextContent(
      "k8s_resource_candidate_scan_truncated_at_5000",
    );
    expect(screen.getByLabelText("Partial evidence reasons")).toHaveTextContent(
      "content_store_unavailable",
    );
    expect(
      screen.getByText("No outgoing relationships recorded for this node."),
    ).toBeInTheDocument();
  });

  it("explains an unresolvable node and re-reads the same id on Retry", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, "/nodes?tab=context&entity=workload%3Agone");
    expect(await screen.findByRole("alert")).toHaveTextContent("entity not found");
    expect(fake.contextCalls()).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => expect(fake.contextCalls()).toHaveLength(2));
    expect(fake.contextCalls()[1]).toBe(fake.contextCalls()[0]);
  });

  it("follows a relationship target by selecting its id", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, "/nodes?tab=context&entity=workload%3Apayments-api");
    const relationships = await screen.findByLabelText("Relationships");
    fireEvent.click(within(relationships).getAllByRole("button")[0] as HTMLElement);
    await waitFor(() => expect(fake.contextCalls()).toHaveLength(2));
    expect(fake.contextCalls()[1]).toMatch(
      /^\/api\/v0\/entities\/cloud%3Apayments-api-dep-\d+\/context$/,
    );
    expect(screen.getByLabelText("Entity ID")).toHaveValue(
      decodeURIComponent((fake.contextCalls()[1] ?? "").split("/")[4] ?? ""),
    );
  });

  it("loads a typed entity id from the context tab", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, "/nodes?tab=context");
    fireEvent.change(await screen.findByLabelText("Entity ID"), {
      target: { value: "workload:ledger-service" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load context" }));
    await screen.findByText("Showing all 3 relationships.");
    expect(fake.contextCalls()).toEqual(["/api/v0/entities/workload%3Aledger-service/context"]);
  });
});

describe("Nodes inventory rows without an id", () => {
  it("renders a row with no graph id as plain text that cannot open the inspector", async () => {
    const client = {
      get: async () => ({
        error: null,
        truth: null,
        data: {
          kinds: [{ kind: "services", label: "Workload", count: 1 }],
          total: 1,
          entities: [{ id: "", name: "orphan-row", kind: "services", account: "" }],
          count: 1,
          limit: 50,
          offset: 0,
          truncated: false,
          next_offset: null,
        },
      }),
    } as unknown as EshuApiClient;
    renderNodes(client, "/nodes?kind=services");
    expect(await screen.findByText("orphan-row")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "orphan-row" })).not.toBeInTheDocument();
  });
});

describe("Nodes tab keyboard navigation", () => {
  it("moves between tabs with the arrow, Home, and End keys and keeps focus on the tab", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client);
    const inventory = screen.getByRole("tab", { name: "Entity Inventory" });
    const context = screen.getByRole("tab", { name: "Entity Context & Provenance" });
    expect(inventory).toHaveAttribute("aria-selected", "true");
    expect(inventory).toHaveAttribute("tabindex", "0");
    expect(context).toHaveAttribute("tabindex", "-1");

    inventory.focus();
    fireEvent.keyDown(inventory, { key: "ArrowRight" });
    await waitFor(() => expect(context).toHaveAttribute("aria-selected", "true"));
    expect(context).toHaveFocus();
    expect(screen.getByTestId("location")).toHaveTextContent("tab=context");

    fireEvent.keyDown(context, { key: "Home" });
    await waitFor(() => expect(inventory).toHaveAttribute("aria-selected", "true"));
    expect(inventory).toHaveFocus();

    fireEvent.keyDown(inventory, { key: "End" });
    await waitFor(() => expect(context).toHaveAttribute("aria-selected", "true"));
    fireEvent.keyDown(context, { key: "ArrowLeft" });
    await waitFor(() => expect(inventory).toHaveAttribute("aria-selected", "true"));
    expect(screen.getByTestId("location")).not.toHaveTextContent("tab=");
  });
});
