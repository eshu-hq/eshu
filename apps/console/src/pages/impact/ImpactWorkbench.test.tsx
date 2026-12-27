import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it } from "vitest";

import { workbenchClient, type RecordedCall } from "./impactWorkbench.testSupport";
import type { EshuApiClient } from "../../api/client";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import type { ConsoleModel } from "../../console/types";
import { ImpactPage } from "../ImpactPage";

function renderWorkbench(
  entry: string,
  client: EshuApiClient = workbenchClient(),
  model: ConsoleModel = modelFromSnapshot(emptySnapshot("live")),
) {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <ImpactPage client={client} model={model} />
      <LocationProbe />
    </MemoryRouter>,
  );
}

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="location">{`${location.pathname}${location.search}`}</output>;
}

function currentSearch(): URLSearchParams {
  const value = screen.getByTestId("location").textContent ?? "";
  return new URLSearchParams(value.slice(value.indexOf("?") + 1));
}

function selectedPanel(): HTMLElement {
  return screen.getByText("Selected entity").closest("section") as HTMLElement;
}

describe("Impact workbench", () => {
  it("switches between verified graph modes and keeps provenance in step", async () => {
    renderWorkbench("/impact?kind=service&target=checkout-service");

    const modes = await screen.findByRole("group", { name: "Graph mode" });
    const change = within(modes).getByRole("button", { name: "Change surface" });
    const deployment = within(modes).getByRole("button", { name: "Deployment chain" });
    expect(change).toHaveAttribute("aria-pressed", "true");
    const composition = screen.getByLabelText("Graph composition evidence");
    expect(within(composition).getByText("change surface")).toBeInTheDocument();

    fireEvent.click(deployment);
    expect(deployment).toHaveAttribute("aria-pressed", "true");
    expect(
      within(screen.getByLabelText("Graph composition evidence")).getByText("deployment trace"),
    ).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Deployment topology" })).toBeInTheDocument();
  });

  it("hides the switcher and keeps the limitation when trace identity disagrees", async () => {
    renderWorkbench(
      "/impact?kind=service&target=checkout-service",
      workbenchClient([], { traceWorkloadId: "workload:other" }),
    );

    expect(
      await screen.findByText(
        /deployment topology not selected because trace and change-surface workload identities disagree/,
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("group", { name: "Graph mode" })).not.toBeInTheDocument();
  });

  it("exposes a roving, keyboard-driven tablist with aria-controls on the active tab only", async () => {
    renderWorkbench("/impact?kind=service&target=checkout-service");

    const affected = await screen.findByRole("tab", { name: "Affected entities" });
    expect(screen.getByText("Graph · Blast Radius & Impact")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Impact analysis posture" });
    expect(posture.querySelectorAll(".studio-bento-tile")).toHaveLength(4);
    const deployment = screen.getByRole("tab", { name: "Deployment chain" });
    const packet = screen.getByRole("tab", { name: "Deployable-unit packet" });
    expect(affected).toHaveAttribute("aria-selected", "true");
    expect(affected).toHaveAttribute("tabindex", "0");
    expect(affected).toHaveAttribute("aria-controls", "impact-panel-affected");
    expect(deployment).toHaveAttribute("tabindex", "-1");
    expect(deployment).not.toHaveAttribute("aria-controls");

    fireEvent.keyDown(affected, { key: "ArrowRight" });
    await waitFor(() => expect(deployment).toHaveAttribute("aria-selected", "true"));
    expect(deployment).toHaveFocus();
    expect(currentSearch().get("tab")).toBe("deployment");
    fireEvent.keyDown(deployment, { key: "End" });
    await waitFor(() => expect(packet).toHaveAttribute("aria-selected", "true"));
    fireEvent.keyDown(packet, { key: "ArrowRight" });
    await waitFor(() => expect(affected).toHaveAttribute("aria-selected", "true"));
    fireEvent.keyDown(affected, { key: "ArrowLeft" });
    await waitFor(() => expect(packet).toHaveAttribute("aria-selected", "true"));
    fireEvent.keyDown(packet, { key: "Home" });
    await waitFor(() => expect(affected).toHaveAttribute("aria-selected", "true"));
    expect(screen.getByRole("tabpanel")).toHaveAttribute("id", "impact-panel-affected");
  });

  it("switches the graph to the deployment chain when a trace row is inspected", async () => {
    renderWorkbench("/impact?kind=service&target=checkout-service&tab=deployment");

    fireEvent.click(
      await screen.findByRole("button", { name: "Inspect graph for checkout-events" }),
    );
    expect(
      within(screen.getByRole("group", { name: "Graph mode" })).getByRole("button", {
        name: "Deployment chain",
      }),
    ).toHaveAttribute("aria-pressed", "true");
    expect(within(selectedPanel()).getByText("cloud:queue")).toBeInTheDocument();
  });

  it("offers honest inspector pivots and edge-endpoint selection", async () => {
    renderWorkbench("/impact?kind=service&target=checkout-service&environment=prod");

    const inspector = await waitFor(() => {
      const panel = selectedPanel();
      expect(within(panel).getByText("workload:checkout-service")).toBeInTheDocument();
      return panel;
    });
    expect(
      within(inspector).getByRole("link", { name: "Open in Graph Explorer: checkout-service" }),
    ).toHaveAttribute("href", "/explorer?q=workload%3Acheckout-service");
    expect(
      within(inspector).getByRole("link", { name: "Investigate impact of checkout-service" }),
    ).toHaveAttribute("href", "/impact?kind=workload&target=checkout-service&environment=prod");
    expect(
      within(inspector).getByRole("link", { name: "Service story for checkout-service" }),
    ).toHaveAttribute("href", "/service-story/checkout-service");

    fireEvent.click(within(inspector).getByRole("button", { name: "Select opaque-node on graph" }));
    const opaque = selectedPanel();
    expect(within(opaque).getByText("thing:opaque")).toBeInTheDocument();
    expect(
      within(opaque).getByRole("link", { name: "Open in Graph Explorer: opaque-node" }),
    ).toBeInTheDocument();
    expect(
      within(opaque).queryByRole("link", { name: /Investigate impact/ }),
    ).not.toBeInTheDocument();
    expect(within(opaque).queryByRole("link", { name: /Service story/ })).not.toBeInTheDocument();
  });

  it("makes affected rows actionable and expands code-surface symbols", async () => {
    renderWorkbench("/impact?kind=service&target=checkout-service");

    const inspect = await screen.findByRole("button", { name: "Inspect graph for payments-api" });
    expect(
      screen.getByRole("link", { name: "Investigate impact of payments-api" }),
    ).toHaveAttribute("href", "/impact?kind=workload&target=payments-api");
    expect(
      screen.getByRole("link", { name: "Repository source for payments-api" }),
    ).toHaveAttribute("href", "/repositories/repository%3Apayments-api/source");
    fireEvent.click(inspect);
    expect(within(selectedPanel()).getByText("workload:payments-api")).toBeInTheDocument();

    expect(screen.getByRole("link", { name: "Open fn0 in src/fn0.ts" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Acheckout-service/source?path=src%2Ffn0.ts",
    );
    expect(screen.queryByRole("link", { name: "Open fn1 in src/fn1.ts" })).not.toBeInTheDocument();
    expect(screen.queryByText("fn6")).not.toBeInTheDocument();
    const toggle = screen.getByRole("button", { name: "Show all (7)" });
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(toggle);
    expect(screen.getByText("fn6")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show fewer" }));
    expect(screen.queryByText("fn6")).not.toBeInTheDocument();
  });

  it("syncs bounded depth and limit to the URL and the review request", async () => {
    const calls: RecordedCall[] = [];
    renderWorkbench(
      "/impact?kind=service&target=checkout-service&depth=99&limit=abc",
      workbenchClient(calls),
    );

    const depth = await screen.findByLabelText<HTMLInputElement>("Depth");
    expect(depth.value).toBe("8");
    expect(screen.getByLabelText<HTMLInputElement>("Limit").value).toBe("25");
    fireEvent.change(depth, { target: { value: "2" } });
    fireEvent.change(screen.getByLabelText("Limit"), { target: { value: "500" } });
    fireEvent.click(screen.getByRole("button", { name: "Review impact" }));

    await waitFor(() => expect(currentSearch().get("depth")).toBe("2"));
    expect(currentSearch().get("limit")).toBe("100");
    await waitFor(() =>
      expect(calls).toContainEqual({
        body: expect.objectContaining({ limit: 100, max_depth: 2 }) as unknown,
        path: "/api/v0/impact/change-surface/investigate",
      }),
    );
  });

  it("does not refetch the review when only the evidence tab changes", async () => {
    const calls: RecordedCall[] = [];
    renderWorkbench("/impact?kind=service&target=checkout-service", workbenchClient(calls));
    await screen.findByRole("group", { name: "Graph mode" });
    const before = calls.length;

    fireEvent.click(screen.getByRole("tab", { name: "Deployment chain" }));
    await screen.findByText("Full deployment narrative");
    expect(calls).toHaveLength(before);
  });

  it("seeds target autocomplete from the loaded model without a request", async () => {
    const model = modelFromSnapshot({
      ...emptySnapshot("live"),
      repositoryNames: { "repository:ledger-service": "ledger-service" },
      services: [
        {
          environments: [],
          freshness: "fresh",
          id: "svc:payments",
          kind: "service",
          name: "payments-api",
          repo: "payments-api",
          truth: "exact",
        },
      ],
    });
    renderWorkbench("/impact?kind=service&target=checkout-service", workbenchClient(), model);

    const target = await screen.findByLabelText("Entity target");
    expect(target).toHaveAttribute("list", "impact-target-suggestions");
    const options = () =>
      [...document.querySelectorAll("#impact-target-suggestions option")].map((option) =>
        option.getAttribute("value"),
      );
    expect(options()).toEqual(["payments-api"]);
    fireEvent.change(screen.getByLabelText("Entity type"), { target: { value: "repository" } });
    expect(options()).toEqual(["ledger-service", "payments-api"]);
  });
});
