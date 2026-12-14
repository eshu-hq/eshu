// Router-free rendering for the /nodes workbench (#12818): the page, its tabs,
// the inspector, and its Graph Explorer link must render outside a <Router>,
// holding view state locally and falling back to a plain anchor.
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NodesPage } from "./NodesPage";
import { rowNames } from "../test/nodesPageHarness";
import { nodesWorkbenchClient } from "../test/nodesWorkbenchClient";

describe("NodesPage outside a Router", () => {
  it("browses a kind, opens the inspector, and links to the Explorer as a plain anchor", async () => {
    const fake = nodesWorkbenchClient();
    const { container } = render(<NodesPage client={fake.client} />);

    fireEvent.click(await screen.findByRole("button", { name: /Services 120/ }));
    await waitFor(() => expect(rowNames(container)).toContain("payments-api"));
    fireEvent.click(screen.getByRole("button", { name: "payments-api" }));

    const region = await screen.findByLabelText("Node context");
    const link = await within(region).findByRole("link", { name: "Open in Graph Explorer" });
    expect(link.tagName).toBe("A");
    expect(link).toHaveAttribute("href", "/explorer?q=payments-api");
  });

  it("switches tabs from local state and keeps the selected node", async () => {
    const fake = nodesWorkbenchClient();
    render(<NodesPage client={fake.client} />);
    fireEvent.click(await screen.findByRole("button", { name: /Services 120/ }));
    fireEvent.click(await screen.findByRole("button", { name: "ledger-service" }));
    await screen.findByLabelText("Node context");

    fireEvent.click(screen.getByRole("tab", { name: "Entity Context & Provenance" }));
    expect(await screen.findByTestId("nodes-context-tab")).toBeInTheDocument();
    expect(screen.getByLabelText("Entity ID")).toHaveValue("workload:ledger-service");
    expect(screen.getByRole("tab", { name: "Entity Context & Provenance" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });
});
