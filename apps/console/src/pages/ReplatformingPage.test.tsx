import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router";

import { ReplatformingPage } from "./ReplatformingPage";
import type { EshuApiClient } from "../api/client";
import {
  demoReplatformingPostureResponse,
  demoReplatformingRogueResponse,
} from "../api/demoReplatformingPosture";
import { emptySnapshot, modelFromSnapshot } from "../console/liveModel";
import {
  replatformingOwnershipWire,
  replatformingPlanWire,
  replatformingRollupsWire,
  replatformingSelectorWire,
  replatformingTruth,
} from "../test/replatformingFixtures";

type Body = Record<string, unknown>;

function selectorEnvelope(overrides: Body = {}) {
  return {
    data: replatformingSelectorWire(overrides),
    error: null,
    truth: replatformingTruth("replatforming.selector_inventory"),
  };
}

function sectionEnvelope(path: string, overrides: Body = {}) {
  if (path.endsWith("/plans")) {
    return {
      data: replatformingPlanWire(overrides),
      error: null,
      truth: replatformingTruth("replatforming.plan.readiness"),
    };
  }
  if (path.endsWith("/ownership-packets")) {
    return {
      data: replatformingOwnershipWire(overrides),
      error: null,
      truth: replatformingTruth("replatforming.ownership.candidates"),
    };
  }
  return {
    data: replatformingRollupsWire(overrides),
    error: null,
    truth: replatformingTruth("replatforming.rollups.readiness"),
  };
}

function defaultGet(path: string) {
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
  return selectorEnvelope();
}

function recordingClient() {
  const calls: { readonly body: Body; readonly path: string }[] = [];
  const client = {
    get: vi.fn(async (path: string) => defaultGet(path)),
    post: vi.fn(async (path: string, body: Body) => {
      calls.push({ body, path });
      return sectionEnvelope(path);
    }),
  } as unknown as EshuApiClient;
  return { calls, client };
}

const live = modelFromSnapshot(emptySnapshot("live"));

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

