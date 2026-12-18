import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import type { EshuApiClient } from "../../api/client";
import {
  demoReplatformingPostureResponse,
  demoReplatformingRogueResponse,
} from "../../api/demoReplatformingPosture";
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
  const get = vi.fn(async (path: string) => {
    const qs = new URLSearchParams(path.includes("?") ? path.slice(path.indexOf("?") + 1) : "");
    if (path.includes("/replatforming/posture")) {
      const out = demoReplatformingPostureResponse(qs);
      return {
        data: out.ok ? out.data : {},
        error: null,
        truth: replatformingTruth("replatforming.posture"),
      };
    }
    if (path.includes("/replatforming/rogue-resources")) {
      const out = demoReplatformingRogueResponse(qs);
      return {
        data: out.ok ? out.data : {},
        error: null,
        truth: replatformingTruth("replatforming.rogue_resources"),
      };
    }
    return {
      data: replatformingSelectorWire(),
      error: null,
      truth: replatformingTruth("replatforming.selector_inventory"),
    };
  });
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
  it("opens Rogue & IaC Coverage by default on bare /replatforming without calling drift POST routes", async () => {
    const { calls, client, get } = workbenchClient();

    renderRouted(client, "/replatforming");

    expect(await screen.findByTestId("replatforming-posture-tab")).toBeInTheDocument();
    expect((await screen.findAllByText(/demo-prod/i)).length).toBeGreaterThan(0);
    expect(calls).toHaveLength(0);
    expect(get.mock.calls.some(([p]) => String(p).includes("/replatforming/posture"))).toBe(true);
    expect(screen.getByRole("tab", { name: "Rogue & IaC Coverage" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    const accountTable = document.querySelector("table.replatforming-account-table");
    expect(accountTable).not.toBeNull();
    expect(screen.getByRole("columnheader", { name: "Coverage" })).toBeInTheDocument();
  });

  it("loads Cloud Migration Estimator lazily with target cloud switching", async () => {
    const { calls, client } = workbenchClient();

    renderRouted(client, "/replatforming?tab=migration");

    expect(await screen.findByTestId("replatforming-migration-tab")).toBeInTheDocument();
    expect(await screen.findByText(/Cloud Storage \(GCS\)/i)).toBeInTheDocument();
    expect(calls).toHaveLength(0);

    fireEvent.click(screen.getByRole("button", { name: /Azure/i }));
    expect(await screen.findByText(/Azure Blob Storage/i)).toBeInTheDocument();
  });

  it("issues zero requests for inactive drift tabs until each is activated", async () => {
    const { calls, client } = workbenchClient();

    renderRouted(client, `${anchored}&offset=100`);

    expect(await screen.findByTestId("replatforming-rollups-tab")).toBeInTheDocument();
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]?.path).toBe("/api/v0/replatforming/rollups");
    expect(screen.queryByTestId("replatforming-plans-tab")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Import Plans" }));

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

  it("supports roving-tabindex keyboard navigation across all five tabs", async () => {
    const { client } = workbenchClient();

    renderRouted(client, anchored);

    const rollups = await screen.findByRole("tab", { name: "Rollups & Readiness" });
    expect(rollups).toHaveAttribute("tabindex", "0");
    expect(screen.getByRole("tab", { name: "Import Plans" })).toHaveAttribute("tabindex", "-1");

    fireEvent.keyDown(rollups, { key: "ArrowRight" });
    const plans = screen.getByRole("tab", { name: "Import Plans" });
    await waitFor(() => expect(plans).toHaveAttribute("aria-selected", "true"));
    expect(plans).toHaveFocus();

    fireEvent.keyDown(plans, { key: "End" });
    const ownership = screen.getByRole("tab", { name: "Ownership Packets" });
    await waitFor(() => expect(ownership).toHaveAttribute("aria-selected", "true"));

    fireEvent.keyDown(ownership, { key: "ArrowRight" });
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "Rogue & IaC Coverage" })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );

    fireEvent.keyDown(screen.getByRole("tab", { name: "Rogue & IaC Coverage" }), {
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
      expect(screen.getByRole("tab", { name: "Rogue & IaC Coverage" })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );
    expect(screen.getByRole("tabpanel")).toHaveAttribute(
      "aria-labelledby",
      "replatforming-tab-posture",
    );
  });

  it("renders standalone without a Router and still switches tabs and submits drift reviews", async () => {
    const { calls, client } = workbenchClient();

    render(<ReplatformingPage client={client} model={live} />);

    expect(await screen.findByTestId("replatforming-posture-tab")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Inspect cloud drift evidence/i })).toHaveAttribute(
      "href",
      "/cloud-drift",
    );

    fireEvent.click(screen.getByRole("tab", { name: "Rollups & Readiness" }));
    expect(
      await screen.findByText(
        "Choose an account, region, or source scope to review a bounded plan.",
      ),
    ).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Account"), { target: { value: "123456789012" } });
    fireEvent.click(screen.getByRole("button", { name: "Run drift review" }));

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

    expect(
      screen.getByText(
        /Connect a live Eshu API to inspect IaC coverage and rogue cloud resources/i,
      ),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Rollups & Readiness" }));
    expect(screen.getAllByText("Live Eshu API connection unavailable.").length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Run drift review" })).toBeDisabled();
  });

  it("defers rogue-resource search until submit and resets includeEphemeral on Clear filters", async () => {
    const { client, get } = workbenchClient();

    renderRouted(client, "/replatforming");
    expect(await screen.findByTestId("replatforming-posture-tab")).toBeInTheDocument();
    await waitFor(() =>
      expect(
        get.mock.calls.some(([p]) => String(p).includes("/replatforming/rogue-resources")),
      ).toBe(true),
    );
    const countBeforeTyping = get.mock.calls.filter(([p]) =>
      String(p).includes("/replatforming/rogue-resources"),
    ).length;

    const searchBox = screen.getByLabelText("Search rogue resources");
    fireEvent.change(searchBox, { target: { value: "legacy" } });
    expect(
      get.mock.calls.filter(([p]) => String(p).includes("/replatforming/rogue-resources")).length,
    ).toBe(countBeforeTyping);

    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await waitFor(() =>
      expect(
        get.mock.calls.some(
          ([p]) =>
            String(p).includes("/replatforming/rogue-resources") && String(p).includes("q=legacy"),
        ),
      ).toBe(true),
    );

    const ephemeralCheckbox = await screen.findByRole("checkbox", {
      name: /Include ephemeral/i,
    });
    fireEvent.click(ephemeralCheckbox);
    expect(await screen.findByRole("checkbox", { name: /Include ephemeral/i })).toBeChecked();

    fireEvent.click(await screen.findByRole("button", { name: "Clear filters" }));
    expect(await screen.findByRole("checkbox", { name: /Include ephemeral/i })).not.toBeChecked();
    expect(searchBox).toHaveValue("");
  });

  it("formats large replatforming rollup counts with compact fmt notation and uses em-dash placeholders", async () => {
    const bigRollup = replatformingRollupsWire();
    const client = {
      get: vi.fn(async () => ({
        data: replatformingSelectorWire(),
        error: null,
        truth: replatformingTruth("replatforming.selector_inventory"),
      })),
      post: vi.fn(async () => ({
        data: {
          ...bigRollup,
          total_findings_count: 2660,
          readiness_totals: {
            import_ready: 1500,
            needs_review: 1100,
            refused: 1200,
          },
        },
        error: null,
        truth: replatformingTruth("replatforming.rollups"),
      })),
    } as unknown as EshuApiClient;

    const { container } = render(
      <MemoryRouter
        initialEntries={["/replatforming?tab=rollups&scope_kind=account&account_id=123456789012"]}
      >
        <ReplatformingPage client={client} model={modelFromSnapshot(emptySnapshot())} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("2.7k")).toBeInTheDocument();
    const tiles = Array.from(container.querySelectorAll(".stat-tile")).map(
      (el) => el.textContent ?? "",
    );
    expect(tiles.some((t) => t.includes("Findings") && t.includes("total for scope"))).toBe(true);
    expect(screen.queryByText("exact total for scope")).not.toBeInTheDocument();
    expect(tiles.some((t) => t.includes("Import ready") && t.includes("1.5k"))).toBe(true);
    expect(tiles.some((t) => t.includes("Needs review") && t.includes("1.1k"))).toBe(true);
    expect(tiles.some((t) => t.includes("Refused") && t.includes("1.2k"))).toBe(true);
  });

  it("formats large replatforming plan and ownership KPI counts with compact fmt notation", async () => {
    const bigPlan = replatformingPlanWire({
      items_count: 1500,
      ready_import_count: 1200,
      refused_import_count: 1100,
      total_findings_count: 3400,
    });
    const bigOwnership = replatformingOwnershipWire({
      ambiguous_count: 1100,
      packets_count: 1400,
      rejected_count: 1300,
      unattributed_count: 1200,
    });
    const client = {
      get: vi.fn(async () => ({
        data: replatformingSelectorWire(),
        error: null,
        truth: replatformingTruth("replatforming.selector_inventory"),
      })),
      post: vi.fn(async (path: string) => ({
        data: path.endsWith("/ownership-packets") ? bigOwnership : bigPlan,
        error: null,
        truth: replatformingTruth("replatforming.test"),
      })),
    } as unknown as EshuApiClient;

    const { container: planContainer, unmount } = render(
      <MemoryRouter
        initialEntries={["/replatforming?tab=plans&scope_kind=account&account_id=123456789012"]}
      >
        <ReplatformingPage client={client} model={modelFromSnapshot(emptySnapshot())} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("3.4k")).toBeInTheDocument();
    const planTiles = Array.from(planContainer.querySelectorAll(".stat-tile")).map(
      (el) => el.textContent ?? "",
    );
    expect(planTiles.some((t) => t.includes("Findings") && t.includes("total for scope"))).toBe(
      true,
    );
    expect(screen.queryByText("exact total for scope")).not.toBeInTheDocument();
    expect(planTiles.some((t) => t.includes("Packet items") && t.includes("1.5k"))).toBe(true);
    expect(planTiles.some((t) => t.includes("Ready imports") && t.includes("1.2k"))).toBe(true);
    expect(planTiles.some((t) => t.includes("Refused imports") && t.includes("1.1k"))).toBe(true);
    unmount();

    const { container: ownerContainer } = render(
      <MemoryRouter
        initialEntries={["/replatforming?tab=ownership&scope_kind=account&account_id=123456789012"]}
      >
        <ReplatformingPage client={client} model={modelFromSnapshot(emptySnapshot())} />
      </MemoryRouter>,
    );

    expect((await screen.findAllByText("1.4k")).length).toBeGreaterThan(0);
    const ownerTiles = Array.from(ownerContainer.querySelectorAll(".stat-tile")).map(
      (el) => el.textContent ?? "",
    );
    expect(ownerTiles.some((t) => t.includes("Ownership packets") && t.includes("1.4k"))).toBe(
      true,
    );
    expect(ownerTiles.some((t) => t.includes("Ambiguous") && t.includes("1.1k"))).toBe(true);
    expect(ownerTiles.some((t) => t.includes("Unattributed") && t.includes("1.2k"))).toBe(true);
    expect(ownerTiles.some((t) => t.includes("Refused") && t.includes("1.3k"))).toBe(true);
  });

  it("renders StudioBentoStrip posture regions on the Posture and Migration tabs", async () => {
    const { client } = workbenchClient();

    render(
      <MemoryRouter initialEntries={["/replatforming"]}>
        <ReplatformingPage client={client} model={modelFromSnapshot(emptySnapshot())} />
      </MemoryRouter>,
    );

    const postureRegion = await screen.findByRole("region", {
      name: "IaC coverage and rogue posture",
    });
    expect(postureRegion.querySelectorAll(".studio-bento-tile")).toHaveLength(4);
    expect(postureRegion).toHaveTextContent("Cloud resources");
    expect(postureRegion).toHaveTextContent("Managed by IaC");
    expect(postureRegion).toHaveTextContent("Rogue / unmanaged infra");
    expect(postureRegion).toHaveTextContent("IaC footprint");

    fireEvent.click(screen.getByRole("tab", { name: "Cloud Migration Estimator" }));
    const migrationRegion = await screen.findByRole("region", {
      name: "Cloud migration readiness",
    });
    expect(migrationRegion.querySelectorAll(".studio-bento-tile")).toHaveLength(4);
    expect(migrationRegion).toHaveTextContent("Phase 1 · Codify rogue first");
    expect(migrationRegion).toHaveTextContent("Low · Portable");
    expect(migrationRegion).toHaveTextContent("Medium · Managed swap");
    expect(migrationRegion).toHaveTextContent("High · Deep lock-in");
  });
});

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return (
    <output data-testid="replatforming-location">{location.pathname + location.search}</output>
  );
}
