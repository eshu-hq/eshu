// pages/deadCode/DeadCodeWorkbench.test.tsx
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { demoDeadCodeResponse } from "../../api/demoDeadCodeFixtures";
import { demoModel } from "../../console/demoModel";
import { readyRepositoryCatalog } from "../../repositoryCatalogLifecycle";
import { DeadCodePage } from "../DeadCodePage";

function mockDeadCodeClient() {
  const calls: Array<{ readonly body: Record<string, unknown>; readonly path: string }> = [];
  const post = vi.fn(async (path: string, body: Record<string, unknown>) => {
    calls.push({ body, path });
    const res = demoDeadCodeResponse(path, body);
    if (!res) {
      return { data: null, error: { code: "not_found", message: "unknown route" }, truth: null };
    }
    if (!res.ok) {
      return { data: null, error: { code: "invalid_argument", message: res.detail }, truth: null };
    }
    return {
      data: res.data,
      error: null,
      truth: {
        capability: res.capability,
        freshness: { state: "fresh" },
        level: "derived",
        profile: "production",
      },
    };
  });
  return { calls, client: { get: vi.fn(), post } as unknown as EshuApiClient, post };
}

const CATALOG = readyRepositoryCatalog([
  {
    groupKey: "",
    groupKind: "",
    groupReason: "",
    groupSource: "",
    groupTruth: "",
    id: "repository:checkout-service",
    isDependency: false,
    name: "checkout-service",
    remoteUrl: "",
    repoSlug: "sample/checkout-service",
  },
]);

