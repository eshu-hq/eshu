import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { NodesContextTab } from "./NodesContextTab";
import { nodesWorkbenchClient } from "../../test/nodesWorkbenchClient";

describe("NodesContextTab", () => {
  it("prompts and stays silent with no entity selected", async () => {
    const fake = nodesWorkbenchClient();
    render(<NodesContextTab client={fake.client} entityId={null} onSelectEntity={vi.fn()} />, {
      wrapper: MemoryRouter,
    });
    expect(screen.getByText(/to load its live context and provenance/)).toBeInTheDocument();
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(fake.calls).toEqual([]);
  });

  it("submits a trimmed entity id and clears the selection on a blank submit", () => {
    const onSelect = vi.fn();
    const fake = nodesWorkbenchClient();
    render(<NodesContextTab client={fake.client} entityId={null} onSelectEntity={onSelect} />, {
      wrapper: MemoryRouter,
    });
    fireEvent.change(screen.getByLabelText("Entity ID"), { target: { value: "  workload:a  " } });
    fireEvent.click(screen.getByRole("button", { name: "Load context" }));
    expect(onSelect).toHaveBeenLastCalledWith("workload:a");
    fireEvent.change(screen.getByLabelText("Entity ID"), { target: { value: "   " } });
    fireEvent.click(screen.getByRole("button", { name: "Load context" }));
    expect(onSelect).toHaveBeenLastCalledWith(null);
  });

  it("loads the selected entity's context", async () => {
    const fake = nodesWorkbenchClient();
    render(
      <NodesContextTab
        client={fake.client}
        entityId="workload:ledger-service"
        onSelectEntity={vi.fn()}
      />,
      { wrapper: MemoryRouter },
    );
    await waitFor(() => expect(fake.contextCalls()).toHaveLength(1));
    expect(await screen.findByText("Showing all 3 relationships.")).toBeInTheDocument();
  });
});