describe("ReplatformingPage", () => {
  it("loads a deep-linked scope into the Rollups tab only", async () => {
    const { calls, client } = recordingClient();

    renderRouted(
      client,
      "/replatforming?account_id=123456789012&region=us-east-1&scope_kind=account",
    );

    expect(
      await screen.findByRole("heading", { name: "Replatforming & Cloud Portability" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Infrastructure · Replatforming")).toBeInTheDocument();
    expect(
      await screen.findByText("4 active AWS replatforming findings matched 123456789012."),
    ).toBeInTheDocument();
    expect(calls.map((call) => call.path)).toEqual(["/api/v0/replatforming/rollups"]);
    expect(calls[0]?.body).toEqual({
      account_id: "123456789012",
      limit: 100,
      offset: 0,
      region: "us-east-1",
    });
    expect(screen.getByText("read only")).toBeInTheDocument();
    expect(screen.getByText("does not run Terraform or any migration")).toBeInTheDocument();
    expect(screen.getByText("replatforming.rollups.readiness")).toBeInTheDocument();
    expect(screen.getAllByText("payments-api").length).toBeGreaterThan(0);
    expect(screen.getByTestId("replatforming-page-window")).toHaveTextContent(
      "Findings 1–4 of 4 · page size 100.",
    );
    expect(screen.getByRole("tab", { name: "Rollups & Readiness" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("submits drift filters into a deep-linkable bounded URL", async () => {
    const { calls, client } = recordingClient();

    renderRouted(client, "/replatforming?tab=rollups");

    expect(
      await screen.findByText(
        "Choose an account, region, or source scope to review a bounded plan.",
      ),
    ).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Account"), { target: { value: "123456789012" } });
    fireEvent.change(screen.getByLabelText("Region"), { target: { value: "us-east-1" } });
    fireEvent.click(screen.getByRole("button", { name: "Run drift review" }));

    expect(await screen.findByTestId("replatforming-location")).toHaveTextContent(
      "/replatforming?scope_kind=account&account_id=123456789012&region=us-east-1",
    );
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0]?.path).toBe("/api/v0/replatforming/rollups");
    expect(calls[0]?.body).not.toHaveProperty("scope_kind");
  });

  it("reloads the active tab when the same scope is resubmitted", async () => {
    const { calls, client } = recordingClient();

    renderRouted(client, "/replatforming?scope_kind=account&account_id=123456789012");

    await screen.findByText("4 active AWS replatforming findings matched 123456789012.");
    const submit = screen.getByRole("button", { name: "Run drift review" });
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);

    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls.every((call) => call.path === "/api/v0/replatforming/rollups")).toBe(true);
  });

  it.each([
    ["a non-canonical deep link", "/replatforming?account_id=123456789012&scope_kind=account"],
    [
      "a tab URL with a non-default page size",
      "/replatforming?scope_kind=account&account_id=123456789012&limit=50&tab=plans",
    ],
  ])("reloads on resubmit of the same scope from %s", async (_label, entry) => {
    const { calls, client } = recordingClient();

    renderRouted(client, entry);

    await waitFor(() => expect(calls).toHaveLength(1));
    const submit = screen.getByRole("button", { name: "Run drift review" });
    await waitFor(() => expect(submit).toBeEnabled());
    fireEvent.click(submit);

    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls[1]?.path).toBe(calls[0]?.path);
  });

  it("loads selector inventory before showing a truthful unqueried drift state", async () => {
    let resolveSelectors: ((value: ReturnType<typeof selectorEnvelope>) => void) | undefined;
    const selectors = new Promise<ReturnType<typeof selectorEnvelope>>((resolve) => {
      resolveSelectors = resolve;
    });
    const post = vi.fn();
    const get = vi.fn(
      async (_path: string, _options?: { readonly signal?: AbortSignal }) => selectors,
    );
    const client = { get, post } as unknown as EshuApiClient;

    renderRouted(client, "/replatforming?tab=rollups");

    expect(screen.getByText("Loading selector inventory...")).toBeInTheDocument();
    resolveSelectors?.(selectorEnvelope());

    expect(
      await screen.findByText(
        "Choose an account, region, or source scope to review a bounded plan.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Account").tagName).toBe("SELECT");
    expect(screen.getByLabelText("Region").tagName).toBe("SELECT");
    expect(screen.getByRole("group", { name: "Finding kinds" })).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Page size" })).toHaveValue("100");
    expect(screen.getByRole("button", { name: "Run drift review" })).toBeDisabled();
    expect(screen.getByText("Choose a bounded scope to query this section.")).toBeInTheDocument();
    expect(post).not.toHaveBeenCalled();
    const [selectorPath, selectorOptions] = get.mock.calls[0] ?? [];
    expect(selectorPath).toBe("/api/v0/replatforming/selectors?limit=200");
    expect(selectorOptions?.signal).toBeInstanceOf(AbortSignal);
  });

  it("adapts controls to scope kind and discloses a bounded selector slice", async () => {
    const client = {
      get: vi.fn(async () => selectorEnvelope({ truncated: true })),
      post: vi.fn(),
    } as unknown as EshuApiClient;

    renderRouted(client, "/replatforming?tab=rollups");

    expect(await screen.findByText(/first 200 authorized scopes/i)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Scope kind"), { target: { value: "service" } });

    expect(screen.getByLabelText("Source scope")).toBeInTheDocument();
    expect(screen.queryByLabelText("Account")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Region")).not.toBeInTheDocument();
  });

  it("shows a selector inventory failure with Retry instead of a false empty state", async () => {
    const get = vi
      .fn()
      .mockRejectedValueOnce(new Error("replatforming selector inventory failed"))
      .mockResolvedValueOnce(selectorEnvelope());
    const client = { get, post: vi.fn() } as unknown as EshuApiClient;

    renderRouted(client, "/replatforming?tab=rollups");

    expect(
      await screen.findByText(
        "Selector inventory unavailable: replatforming selector inventory failed",
      ),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));

    expect(
      await screen.findByText(
        "Choose an account, region, or source scope to review a bounded plan.",
      ),
    ).toBeInTheDocument();
    expect(get).toHaveBeenCalledTimes(2);
  });

  it("drops a superseded response after a newer selection completes", async () => {
    let releaseFirst: (() => void) | undefined;
    const firstRelease = new Promise<void>((resolve) => {
      releaseFirst = resolve;
    });
    const post = vi.fn(async (path: string, body: Body) => {
      if (body.account_id === "123456789012") await firstRelease;
      const story = body.account_id === "210987654321" ? "new selection" : "stale selection";
      return sectionEnvelope(path, { story });
    });
    const client = {
      get: async () =>
        selectorEnvelope({
          accounts: [
            { active_scopes: 3, value: "123456789012" },
            { active_scopes: 2, value: "210987654321" },
          ],
        }),
      post,
    } as unknown as EshuApiClient;

    renderRouted(client, "/replatforming?tab=rollups");

    await screen.findByText("Choose an account, region, or source scope to review a bounded plan.");
    fireEvent.change(screen.getByLabelText("Account"), { target: { value: "123456789012" } });
    fireEvent.click(screen.getByRole("button", { name: "Run drift review" }));
    fireEvent.change(screen.getByLabelText("Account"), { target: { value: "210987654321" } });
    fireEvent.click(screen.getByRole("button", { name: "Run drift review" }));

    expect(await screen.findByText("new selection")).toBeInTheDocument();
    releaseFirst?.();
    await waitFor(() => expect(screen.queryByText("stale selection")).not.toBeInTheDocument());
    expect(screen.getByText("new selection")).toBeInTheDocument();
  });
});

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return (
    <output data-testid="replatforming-location">{location.pathname + location.search}</output>
  );
}
