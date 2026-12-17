import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { NodeContextPanel } from "./NodeContextPanel";
import { nodesWorkbenchClient } from "../../test/nodesWorkbenchClient";

describe("NodeContextPanel", () => {
  it("makes no request without a client and says so", () => {
    render(<NodeContextPanel entityId="workload:a" onSelectEntity={vi.fn()} />, {
      wrapper: MemoryRouter,
    });
    expect(screen.getByText("Live Eshu API connection unavailable.")).toBeInTheDocument();
  });

  it("re-reads when the selected entity changes and drops the previous node's data", async () => {
    const fake = nodesWorkbenchClient();
    const { rerender } = render(
      <NodeContextPanel
        client={fake.client}
        entityId="workload:payments-api"
        onSelectEntity={vi.fn()}
      />,
      { wrapper: MemoryRouter },
    );
    expect(await screen.findByRole("heading", { name: "payments-api" })).toBeInTheDocument();
    rerender(
      <NodeContextPanel
        client={fake.client}
        entityId="workload:ledger-service"
        onSelectEntity={vi.fn()}
      />,
    );
    expect(await screen.findByRole("heading", { name: "ledger-service" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "payments-api" })).not.toBeInTheDocument();
    expect(fake.contextCalls()).toHaveLength(2);
  });

  it("offers Close only when a handler is provided", async () => {
    const fake = nodesWorkbenchClient();
    const onClose = vi.fn();
    render(
      <NodeContextPanel
        client={fake.client}
        entityId="workload:payments-api"
        onClose={onClose}
        onSelectEntity={vi.fn()}
      />,
      { wrapper: MemoryRouter },
    );
    await waitFor(() => expect(fake.contextCalls()).toHaveLength(1));
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("wraps the node relationships table in a keyboard-focusable horizontal scroll region", async () => {
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "nodesWorkbench.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      const fake = nodesWorkbenchClient();
      render(
        <NodeContextPanel
          client={fake.client}
          entityId="workload:payments-api"
          onSelectEntity={vi.fn()}
        />,
        { wrapper: MemoryRouter },
      );
      const region = await screen.findByRole("region", { name: "Node relationships table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});
