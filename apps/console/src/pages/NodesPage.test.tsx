import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import type { EshuApiClient } from "../api/client";
import { param, renderNodes, rowNames } from "../test/nodesPageHarness";
import { nodesWorkbenchClient } from "../test/nodesWorkbenchClient";

// NodesPage renders the browsable graph-entity explorer backed by
// GET /api/v0/graph/entities. It must:
// - render KIND filter chips with live counts and stat tiles
// - list a kind's entities only after the chip is selected
// - filter by the name search, and keep ?kind= / ?q= in the URL
// - show the unavailable copy only for a genuine unsupported-capability answer
// - show Retry (not the unavailable copy) for a transient failure

describe("NodesPage inventory", () => {
  it("renders stat tiles and KIND chips with live counts", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client);

    expect(screen.getByRole("heading", { name: "Nodes" })).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: /Services 120/ })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Cloud resources 230/ })).toBeInTheDocument();
    expect(screen.getByText("Stored entities")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Graph entities" })).toBeInTheDocument();
    expect(
      screen.getByRole("textbox", { name: "Find a node by name, type or account" }),
    ).toBeInTheDocument();
  });

  it("lists a kind's entities only after the chip is selected", async () => {
    const fake = nodesWorkbenchClient();
    const { container } = renderNodes(fake.client);

    expect(await screen.findByText("Select a kind above to browse its entities.")).toBeVisible();
    expect(rowNames(container)).toEqual([]);
    expect(fake.inventoryCalls()).toHaveLength(1);
    expect(param(fake.inventoryCalls()[0] ?? "", "kind")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: /Services 120/ }));
    await waitFor(() => expect(rowNames(container)).toContain("checkout-service"));
    expect(param(fake.inventoryCalls().at(-1) ?? "", "kind")).toBe("services");
    expect(screen.getByTestId("location")).toHaveTextContent("/nodes?kind=services");
  });

  it("filters listed entities by the search box and mirrors q into the URL", async () => {
    const fake = nodesWorkbenchClient();
    const { container } = renderNodes(fake.client, "/nodes?kind=services");
    await waitFor(() => expect(rowNames(container).length).toBeGreaterThan(10));

    fireEvent.change(screen.getByPlaceholderText(/Find a node/i), {
      target: { value: "payments" },
    });

    await waitFor(() => expect(rowNames(container)).toEqual(["payments-api"]));
    const last = fake.inventoryCalls().at(-1) ?? "";
    expect(param(last, "q")).toBe("payments");
    expect(param(last, "kind")).toBe("services");
    expect(screen.getByTestId("location")).toHaveTextContent("q=payments");

    fireEvent.change(screen.getByPlaceholderText(/Find a node/i), {
      target: { value: "no-such-node" },
    });
    expect(await screen.findByText("No nodes match this search.")).toBeInTheDocument();
  });

  it("restores kind and search from a deep link", async () => {
    const fake = nodesWorkbenchClient();
    const { container } = renderNodes(fake.client, "/nodes?kind=cloud_resources&q=ledger");
    await waitFor(() => expect(rowNames(container)).toEqual(["ledger-db"]));
    expect(screen.getByPlaceholderText(/Find a node/i)).toHaveValue("ledger");
    expect(screen.getByRole("button", { name: /Cloud resources 230/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });

  it("sends q without a kind so the search still reaches the server", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client);
    await screen.findByRole("button", { name: /Services 120/ });
    fireEvent.change(screen.getByPlaceholderText(/Find a node/i), {
      target: { value: "repository" },
    });
    await waitFor(() => expect(param(fake.inventoryCalls().at(-1) ?? "", "q")).toBe("repository"));
    expect(param(fake.inventoryCalls().at(-1) ?? "", "kind")).toBeNull();
  });

  it("shows the unavailable copy only for an unsupported-capability answer", async () => {
    const client = {
      get: async () => ({
        data: null,
        error: { code: "unsupported_capability", message: "no graph" },
        truth: null,
      }),
    } as unknown as EshuApiClient;
    renderNodes(client);
    expect(
      await screen.findByText(/Graph entity inventory unavailable from this source\./),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
  });

  it("shows an error with Retry, not the unavailable copy, for a transient failure", async () => {
    const fake = nodesWorkbenchClient({ fail: () => true });
    renderNodes(fake.client);
    expect(await screen.findByRole("alert")).toHaveTextContent("backend_error: boom");
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(screen.queryByText(/Graph entity inventory unavailable/)).not.toBeInTheDocument();
  });

  it("recovers from a bad ?kind= with the All chip and the server's own message", async () => {
    const fake = nodesWorkbenchClient();
    renderNodes(fake.client, "/nodes?kind=bogus");
    expect(await screen.findByRole("alert")).toHaveTextContent("unsupported kind");
    fireEvent.click(screen.getByRole("button", { name: /^All/ }));
    expect(await screen.findByRole("button", { name: /Services 120/ })).toBeInTheDocument();
    expect(screen.getByTestId("location")).not.toHaveTextContent("kind=");
  });

  it("says so when it has no API client instead of spinning", () => {
    renderNodes(undefined);
    expect(screen.getByText("Live Eshu API connection unavailable.")).toBeInTheDocument();
  });
});
