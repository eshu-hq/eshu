import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import type { EshuApiClient } from "../../api/client";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import {
  replatformingOwnershipWire,
  replatformingPlanWire,
  replatformingRollupsWire,
  replatformingSelectorWire,
  replatformingTruth,
} from "../../test/replatformingFixtures";
import { ReplatformingPage } from "../ReplatformingPage";

type Body = Record<string, unknown>;

function workbenchClient() {
  const calls: { readonly body: Body; readonly path: string }[] = [];
  const get = vi.fn(async () => ({
    data: replatformingSelectorWire(),
    error: null,
    truth: replatformingTruth("replatforming.selector_inventory"),
  }));
  const post = vi.fn(async (path: string, body: Body) => {
    calls.push({ body, path });
    const data = path.endsWith("/plans")
      ? replatformingPlanWire()
      : path.endsWith("/ownership-packets")
        ? replatformingOwnershipWire()
        : replatformingRollupsWire();
    return { data, error: null, truth: replatformingTruth("replatforming.test") };
  });
  return { calls, client: { get, post } as unknown as EshuApiClient, get };
}

const live = modelFromSnapshot(emptySnapshot("live"));
const anchored = "/replatforming?scope_kind=account&account_id=123456789012";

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

describe("Replatforming workbench tabs", () => {
  it("issues zero requests for inactive tabs until each is activated", async () => {
    const { calls, client } = workbenchClient();

    renderRouted(client, `${anchored}&offset=100`);

    expect(await screen.findByTestId("replatforming-rollups-tab")).toBeInTheDocument();
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]?.path).toBe("/api/v0/replatforming/rollups");
    expect(screen.queryByTestId("replatforming-plans-tab")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Migration Plans" }));

    expect(await screen.findByTestId("replatforming-plans-tab")).toBeInTheDocument();
    expect(await screen.findByText("security review required")).toBeInTheDocument();
    expect(calls.map((call) => call.path)).toEqual([
      "/api/v0/replatforming/rollups",
      "/api/v0/replatforming/plans",
    ]);
    expect(calls[1]?.body).toMatchObject({ offset: 0, scope_kind: "account" });
    expect(screen.getByTestId("replatforming-location")).toHaveTextContent(`${anchored}&tab=plans`);
    expect(screen.getByRole("list", { name: "Plan non-goals" })).toBeInTheDocument();
    expect(calls.some((call) => call.path.endsWith("/ownership-packets"))).toBe(false);
  });

  it("deep-links ?tab=ownership and loads only the ownership packets", async () => {
    const { calls, client } = workbenchClient();

    renderRouted(client, `${anchored}&tab=ownership`);

    expect(await screen.findByTestId("replatforming-ownership-tab")).toBeInTheDocument();
    expect(await screen.findByText("terraform state address")).toBeInTheDocument();
    expect(calls.map((call) => call.path)).toEqual(["/api/v0/replatforming/ownership-packets"]);
    expect(calls[0]?.body).not.toHaveProperty("scope_kind");
    expect(screen.getByRole("tab", { name: "Ownership Packets" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("supports roving-tabindex keyboard navigation across the three tabs", async () => {
    const { client } = workbenchClient();

    renderRouted(client, anchored);

    const rollups = await screen.findByRole("tab", { name: "Rollups & Readiness" });
    expect(rollups).toHaveAttribute("tabindex", "0");
    expect(screen.getByRole("tab", { name: "Migration Plans" })).toHaveAttribute("tabindex", "-1");

    fireEvent.keyDown(rollups, { key: "ArrowRight" });
    const plans = screen.getByRole("tab", { name: "Migration Plans" });
    await waitFor(() => expect(plans).toHaveAttribute("aria-selected", "true"));
    expect(plans).toHaveFocus();

    fireEvent.keyDown(plans, { key: "End" });
    const ownership = screen.getByRole("tab", { name: "Ownership Packets" });
    await waitFor(() => expect(ownership).toHaveAttribute("aria-selected", "true"));

    fireEvent.keyDown(ownership, { key: "ArrowRight" });
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "Rollups & Readiness" })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );

    fireEvent.keyDown(screen.getByRole("tab", { name: "Rollups & Readiness" }), {
      key: "ArrowLeft",
    });
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "Ownership Packets" })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );
    fireEvent.keyDown(screen.getByRole("tab", { name: "Ownership Packets" }), { key: "Home" });
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "Rollups & Readiness" })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );
    expect(screen.getByRole("tabpanel")).toHaveAttribute(
      "aria-labelledby",
      "replatforming-tab-rollups",
    );
  });

  it("renders standalone without a Router and still submits and switches tabs", async () => {
    const { calls, client } = workbenchClient();

    render(<ReplatformingPage client={client} model={live} />);

    expect(
      await screen.findByText(
        "Choose an account, region, or source scope to review a bounded plan.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Inspect cloud drift evidence" })).toHaveAttribute(
      "href",
      "/cloud-drift",
    );
    fireEvent.change(screen.getByLabelText("Account"), { target: { value: "123456789012" } });
    fireEvent.click(screen.getByRole("button", { name: "Review plan" }));

    expect(
      await screen.findByText("4 active AWS replatforming findings matched 123456789012."),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Ownership Packets" }));
    expect(await screen.findByTestId("replatforming-ownership-tab")).toBeInTheDocument();
    await waitFor(() =>
      expect(calls.map((call) => call.path)).toEqual([
        "/api/v0/replatforming/rollups",
        "/api/v0/replatforming/ownership-packets",
      ]),
    );
  });

  it("shows the connection state and requests nothing without a client", () => {
    render(<ReplatformingPage model={live} />);

    expect(screen.getAllByText("Live Eshu API connection unavailable.").length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Review plan" })).toBeDisabled();
  });
});

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return (
    <output data-testid="replatforming-location">{location.pathname + location.search}</output>
  );
}
