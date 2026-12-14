// Workbench proofs for /nodes (#12818): lazy tabs, zero requests until a node
// is selected, the context inspector's provenance and truncation disclosure,
// not-found recovery, and keyboard tab navigation.
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../api/client";
import { DEMO_BUSY_NODE_ID } from "../api/demoNodesWorkbench";
import { param, renderNodes, rowNames } from "../test/nodesPageHarness";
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
    // Flush pending microtasks after the lazy tab mounts before asserting zero calls.
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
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

  // incompleteClient answers the context read with Go's real wire shape for an
  // incomplete relationship build: context_limits.go sets truncated=true
  // whenever relationships_complete=false, and relationship_count is then only
  // a lower bound on the true total.
  function incompleteClient(shown: number, count: number): EshuApiClient {
    const relationships = Array.from({ length: shown }, (_, i) => ({
      type: "SELECTS",
      target_name: `pod-${i}`,
      target_id: `k8s:pod-${i}`,
    }));
    return {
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
          relationships,
          relationships_complete: false,
          relationships_truncation_reason: "k8s_resource_candidate_scan_truncated_at_5000",
          result_limits: { limit: 50, relationship_count: count, truncated: true },
          partial_reasons: ["content_store_unavailable"],
        },
      }),
    } as unknown as EshuApiClient;
  }

  it("surfaces partial-evidence reasons and an incomplete relationship build", async () => {
    renderNodes(incompleteClient(0, 0), "/nodes?tab=context&entity=workload%3Ax");
    expect(await screen.findByText(/Relationship build incomplete/)).toHaveTextContent(
      "k8s_resource_candidate_scan_truncated_at_5000",
    );
    expect(screen.getByLabelText("Partial evidence reasons")).toHaveTextContent(
      "content_store_unavailable",
    );
    expect(screen.getByText("No relationships recorded for this node.")).toBeInTheDocument();
    const disclosure = screen.getByText(/upstream scan incomplete/);
    expect(disclosure).not.toHaveTextContent(/Showing all|server cap|Showing at least 0/);
  });

  it("never blames the server cap for an incomplete build under the cap", async () => {
    renderNodes(incompleteClient(3, 3), "/nodes?tab=context&entity=workload%3Ax");
    const disclosure = await screen.findByText(/upstream scan incomplete/);
    expect(disclosure).toHaveTextContent("Showing 3 relationships (upstream scan incomplete;");
    expect(disclosure).not.toHaveTextContent(/Showing all|server cap|of 3/);
  });

  it("states only a lower bound for an incomplete build over the cap", async () => {
    renderNodes(incompleteClient(50, 63), "/nodes?tab=context&entity=workload%3Ax");
    const disclosure = await screen.findByText(/upstream scan incomplete/);
    expect(disclosure).toHaveTextContent(
      "Showing 50 of at least 63 relationships (server cap 50; upstream scan incomplete).",
    );
    expect(screen.queryByText("Showing 50 of 63 relationships (server cap 50).")).toBeNull();
  });

  it("shows incoming content-backed relationships by their source with unique row keys", async () => {
    const errors = vi.spyOn(console, "error").mockImplementation(() => undefined);
    const client = {
      get: async () => ({
        error: null,
        truth: null,
        data: {
          id: "content:button",
          name: "Button",
          relationships: [
            { type: "REFERENCES", source_name: "App", source_id: "content:app" },
            { type: "REFERENCES", source_name: "Shell", source_id: "content:shell" },
            { type: "REFERENCES", target_name: "Icon", target_id: "content:icon" },
          ],
          result_limits: { limit: 50, relationship_count: 3, truncated: false },
        },
      }),
    } as unknown as EshuApiClient;
    renderNodes(client, "/nodes?tab=context&entity=content%3Abutton");
    const relationships = await screen.findByLabelText("Relationships");
    await within(relationships).findByRole("button", { name: "App" });
    const rows = within(relationships).getAllByRole("row").slice(1);
    expect(rows.map((row) => row.textContent)).toEqual([
      "REFERENCESincomingApp",
      "REFERENCESincomingShell",
      "REFERENCESoutgoingIcon",
    ]);
    expect(within(relationships).queryByText("—")).toBeNull();
    fireEvent.click(within(relationships).getByRole("button", { name: "Shell" }));
    await waitFor(() => expect(screen.getByLabelText("Entity ID")).toHaveValue("content:shell"));
    const keyWarnings = errors.mock.calls.filter((call) => String(call[0]).includes("same key"));
    errors.mockRestore();
    expect(keyWarnings).toEqual([]);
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

describe("Nodes external URL navigation", () => {
  it("adopts a new ?q= from the URL in the search box and the inventory read", async () => {
    const fake = nodesWorkbenchClient();
    const { container, navigate } = renderNodes(fake.client, "/nodes?kind=services&q=payments");
    await waitFor(() => expect(rowNames(container)).toEqual(["payments-api"]));
    navigate("/nodes?kind=services&q=ledger");
    await waitFor(() => expect(screen.getByPlaceholderText(/Find a node/i)).toHaveValue("ledger"));
    await waitFor(() => expect(param(fake.inventoryCalls().at(-1) ?? "", "q")).toBe("ledger"));
    await waitFor(() => expect(rowNames(container)).toEqual(["ledger-service"]));
  });

  it("keeps the newest keystroke when typing fast", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, "/nodes?kind=services");
    const input = screen.getByPlaceholderText(/Find a node/i);
    fireEvent.change(input, { target: { value: "l" } });
    fireEvent.change(input, { target: { value: "le" } });
    fireEvent.change(input, { target: { value: "led" } });
    expect(input).toHaveValue("led");
    await waitFor(() => expect(param(fake.inventoryCalls().at(-1) ?? "", "q")).toBe("led"));
    expect(screen.getByTestId("location")).toHaveTextContent("q=led");
    expect(input).toHaveValue("led");
  });

  it("adopts a new ?entity= from the URL in the Entity ID input", async () => {
    const fake = nodesWorkbenchClient();
    const { navigate } = renderNodes(
      fake.client,
      "/nodes?tab=context&entity=workload%3Apayments-api",
    );
    await screen.findByRole("heading", { name: "payments-api" });
    expect(screen.getByLabelText("Entity ID")).toHaveValue("workload:payments-api");
    navigate("/nodes?tab=context&entity=workload%3Aledger-service");
    await screen.findByRole("heading", { name: "ledger-service" });
    expect(screen.getByLabelText("Entity ID")).toHaveValue("workload:ledger-service");
    navigate("/nodes?tab=context");
    await waitFor(() => expect(screen.getByLabelText("Entity ID")).toHaveValue(""));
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