describe("DeadCodePage 3-tab workbench", () => {
  it("issues ZERO requests for inactive tabs and supports roving tabindex keyboard navigation", async () => {
    const { calls, client } = mockDeadCodeClient();
    render(
      <MemoryRouter initialEntries={["/dead-code"]}>
        <DeadCodePage
          client={client}
          model={{ ...demoModel, findings: [], source: "live" }}
          repositoryCatalog={CATALOG}
        />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Unreferenced symbol legacyDiscount")).toBeInTheDocument();
    expect(calls.every((c) => c.path === "/api/v0/code/dead-code")).toBe(true);
    expect(calls.some((c) => c.path.includes("/cross-repo"))).toBe(false);
    expect(calls.some((c) => c.path.includes("/investigate"))).toBe(false);

    const tabs = screen.getAllByRole("tab");
    expect(tabs).toHaveLength(3);
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
    expect(tabs[0]).toHaveAttribute("tabindex", "0");
    expect(tabs[1]).toHaveAttribute("tabindex", "-1");

    const firstTab = tabs[0];
    if (firstTab) fireEvent.keyDown(firstTab, { key: "ArrowRight" });
    expect(await screen.findByTestId("dead-code-cross-repo-tab")).toBeInTheDocument();
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");

    const secondTab = tabs[1];
    if (secondTab) fireEvent.keyDown(secondTab, { key: "End" });
    expect(await screen.findByTestId("dead-code-investigation-tab")).toBeInTheDocument();
    expect(tabs[2]).toHaveAttribute("aria-selected", "true");

    const thirdTab = tabs[2];
    if (thirdTab) fireEvent.keyDown(thirdTab, { key: "Home" });
    expect(await screen.findByTestId("dead-code-scan-tab")).toBeInTheDocument();
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
  });

  it("loads Cross-Repo Liveness tab with consumer coverage, inspector, and handles-to-full switch", async () => {
    const { calls, client } = mockDeadCodeClient();
    render(
      <MemoryRouter
        initialEntries={["/dead-code?tab=cross-repo&repo_id=repository:checkout-service"]}
      >
        <DeadCodePage
          client={client}
          model={{ ...demoModel, findings: [], source: "live" }}
          repositoryCatalog={CATALOG}
        />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("dead-code-cross-repo-tab")).toBeInTheDocument();
    expect(await screen.findByTestId("dead-code-consumer-coverage")).toBeInTheDocument();
    expect(await screen.findByText("applyLegacyPromoFallback")).toBeInTheDocument();

    // Inactive tabs must NOT be queried.
    expect(calls.every((c) => c.path === "/api/v0/code/dead-code/cross-repo")).toBe(true);
    expect(calls[0]?.body.evidence_detail).toBe("handles");

    fireEvent.click(screen.getByRole("button", { name: /applyLegacyPromoFallback/ }));
    expect(await screen.findByTestId("dead-code-cross-repo-inspector")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Switch to full evidence" }));
    await waitFor(() => expect(calls.some((c) => c.body.evidence_detail === "full")).toBe(true));
  });

  it("loads Investigation Packet tab with policy disclosure, inspector, and cross-repo handoff", async () => {
    const { calls, client } = mockDeadCodeClient();
    render(
      <MemoryRouter initialEntries={["/dead-code?tab=investigate"]}>
        <DeadCodePage
          client={client}
          model={{ ...demoModel, findings: [], source: "live" }}
          repositoryCatalog={CATALOG}
        />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("dead-code-investigation-tab")).toBeInTheDocument();
    expect(await screen.findByText("reconcileBatchV1")).toBeInTheDocument();
    expect(calls.every((c) => c.path === "/api/v0/code/dead-code/investigate")).toBe(true);

    fireEvent.click(screen.getByText(/Root policy, language maturity/));
    expect(screen.getByText("go: derived")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /reconcileBatchV1/ }));
    expect(await screen.findByTestId("dead-code-investigation-inspector")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Check cross-repo liveness" }));
    expect(await screen.findByTestId("dead-code-cross-repo-tab")).toBeInTheDocument();
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.path === "/api/v0/code/dead-code/cross-repo" &&
            c.body.repo_id === "repository:ledger-service",
        ),
      ).toBe(true),
    );
  });

  it("renders safely standalone without a surrounding Router, including Cross-Repo and Investigation inspectors", async () => {
    const { client } = mockDeadCodeClient();
    const repoCatalog = readyRepositoryCatalog([
      {
        groupKey: "sample",
        groupKind: "product",
        groupReason: "demo",
        groupSource: "demo_fixture",
        groupTruth: "exact",
        id: "repository:checkout-service",
        isDependency: false,
        name: "checkout-service",
        remoteUrl: "",
        repoSlug: "sample/checkout-service",
      },
    ]);
    render(
      <DeadCodePage
        client={client}
        model={{ ...demoModel, findings: [] }}
        repositoryCatalog={repoCatalog}
      />,
    );
    expect(screen.getByRole("tablist", { name: "Dead-code workbench views" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Cross-Repo Liveness" }));
    fireEvent.click(await screen.findByRole("button", { name: /legacyDiscount/ }));
    expect(await screen.findByTestId("dead-code-cross-repo-inspector")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open code graph" })).toHaveAttribute(
      "href",
      expect.stringContaining("/code-graph"),
    );
    expect(screen.getByRole("link", { name: "Open source" })).toHaveAttribute(
      "href",
      expect.stringContaining("/repositories/"),
    );

    fireEvent.click(screen.getByRole("tab", { name: "Investigation Packet" }));
    fireEvent.click(await screen.findByRole("button", { name: /reconcileBatchV1/ }));
    expect(await screen.findByTestId("dead-code-investigation-inspector")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Open code graph" })).toHaveAttribute(
      "href",
      expect.stringContaining("/code-graph"),
    );
  });

  it("maps human repository searches to canonical IDs in Cross-Repo and Investigation pickers and guards CSS imports", async () => {
    for (const file of ["DeadCodeCrossRepoTab.tsx", "DeadCodeInvestigationTab.tsx"]) {
      const src = readFileSync(resolve(__dirname, file), "utf8");
      expect(src).toMatch(
        /^import\s+["']\.\.\/\.\.\/components\/studio\/studioPrimitives\.css["'];/m,
      );
    }

    const { calls, client } = mockDeadCodeClient();
    const multiCatalog = readyRepositoryCatalog([
      ...CATALOG.repositories,
      {
        groupKey: "",
        groupKind: "",
        groupReason: "",
        groupSource: "",
        groupTruth: "",
        id: "repository:payments-web",
        isDependency: false,
        name: "payments-web",
        remoteUrl: "",
        repoSlug: "sample/payments-web",
      },
    ]);

    render(
      <MemoryRouter initialEntries={["/dead-code?tab=cross-repo"]}>
        <DeadCodePage
          client={client}
          model={{ ...demoModel, findings: [], source: "live" }}
          repositoryCatalog={multiCatalog}
        />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("dead-code-cross-repo-tab")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Cross-repo liveness posture" })).toBeInTheDocument();

    const producerPicker = screen.getByRole("combobox", { name: "Cross-repo producer repository" });
    fireEvent.focus(producerPicker);
    fireEvent.change(producerPicker, { target: { value: "payments-web" } });

    const consumersPicker = screen.getByRole("combobox", { name: "Consumer repositories" });
    fireEvent.focus(consumersPicker);
    fireEvent.change(consumersPicker, { target: { value: "checkout-service" } });
    fireEvent.keyDown(consumersPicker, { key: "Enter" });
    expect(screen.getByRole("button", { name: "Remove checkout-service" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.path === "/api/v0/code/dead-code/cross-repo" &&
            c.body.repo_id === "repository:payments-web" &&
            Array.isArray(c.body.consumer_repo_ids) &&
            c.body.consumer_repo_ids.includes("repository:checkout-service"),
        ),
      ).toBe(true),
    );

    // Switch to Investigation Packet tab: visible label "Repository (optional)" matches combobox name
    // and typing a human name + clicking Apply filters (no Enter) resolves to canonical repo_id.
    fireEvent.click(screen.getByRole("tab", { name: "Investigation Packet" }));
    expect(await screen.findByTestId("dead-code-investigation-tab")).toBeInTheDocument();
    const invRepoPicker = screen.getByRole("combobox", { name: "Repository (optional)" });
    fireEvent.focus(invRepoPicker);
    fireEvent.change(invRepoPicker, { target: { value: "payments-web" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.path === "/api/v0/code/dead-code/investigate" &&
            c.body.repo_id === "repository:payments-web",
        ),
      ).toBe(true),
    );
  });

  it("replaces zeroed summary tiles with em-dash unavailable posture when Tab 1 scan fails", async () => {
    const client = {
      get: vi.fn(),
      post: vi.fn(async () => {
        throw new Error("backend_unavailable: dead-code compute is not configured");
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/dead-code"]}>
        <DeadCodePage client={client} model={{ ...demoModel, findings: [], source: "live" }} />
      </MemoryRouter>,
    );

    expect(
      await screen.findByText(
        "Failed to load: backend_unavailable: dead-code compute is not configured",
      ),
    ).toBeInTheDocument();
    expect(
      screen.getAllByText(/backend_unavailable: dead-code compute is not configured/),
    ).toHaveLength(1);
    expect(screen.getByText("Candidates shown").closest(".stat-tile")).toHaveTextContent("—");
    expect(screen.getByText("Est. LOC shown").closest(".stat-tile")).toHaveTextContent("—");
    expect(screen.getByText("High confidence shown").closest(".stat-tile")).toHaveTextContent("—");
    const repoTile = screen.getByRole("button", { name: "Show repository breakdown" });
    expect(repoTile).toBeDisabled();
    expect(repoTile).toHaveTextContent("—");
    expect(screen.getByText("Candidates unavailable")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Dead-code candidates table" })).toHaveAttribute(
      "tabindex",
      "0",
    );
  });
});
