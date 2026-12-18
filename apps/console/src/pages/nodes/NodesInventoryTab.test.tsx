import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { NodesInventoryTab } from "./NodesInventoryTab";
import { nodesWorkbenchClient } from "../../test/nodesWorkbenchClient";

function props(overrides: Partial<Parameters<typeof NodesInventoryTab>[0]> = {}) {
  return {
    kind: null,
    initialQuery: "",
    selectedId: null,
    sourceLabel: "live",
    onSelectKind: vi.fn(),
    onQueryChange: vi.fn(),
    onSelectEntity: vi.fn(),
    ...overrides,
  };
}

describe("NodesInventoryTab", () => {
  it("reports kind, query, and row selection to its owner", async () => {
    const fake = nodesWorkbenchClient();
    const p = props({ kind: "services" });
    render(<NodesInventoryTab client={fake.client} {...p} />, { wrapper: MemoryRouter });

    fireEvent.click(await screen.findByRole("button", { name: /Repositories 64/ }));
    expect(p.onSelectKind).toHaveBeenCalledWith("repositories");
    fireEvent.click(screen.getByRole("button", { name: /^All/ }));
    expect(p.onSelectKind).toHaveBeenLastCalledWith(null);

    fireEvent.change(screen.getByPlaceholderText(/Find a node/i), { target: { value: "led" } });
    expect(p.onQueryChange).toHaveBeenCalledWith("led");

    fireEvent.click(await screen.findByRole("button", { name: "ledger-service" }));
    expect(p.onSelectEntity).toHaveBeenCalledWith("workload:ledger-service");
  });

  it("deselects a row that is already selected", async () => {
    const fake = nodesWorkbenchClient();
    const p = props({ kind: "services", selectedId: "workload:ledger-service" });
    render(<NodesInventoryTab client={fake.client} {...p} />, { wrapper: MemoryRouter });
    const row = await screen.findByRole("button", { name: "ledger-service" });
    await waitFor(() => expect(row).toHaveAttribute("aria-pressed", "true"));
    fireEvent.click(row);
    expect(p.onSelectEntity).toHaveBeenCalledWith(null);
  });

  it("wraps the node inventory table in a keyboard-focusable horizontal scroll region", async () => {
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "nodesWorkbench.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      const fake = nodesWorkbenchClient();
      render(<NodesInventoryTab client={fake.client} {...props({ kind: "services" })} />, {
        wrapper: MemoryRouter,
      });
      const posture = screen.getByRole("region", { name: "Node inventory posture" });
      expect(posture.querySelectorAll(".studio-bento-tile")).toHaveLength(4);
      const region = await screen.findByRole("region", { name: "Node inventory table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});
