import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { fakeClient, renderWorkbench } from "./serviceStoryWorkbenchTestSupport";
import { emptySnapshot, modelFromSnapshot } from "../../console/liveModel";
import { ServiceEvidenceGraphPage } from "../ServiceEvidenceGraphPage";

const STORY = "/api/v0/services/checkout-service/story";
const CONTEXT = "/api/v0/services/checkout-service/context";
const DERIVE = "/api/v0/visualizations/derive";

function location(): string {
  return screen.getByTestId("location").textContent ?? "";
}

describe("Service story workbench tabs", () => {
  it("issues requests only for the active tab and keeps URLs clean", async () => {
    const { client, paths } = fakeClient();
    renderWorkbench("/service-story/checkout-service", client);

    expect(await screen.findByTestId("service-story-graph-tab")).toBeInTheDocument();
    await screen.findAllByText("consumer-app-01");
    expect(paths).toEqual([STORY, DERIVE]);
    expect(location()).toBe("/service-story/checkout-service");

    fireEvent.click(screen.getByRole("tab", { name: "Context & Instances" }));
    expect(await screen.findByTestId("service-story-context-tab")).toBeInTheDocument();
    await screen.findByTestId("service-story-context-list");
    expect(paths).toEqual([STORY, DERIVE, CONTEXT]);
    expect(location()).toBe("/service-story/checkout-service?tab=context");

    fireEvent.click(screen.getByRole("tab", { name: "Derived Lanes" }));
    await screen.findByTestId("service-story-lanes-list");
    // Lanes owns its own story + derive resource; the context tab stays idle.
    expect(paths).toEqual([STORY, DERIVE, CONTEXT, STORY, DERIVE]);
    expect(location()).toBe("/service-story/checkout-service?tab=lanes");

    fireEvent.click(screen.getByRole("tab", { name: "Story & Evidence Graph" }));
    await screen.findByTestId("service-story-graph-tab");
    expect(location()).toBe("/service-story/checkout-service");
  });

  it("moves between tabs with arrow, Home, and End keys", async () => {
    const { client } = fakeClient();
    renderWorkbench("/service-story/checkout-service", client);
    await screen.findByTestId("service-story-graph-tab");

    const first = screen.getByRole("tab", { name: "Story & Evidence Graph" });
    fireEvent.keyDown(first, { key: "ArrowRight" });
    expect(screen.getByRole("tab", { name: "Derived Lanes" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    fireEvent.keyDown(screen.getByRole("tab", { name: "Derived Lanes" }), { key: "End" });
    expect(screen.getByRole("tab", { name: "Context & Instances" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    fireEvent.keyDown(screen.getByRole("tab", { name: "Context & Instances" }), {
      key: "ArrowRight",
    });
    expect(screen.getByRole("tab", { name: "Story & Evidence Graph" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });
});

describe("Context & Instances pagination", () => {
  it("pages the server-capped rows client-side without refetching or sending paging params", async () => {
    const { client, paths } = fakeClient();
    renderWorkbench("/service-story/checkout-service?tab=context", client);

    expect(await screen.findByText("Showing 1–25 of 50")).toBeInTheDocument();
    expect(
      screen.getByText(/Showing 50 of 55 \(server cap 50 rows per list\)/),
    ).toBeInTheDocument();
    expect(screen.getByText(/The server cut lists at 50 rows each/)).toBeInTheDocument();
    const pager = screen.getByLabelText("Service context pagination");
    expect(within(pager).getByRole("button", { name: "Previous" })).toBeDisabled();

    fireEvent.click(within(pager).getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 26–50 of 50")).toBeInTheDocument();
    expect(location()).toBe("/service-story/checkout-service?tab=context&offset=25");
    expect(within(pager).getByRole("button", { name: "Next" })).toBeDisabled();

    fireEvent.click(within(pager).getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("Showing 1–25 of 50")).toBeInTheDocument();
    expect(paths).toEqual([CONTEXT]);
    expect(paths.join()).not.toMatch(/limit|offset|cursor/);
  });

  it("resets the offset when the section changes and honours the page size", async () => {
    const { client } = fakeClient();
    renderWorkbench("/service-story/checkout-service?tab=context&offset=25", client);
    await screen.findByText("Showing 26–50 of 50");

    fireEvent.click(screen.getByRole("button", { name: /^Dependents/ }));
    expect(await screen.findByText("Showing 1–25 of 50")).toBeInTheDocument();
    expect(location()).toBe("/service-story/checkout-service?tab=context&section=dependents");

    fireEvent.change(screen.getByLabelText("Context page size"), { target: { value: "10" } });
    expect(await screen.findByText("Showing 1–10 of 50")).toBeInTheDocument();
    expect(location()).toContain("limit=10");
  });

  it("clears rows on a failed load and Retry keeps the section and offset", async () => {
    const { client, failNext, paths } = fakeClient();
    failNext("context");
    renderWorkbench("/service-story/checkout-service?tab=context&offset=25", client);

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("service_unavailable: context read failed");
    expect(screen.queryByTestId("service-story-context-list")).not.toBeInTheDocument();

    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Showing 26–50 of 50")).toBeInTheDocument();
    expect(location()).toBe("/service-story/checkout-service?tab=context&offset=25");
    expect(paths).toEqual([CONTEXT, CONTEXT]);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});

describe("Story tab recovery", () => {
  it("drops the prior graph when a same-name reload fails, then recovers on Retry", async () => {
    const { client, failNext } = fakeClient();
    renderWorkbench("/service-story/checkout-service", client);
    expect((await screen.findAllByText("consumer-app-01")).length).toBeGreaterThan(0);

    failNext("story");
    fireEvent.click(screen.getByRole("button", { name: "Show evidence graph" }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("service_unavailable: story read failed");
    expect(screen.queryByText("consumer-app-01")).not.toBeInTheDocument();

    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect((await screen.findAllByText("consumer-app-01")).length).toBeGreaterThan(0);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("surfaces a derive failure instead of an invented graph", async () => {
    const { client, failNext } = fakeClient();
    failNext("derive");
    renderWorkbench("/service-story/checkout-service", client);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "service_unavailable: derive read failed",
    );
    expect(screen.queryByText("consumer-app-01")).not.toBeInTheDocument();
  });
});

describe("Derived Lanes pagination", () => {
  it("pages nodes client-side and filters by lane", async () => {
    const { client, paths } = fakeClient();
    renderWorkbench("/service-story/checkout-service?tab=lanes&limit=10", client);

    expect(await screen.findByText("Showing 1–10 of 34")).toBeInTheDocument();
    const pager = screen.getByLabelText("Derived lanes pagination");
    fireEvent.click(within(pager).getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 11–20 of 34")).toBeInTheDocument();
    expect(location()).toBe("/service-story/checkout-service?tab=lanes&limit=10&offset=10");

    fireEvent.change(screen.getByLabelText("Lane filter"), { target: { value: "downstream" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(await screen.findByText("Showing 1–10 of 30")).toBeInTheDocument();
    expect(location()).toBe("/service-story/checkout-service?tab=lanes&limit=10&lane=downstream");

    fireEvent.change(screen.getByLabelText("Lane list"), { target: { value: "edges" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(await screen.findByText("Showing 1–10 of 33")).toBeInTheDocument();
    expect(screen.getAllByText("CONSUMED_BY").length).toBeGreaterThan(0);

    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    expect(await screen.findByText("Showing 1–25 of 34")).toBeInTheDocument();
    expect(paths).toEqual([STORY, DERIVE]);
  });
});

describe("Router-free rendering", () => {
  it("loads, switches tabs, and reloads without a Router", async () => {
    const { client, paths } = fakeClient();
    const model = modelFromSnapshot(emptySnapshot("live"));
    render(<ServiceEvidenceGraphPage client={client} model={model} onOpenService={vi.fn()} />);

    expect(screen.queryByRole("tablist")).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Service name"), {
      target: { value: "checkout-service" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Show evidence graph" }));
    await waitFor(() => expect(paths).toEqual([STORY, DERIVE]));

    fireEvent.click(await screen.findByRole("tab", { name: "Context & Instances" }));
    expect(await screen.findByText("Showing 1–25 of 50")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Showing 26–50 of 50")).toBeInTheDocument();
    expect(paths).toEqual([STORY, DERIVE, CONTEXT]);
  });
});
