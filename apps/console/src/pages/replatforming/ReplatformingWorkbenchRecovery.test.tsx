import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import type { EshuApiClient } from "../../api/client";
import { EshuApiHttpError } from "../../api/client";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import {
  replatformingRollupsWire,
  replatformingSelectorWire,
  replatformingTruth,
  replatformingWindow,
} from "../../test/replatformingFixtures";
import { ReplatformingPage } from "../ReplatformingPage";

type Body = Record<string, unknown>;

const live = modelFromSnapshot(emptySnapshot("live"));

function pagedRollups(total: number, failAtOffset?: { offset: number; times: number }) {
  const offsets: number[] = [];
  let failures = failAtOffset?.times ?? 0;
  const post = vi.fn(async (_path: string, body: Body) => {
    const window = replatformingWindow(body, total);
    offsets.push(window.offset);
    if (failAtOffset && window.offset === failAtOffset.offset && failures > 0) {
      failures -= 1;
      throw new EshuApiHttpError(500, {
        code: "internal_error",
        message: "count replatforming rollup findings failed",
      });
    }
    return {
      data: replatformingRollupsWire({
        limit: window.limit,
        next_offset: window.next_offset,
        offset: window.offset,
        rollup_findings_count: window.returned,
        story: `rollup page at offset ${window.offset}`,
        total_findings_count: window.total_findings_count,
        truncated: window.truncated,
      }),
      error: null,
      truth: replatformingTruth("replatforming.rollups.readiness"),
    };
  });
  const client = {
    get: async () => ({
      data: replatformingSelectorWire(),
      error: null,
      truth: replatformingTruth("replatforming.selector_inventory"),
    }),
    post,
  } as unknown as EshuApiClient;
  return { client, offsets, post };
}

function renderRouted(client: EshuApiClient, entry: string): void {
  render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route
          element={
            <>
              <ReplatformingPage client={client} model={live} />
              <LocationProbe />
            </>
          }
          path="/replatforming"
        />
      </Routes>
    </MemoryRouter>,
  );
}

const anchored = "/replatforming?scope_kind=account&account_id=123456789012";

describe("Replatforming workbench recovery", () => {
  it("walks two Next hops over Go's next_offset and back with Previous", async () => {
    const { client, offsets } = pagedRollups(250);

    renderRouted(client, anchored);

    expect(await screen.findByText("rollup page at offset 0")).toBeInTheDocument();
    expect(screen.getByTestId("replatforming-page-window")).toHaveTextContent(
      "Findings 1–100 of 250 · page size 100. Truncated: 150 more findings beyond this page.",
    );
    expect(screen.getByRole("note")).toHaveTextContent(
      "Readiness and bucket counts cover this page only (100 of 250 findings).",
    );
    expect(screen.getByRole("button", { name: "Previous page" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(await screen.findByText("rollup page at offset 100")).toBeInTheDocument();
    expect(screen.getByTestId("replatforming-location")).toHaveTextContent(
      `${anchored}&offset=100`,
    );

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(await screen.findByText("rollup page at offset 200")).toBeInTheDocument();
    expect(screen.getByTestId("replatforming-page-window")).toHaveTextContent(
      "Findings 201–250 of 250 · page size 100.",
    );
    expect(screen.getByTestId("replatforming-page-window")).not.toHaveTextContent("Truncated");
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Previous page" }));
    expect(await screen.findByText("rollup page at offset 100")).toBeInTheDocument();
    expect(offsets).toEqual([0, 100, 200, 100]);
  });

  it("clears stale rows on a failed page and recovers through Retry", async () => {
    const { client, post } = pagedRollups(250, { offset: 100, times: 1 });

    renderRouted(client, anchored);

    expect(await screen.findByText("rollup page at offset 0")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "count replatforming rollup findings failed",
    );
    expect(screen.queryByText("rollup page at offset 0")).not.toBeInTheDocument();
    expect(screen.queryByTestId("replatforming-page-window")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    expect(await screen.findByText("rollup page at offset 100")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await waitFor(() => expect(post).toHaveBeenCalledTimes(3));
  });

  it("says the scope is authoritative-empty when Go reports zero findings", async () => {
    const { client } = pagedRollups(0);

    renderRouted(client, anchored);

    expect(
      await screen.findByText(
        "The selected active collector scope is authoritative and currently has zero replatforming findings.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByTestId("replatforming-page-window")).toHaveTextContent(
      "No findings on this page (offset 0 of 0)",
    );
    expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
  });
});

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return (
    <output data-testid="replatforming-location">{location.pathname + location.search}</output>
  );
}
