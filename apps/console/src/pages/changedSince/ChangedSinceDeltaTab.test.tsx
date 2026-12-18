import { render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ChangedSinceDeltaTab } from "./ChangedSinceDeltaTab";
import type { EshuApiClient } from "../../api/client";

describe("ChangedSinceDeltaTab posture tiles", () => {
  it("renders em-dash posture tiles instead of zeros before a baseline loads and on error", async () => {
    const { unmount } = render(
      <ChangedSinceDeltaTab
        client={undefined}
        onSwitchTab={vi.fn()}
        repositories={[]}
        searchParams={new URLSearchParams()}
        setSearchParams={vi.fn()}
      />,
    );

    const idlePosture = screen.getByRole("region", { name: "Changed-since delta posture" });
    for (const label of ["Changed", "Unchanged", "Categories", "Samples"]) {
      const tile = within(idlePosture).getByText(label).closest(".studio-bento-tile");
      expect(tile).toHaveTextContent("—");
      expect(tile).toHaveTextContent("no baseline loaded");
    }
    unmount();

    const failingClient = {
      get: vi.fn(async () => {
        throw new Error("HTTP 503");
      }),
    } as unknown as EshuApiClient;

    render(
      <ChangedSinceDeltaTab
        client={failingClient}
        onSwitchTab={vi.fn()}
        repositories={[]}
        searchParams={new URLSearchParams("repository=repository%3Ar1&since_generation_id=gen-1")}
        setSearchParams={vi.fn()}
      />,
    );

    expect(await screen.findByText(/HTTP 503/)).toBeInTheDocument();
    const errPosture = screen.getByRole("region", { name: "Changed-since delta posture" });
    for (const label of ["Changed", "Unchanged", "Categories", "Samples"]) {
      const tile = within(errPosture).getByText(label).closest(".studio-bento-tile");
      expect(tile).toHaveTextContent("—");
      expect(tile).toHaveTextContent("failed to load");
    }
  });
});
