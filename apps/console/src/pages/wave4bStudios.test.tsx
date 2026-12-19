import { render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { AskPage } from "./AskPage";
import { ContentSearchPage } from "./ContentSearchPage";
import { DashboardPage } from "./DashboardPage";
import { repoItem } from "./dashboardPageTestSupport";
import { GuidedQuestionsPage } from "./GuidedQuestionsPage";
import { SemanticSearchPage } from "./SemanticSearchPage";
import type { EshuApiClient } from "../api/client";
import type { SourceState } from "../components/SourceControls";
import { demoModel } from "../console/demoModel";
import { emptyConsoleModel, emptySnapshot, modelFromSnapshot } from "../console/liveModel";

function connectedSource(overrides: Partial<SourceState> = {}): SourceState {
  return {
    base: "https://eshu.example/api/",
    key: "shared",
    mode: "private",
    status: "connected",
    msg: "",
    ...overrides,
  };
}

describe("Wave 4B Discovery & Overview Studios", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("renders AskPage studio header and honest idle Bento posture", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            data: { state: "available", reason: "", provider_configured: true },
            error: null,
            truth: null,
          }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        ),
      ),
    );

    render(
      <MemoryRouter>
        <AskPage source={connectedSource()} />
      </MemoryRouter>,
    );

    const posture = await screen.findByRole("region", { name: "Ask Eshu posture" });
    expect(screen.getByText("DISCOVERY · ASK")).toBeInTheDocument();
    expect(within(posture).getByText("Reasoning steps")).toBeInTheDocument();
    expect(within(posture).getByText("—")).toBeInTheDocument();
    expect(within(posture).getByText("Ready")).toBeInTheDocument();
  });

  it("renders GuidedQuestionsPage studio header and honest em-dashes when unavailable", async () => {
    const client = {
      get: vi.fn().mockRejectedValue(new Error("HTTP 503")),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter>
        <GuidedQuestionsPage client={client} source={connectedSource()} />
      </MemoryRouter>,
    );

    await screen.findByText("Unavailable");
    const posture = screen.getByRole("region", { name: "Guided questions posture" });
    expect(screen.getByText("DISCOVERY · PLAYBOOKS")).toBeInTheDocument();
    expect(within(posture).getAllByText("—")).toHaveLength(3);
  });

  it("renders ContentSearchPage studio header and honest disconnected Bento posture", () => {
    render(
      <MemoryRouter>
        <ContentSearchPage />
      </MemoryRouter>,
    );

    const posture = screen.getByRole("region", { name: "File content search posture" });
    expect(screen.getByText("DISCOVERY · CONTENT")).toBeInTheDocument();
    expect(within(posture).getByText("Matches shown")).toBeInTheDocument();
    expect(within(posture).getByText("Coverage")).toBeInTheDocument();
    expect(within(posture).getByText("disconnected")).toBeInTheDocument();
    expect(within(posture).getAllByText("—")).toHaveLength(2);
  });

  it("renders SemanticSearchPage studio header and honest disconnected Bento posture", () => {
    render(
      <MemoryRouter>
        <SemanticSearchPage />
      </MemoryRouter>,
    );

    const posture = screen.getByRole("region", { name: "Semantic search posture" });
    expect(screen.getByText("DISCOVERY · SEMANTIC")).toBeInTheDocument();
    expect(within(posture).getByText("Results")).toBeInTheDocument();
    expect(within(posture).getByText("disconnected")).toBeInTheDocument();
    expect(within(posture).getAllByText("—")).toHaveLength(3);
  });

  it("renders DashboardPage honest Loading and Unavailable posture without fake zeros", () => {
    const { rerender } = render(
      <MemoryRouter>
        <DashboardPage model={emptyConsoleModel("loading")} />
      </MemoryRouter>,
    );

    expect(screen.getByText("Loading")).toBeInTheDocument();
    expect(screen.queryByText("Live graph")).not.toBeInTheDocument();
    let posture = screen.getByRole("region", { name: "Overview posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
    expect(within(posture).getByText("loading runtime summary")).toBeInTheDocument();

    rerender(
      <MemoryRouter>
        <DashboardPage model={emptyConsoleModel("unavailable")} />
      </MemoryRouter>,
    );

    expect(screen.getByText("Unavailable")).toBeInTheDocument();
    expect(screen.queryByText("Live graph")).not.toBeInTheDocument();
    posture = screen.getByRole("region", { name: "Overview posture" });
    expect(within(posture).getAllByText("—")).toHaveLength(4);
    expect(within(posture).getByText("runtime summary unavailable")).toBeInTheDocument();
  });

  it("renders ContentSearchPage truncated catalog posture honestly", () => {
    render(
      <MemoryRouter>
        <ContentSearchPage
          client={{ get: vi.fn(), post: vi.fn() } as unknown as EshuApiClient}
          repositoryCatalog={{
            kind: "ready",
            completeness: "truncated",
            repositories: [repoItem("repository:r_1", "repo-a")],
            warning: "",
          }}
        />
      </MemoryRouter>,
    );

    const posture = screen.getByRole("region", { name: "File content search posture" });
    expect(within(posture).getByText("1+ authorized (truncated)")).toBeInTheDocument();
  });

  it("renders DashboardPage live model with honest unavailable graph metrics", () => {
    render(
      <MemoryRouter>
        <DashboardPage model={modelFromSnapshot(emptySnapshot("live"))} />
      </MemoryRouter>,
    );

    expect(screen.getByText("Live graph")).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Overview posture" });
    expect(within(posture).getByText("Graph nodes")).toBeInTheDocument();
    expect(within(posture).getByText("Relationships")).toBeInTheDocument();
    expect(within(posture).getAllByText("—")).toHaveLength(2);
  });

  it("renders DashboardPage studio header with Demo badge on demo model", () => {
    render(
      <MemoryRouter>
        <DashboardPage model={demoModel} />
      </MemoryRouter>,
    );

    expect(screen.getByText("Overview Dashboard")).toBeInTheDocument();
    expect(screen.getByText("Demo")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Overview posture" })).toBeInTheDocument();
  });
});
