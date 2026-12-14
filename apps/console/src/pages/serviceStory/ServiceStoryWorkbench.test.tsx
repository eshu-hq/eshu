import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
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
    fireEvent.keyDown(screen.getByRole("tab", { name: "Story & Evidence Graph" }), {
      key: "Home",
    });
    // The story tab remounted and re-fetched; let it settle so no state update
    // lands after the test and trips React's act() warning.
    expect((await screen.findAllByText("consumer-app-01")).length).toBeGreaterThan(0);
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
    const banner = screen.getByTestId("service-story-context-trunc");
    expect(banner).toHaveTextContent(
      "The server cut Instances, Dependents at 50 rows each; those totals are the exact pre-cut counts.",
    );
    expect(banner).not.toHaveTextContent(/lower bound/);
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

  it("says an upstream read bound makes counts lower bounds, not exact pre-cut totals", async () => {
    const { client, setContext } = fakeClient();
    setContext({
      consumer_repositories: [{ repo_id: "repo:c-1", repository: "c-1" }],
      consumer_repositories_truncated: true,
      dependents: Array.from({ length: 25 }, (_, i) => ({
        repo_id: `repo:d-${i}`,
        repository: `d-${i}`,
      })),
      dependents_truncated: true,
      name: "checkout-service",
      partial_reasons: [],
      result_limits: {
        consumer_count: 1,
        dependent_count: 25,
        downstream_read_limit: 25,
        limit: 50,
        truncated: true,
      },
    });
    renderWorkbench("/service-story/checkout-service?tab=context&section=dependents", client);

    const banner = await screen.findByTestId("service-story-context-trunc");
    expect(banner).toHaveTextContent(
      "An upstream read bound was hit (downstream read limit 25 rows): Dependents, Consumer repositories rows and counts are lower bounds, not complete totals.",
    );
    expect(banner).toHaveTextContent(
      /Reasons: dependents_truncated, consumer_repositories_truncated/,
    );
    // No list was cut at the 50-row cap, so the exact-count claim must not appear.
    expect(banner).not.toHaveTextContent(/exact pre-cut counts/);
    expect(banner).not.toHaveTextContent(/cut .* at 50 rows/);
    expect(screen.getByText("25 rows (at least; upstream read bound hit)")).toBeInTheDocument();
  });

  it("reports both a 50-row list cut and an upstream bound without merging them", async () => {
    const { client, setContext } = fakeClient();
    setContext({
      dependents: Array.from({ length: 50 }, (_, i) => ({
        repo_id: `repo:d-${i}`,
        repository: `d-${i}`,
      })),
      dependents_truncated: true,
      name: "checkout-service",
      partial_reasons: ["dependents_truncated"],
      result_limits: { dependent_count: 80, downstream_read_limit: 25, limit: 50, truncated: true },
    });
    renderWorkbench("/service-story/checkout-service?tab=context&section=dependents", client);

    const banner = await screen.findByTestId("service-story-context-trunc");
    expect(banner).toHaveTextContent(/The server cut Dependents at 50 rows each/);
    expect(banner).not.toHaveTextContent(/exact pre-cut counts/i);
    expect(banner).toHaveTextContent(
      "An upstream read bound was hit (downstream read limit 25 rows): Dependents rows and counts are lower bounds",
    );
    expect(screen.getByText(/Showing 50 of at least 80/)).toBeInTheDocument();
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
  it("falls back to all lanes when the lane parameter is not a known lane", async () => {
    const { client } = fakeClient();
    renderWorkbench("/service-story/checkout-service?tab=lanes&lane=bogus", client);
    expect(await screen.findByText("Showing 1–25 of 34")).toBeInTheDocument();
    expect(screen.getByLabelText("Lane filter")).toHaveValue("all");
  });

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

  it("threads canonical serviceId into story and context requests when catalog matches uniquely", async () => {
    const { client, paths } = fakeClient();
    const snap = emptySnapshot("live");
    const base = modelFromSnapshot(snap);
    const model = {
      ...base,
      services: [
        {
          id: "workload:repository:r_1:checkout-service",
          name: "checkout-service",
          kind: "service",
          lang: "Go",
          repo: "checkout-service",
          status: "healthy",
          environments: [],
          truth: "exact" as const,
          freshness: "fresh" as const,
        },
      ],
    };
    render(
      <MemoryRouter initialEntries={["/service-story/checkout-service?tab=context"]}>
        <Routes>
          <Route
            element={
              <ServiceEvidenceGraphPage client={client} model={model} onOpenService={vi.fn()} />
            }
            path="/service-story/:serviceName"
          />
        </Routes>
      </MemoryRouter>,
    );

    await waitFor(() =>
      expect(paths).toContain(
        "/api/v0/services/workload%3Arepository%3Ar_1%3Acheckout-service/context",
      ),
    );
  });
});
