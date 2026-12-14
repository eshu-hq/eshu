import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import { ReplatformingPage } from "./ReplatformingPage";
import type { EshuApiClient } from "../api/client";
import { emptySnapshot, modelFromSnapshot } from "../console/liveModel";
import {
  replatformingRollupsWire,
  replatformingSelectorWire,
  replatformingTruth,
} from "../test/replatformingFixtures";

describe("ReplatformingPage pagination", () => {
  it("pages from the submitted scope when the draft filters have changed", async () => {
    const calls: Record<string, unknown>[] = [];
    const client = {
      get: async () => ({
        data: replatformingSelectorWire(),
        error: null,
        truth: replatformingTruth("replatforming.selector_inventory"),
      }),
      post: async (_path: string, body: Record<string, unknown>) => {
        calls.push(body);
        return {
          data: replatformingRollupsWire({
            next_offset: 125,
            offset: 25,
            rollup_findings_count: 100,
            total_findings_count: 300,
            truncated: true,
          }),
          error: null,
          truth: replatformingTruth("replatforming.rollups.readiness"),
        };
      },
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter
        initialEntries={["/replatforming?scope_kind=account&account_id=123456789012&offset=25"]}
      >
        <Routes>
          <Route
            element={
              <>
                <ReplatformingPage
                  client={client}
                  model={modelFromSnapshot(emptySnapshot("live"))}
                />
                <LocationProbe />
              </>
            }
            path="/replatforming"
          />
        </Routes>
      </MemoryRouter>,
    );

    const next = await screen.findByRole("button", { name: "Next page" });
    await waitFor(() => expect(next).toBeEnabled());
    expect(screen.queryByLabelText("Offset")).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Account"), { target: { value: "210987654321" } });
    fireEvent.click(next);

    expect(await screen.findByTestId("replatforming-location")).toHaveTextContent(
      "/replatforming?scope_kind=account&account_id=123456789012&offset=125",
    );
    await waitFor(() =>
      expect(calls.some((body) => body.account_id === "123456789012" && body.offset === 125)).toBe(
        true,
      ),
    );
    expect(screen.getByLabelText("Account")).toHaveValue("123456789012");
  });
});

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return (
    <output data-testid="replatforming-location">{location.pathname + location.search}</output>
  );
}
