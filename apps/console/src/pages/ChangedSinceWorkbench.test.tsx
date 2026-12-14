// pages/ChangedSinceWorkbench.test.tsx
// Workbench, pagination, recovery, lazy-tab isolation, keyboard navigation,
// and standalone router-free rendering tests for /changed-since (#12821).

import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { ChangedSincePage } from "./ChangedSincePage";
import type { EshuApiClient } from "../api/client";
import {
  buildDemoGenerationLifecycleResponse,
  buildDemoRepositoryChangedSinceResponse,
  buildDemoServiceChangedSinceResponse,
} from "../api/demoChangedSinceFixtures";
import { EshuEnvelopeError } from "../api/envelope";
import type { RepoListItem } from "../api/repoCatalog";

const repositories: readonly RepoListItem[] = [
  {
    groupKey: "sample",
    groupKind: "product",
    groupReason: "test fixture",
    groupSource: "fixture",
    groupTruth: "exact",
    id: "repository:checkout-service",
    isDependency: false,
    name: "checkout-service",
    remoteUrl: "",
    repoSlug: "sample/checkout-service",
  },
];

function wrap(data: unknown, capability: string) {
  return {
    data,
    error: null,
    truth: {
      basis: "semantic_facts",
      capability,
      freshness: { state: "fresh" },
      level: "exact",
      profile: "production",
    },
  };
}

function wireFixtureClient(calls: string[]): EshuApiClient {
  return {
    get: vi.fn(async (path: string) => {
      calls.push(path);
      const url = new URL(path, "http://localhost");
      if (url.pathname === "/api/v0/freshness/generations") {
        const verdict = buildDemoGenerationLifecycleResponse(url.searchParams);
        if (!verdict.ok) throw new Error(verdict.detail);
        return wrap(verdict.data, verdict.capability);
      }
      if (url.pathname === "/api/v0/freshness/changed-since") {
        const verdict = buildDemoRepositoryChangedSinceResponse(url.searchParams);
        if (!verdict.ok) throw new Error(verdict.detail);
        return wrap(verdict.data, verdict.capability);
      }
      if (url.pathname === "/api/v0/freshness/services/changed-since") {
        const verdict = buildDemoServiceChangedSinceResponse(url.searchParams);
        if (!verdict.ok) throw new Error(verdict.detail);
        return wrap(verdict.data, verdict.capability);
      }
      throw new Error(`unexpected path: ${path}`);
    }),
  } as unknown as EshuApiClient;
}

describe("ChangedSincePage workbench invariants", () => {
  it("issues zero inactive-tab requests when Generation Delta or Service Changes is active", async () => {
    const tab1Calls: string[] = [];
    const first = render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?mode=repository&repository=repository%3Acheckout-service&since_generation_id=gen-checkout-011",
        ]}
      >
        <ChangedSincePage client={wireFixtureClient(tab1Calls)} repositories={repositories} />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("changed-since-delta-tab")).toBeInTheDocument();
    await waitFor(() =>
      expect(tab1Calls.some((path) => path.startsWith("/api/v0/freshness/changed-since"))).toBe(
        true,
      ),
    );
    expect(
      tab1Calls.some((path) => path.startsWith("/api/v0/freshness/services/changed-since")),
    ).toBe(false);
    first.unmount();

    const tab2Calls: string[] = [];
    render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?tab=service&mode=service&service_id=checkout-service&since_generation_id=svc-gen-checkout-001",
        ]}
      >
        <ChangedSincePage client={wireFixtureClient(tab2Calls)} repositories={repositories} />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("changed-since-service-tab")).toBeInTheDocument();
    await waitFor(() =>
      expect(
        tab2Calls.some((path) => path.startsWith("/api/v0/freshness/services/changed-since")),
      ).toBe(true),
    );
    expect(tab2Calls.some((path) => path.startsWith("/api/v0/freshness/generations"))).toBe(false);
    expect(tab2Calls.some((path) => path.startsWith("/api/v0/freshness/changed-since"))).toBe(
      false,
    );
  });

  it("supports 2-hop server pagination (Previous/Next) on delta rows, generation picker, and service changes", async () => {
    const calls: string[] = [];
    render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?mode=repository&repository=repository%3Acheckout-service&since_generation_id=gen-checkout-011",
        ]}
      >
        <ChangedSincePage client={wireFixtureClient(calls)} repositories={repositories} />
      </MemoryRouter>,
    );

    // Page 1 of Delta shows delta_01.ts and honest truncation disclosure.
    expect(await screen.findByText("src/handlers/delta_01.ts")).toBeInTheDocument();
    expect(screen.getByText("truncated window")).toBeInTheDocument();

    const deltaNav = screen.getByRole("navigation", { name: "Generation delta pagination" });
    expect(within(deltaNav).getByRole("button", { name: "Previous" })).toBeDisabled();
    fireEvent.click(within(deltaNav).getByRole("button", { name: "Next" }));

    // Page 2 of Delta shows delta_26.ts and disables Next at terminal page.
    expect(await screen.findByText("src/handlers/delta_26.ts")).toBeInTheDocument();
    expect(
      calls.some((path) => path.includes("/freshness/changed-since") && path.includes("offset=25")),
    ).toBe(true);
    const deltaNavPage2 = screen.getByRole("navigation", { name: "Generation delta pagination" });
    expect(within(deltaNavPage2).getByRole("button", { name: "Next" })).toBeDisabled();

    // Previous returns to page 1.
    fireEvent.click(within(deltaNavPage2).getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("src/handlers/delta_01.ts")).toBeInTheDocument();

    // Bounded Generation Lifecycle picker pagination (default limit=10, NOT 500!).
    expect(
      calls.some((path) => path.includes("/freshness/generations") && path.includes("limit=10")),
    ).toBe(true);
    expect(calls.some((path) => path.includes("limit=500"))).toBe(false);
    const genNav = screen.getByRole("navigation", { name: "Generation lifecycle pagination" });
    fireEvent.click(within(genNav).getByRole("button", { name: "Next" }));
    expect(await screen.findByText("gen-checkout-002")).toBeInTheDocument();
    expect(
      calls.some((path) => path.includes("/freshness/generations") && path.includes("offset=10")),
    ).toBe(true);

    // Selecting a baseline directly from the generation picker updates the comparison.
    const genRow = screen.getByText("gen-checkout-002").closest("tr") as HTMLElement;
    fireEvent.click(within(genRow).getByRole("button", { name: "Use baseline" }));
    await waitFor(() =>
      expect(
        calls.some(
          (path) =>
            path.startsWith("/api/v0/freshness/changed-since") &&
            path.includes("since_generation_id=gen-checkout-002"),
        ),
      ).toBe(true),
    );

    // Switch to Tab 2 (Service Changes) and verify 2-hop pagination there as well.
    fireEvent.click(screen.getByRole("tab", { name: "Service Changes" }));
    const serviceInput = await screen.findByLabelText("Service ID");
    fireEvent.change(serviceInput, { target: { value: "checkout-service" } });
    fireEvent.change(screen.getByLabelText("Since generation"), {
      target: { value: "svc-gen-checkout-001" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load changes" }));

    expect(await screen.findByText("checkout-service:endpoint:route_01")).toBeInTheDocument();
    const svcNav = screen.getByRole("navigation", { name: "Service changes pagination" });
    fireEvent.click(within(svcNav).getByRole("button", { name: "Next" }));
    expect(await screen.findByText("checkout-service:endpoint:route_26")).toBeInTheDocument();
    expect(
      calls.some(
        (path) => path.includes("/freshness/services/changed-since") && path.includes("offset=25"),
      ),
    ).toBe(true);
  });

  it("clears stale rows on error and recovers cleanly on Retry", async () => {
    let failOffset25 = true;
    const get = vi.fn(async (path: string) => {
      const url = new URL(path, "http://localhost");
      if (url.pathname === "/api/v0/freshness/generations") {
        const verdict = buildDemoGenerationLifecycleResponse(url.searchParams);
        if (!verdict.ok) throw new Error(verdict.detail);
        return wrap(verdict.data, verdict.capability);
      }
      if (url.pathname === "/api/v0/freshness/changed-since") {
        if (url.searchParams.get("offset") === "25" && failOffset25) {
          throw new Error("delta backend timeout");
        }
        const verdict = buildDemoRepositoryChangedSinceResponse(url.searchParams);
        if (!verdict.ok) throw new Error(verdict.detail);
        return wrap(verdict.data, verdict.capability);
      }
      throw new Error(`unexpected path: ${path}`);
    });

    render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?mode=repository&repository=repository%3Acheckout-service&since_generation_id=gen-checkout-011",
        ]}
      >
        <ChangedSincePage
          client={{ get } as unknown as EshuApiClient}
          repositories={repositories}
        />
      </MemoryRouter>,
    );

    expect(await screen.findByText("src/handlers/delta_01.ts")).toBeInTheDocument();
    const deltaNav = screen.getByRole("navigation", { name: "Generation delta pagination" });
    fireEvent.click(within(deltaNav).getByRole("button", { name: "Next" }));

    // Error alert appears AND stale page-1 rows are cleared!
    expect(await screen.findByRole("alert")).toHaveTextContent("delta backend timeout");
    expect(screen.queryByText("src/handlers/delta_01.ts")).not.toBeInTheDocument();

    // Retry recovers page 2.
    failOffset25 = false;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("src/handlers/delta_26.ts")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("offers clickable scope disambiguation on 409 ambiguous service lineage errors", async () => {
    const calls: string[] = [];
    const get = vi.fn(async (path: string) => {
      calls.push(path);
      const url = new URL(path, "http://localhost");
      if (!url.searchParams.get("scope_id")) {
        throw new EshuEnvelopeError({
          code: "ambiguous",
          details: {
            scope_ids: [
              "git-repository-scope:sample/checkout-service",
              "git-repository-scope:sample/checkout-legacy",
            ],
          },
          message: "service_id has lineage in more than one ingestion scope",
        });
      }
      const verdict = buildDemoServiceChangedSinceResponse(url.searchParams);
      if (!verdict.ok) throw new Error(verdict.detail);
      return wrap(verdict.data, verdict.capability);
    });

    render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?tab=service&mode=service&service_id=checkout-service&since_generation_id=svc-gen-checkout-001",
        ]}
      >
        <ChangedSincePage client={{ get } as unknown as EshuApiClient} />
      </MemoryRouter>,
    );

    const scopeBtn = await screen.findByRole("button", {
      name: "git-repository-scope:sample/checkout-service",
    });
    fireEvent.click(scopeBtn);

    expect(await screen.findByText("owner:checkout-service:team-commerce")).toBeInTheDocument();
    expect(
      calls.some((path) =>
        path.includes("scope_id=git-repository-scope%3Asample%2Fcheckout-service"),
      ),
    ).toBe(true);
  });

  it("renders standalone without a Router and uses plain anchor links", async () => {
    const calls: string[] = [];
    render(<ChangedSincePage client={wireFixtureClient(calls)} repositories={repositories} />);

    expect(screen.getByRole("heading", { name: "Changed Since" })).toBeInTheDocument();
    expect(await screen.findByText("src/handlers/delta_01.ts")).toBeInTheDocument();
    const link = screen.getByRole("link", { name: "Open blast radius" });
    expect(link.tagName).toBe("A");
    expect(link).toHaveAttribute(
      "href",
      "/impact?kind=repository&target=repository%3Acheckout-service",
    );
  });

  it("supports keyboard tab navigation with ArrowRight, ArrowLeft, Home, and End", async () => {
    render(
      <MemoryRouter initialEntries={["/changed-since"]}>
        <ChangedSincePage repositories={repositories} />
      </MemoryRouter>,
    );

    const deltaTab = screen.getByRole("tab", { name: "Generation Delta" });
    const serviceTab = screen.getByRole("tab", { name: "Service Changes" });
    const packetTab = screen.getByRole("tab", { name: "Packet Comparison" });

    expect(deltaTab).toHaveAttribute("aria-selected", "true");

    fireEvent.keyDown(deltaTab, { key: "ArrowRight" });
    expect(await screen.findByTestId("changed-since-service-tab")).toBeInTheDocument();
    expect(serviceTab).toHaveAttribute("aria-selected", "true");

    fireEvent.keyDown(serviceTab, { key: "End" });
    expect(await screen.findByTestId("changed-since-packet-tab")).toBeInTheDocument();
    expect(packetTab).toHaveAttribute("aria-selected", "true");

    fireEvent.keyDown(packetTab, { key: "ArrowLeft" });
    await waitFor(() => expect(serviceTab).toHaveAttribute("aria-selected", "true"));

    fireEvent.keyDown(serviceTab, { key: "Home" });
    await waitFor(() => expect(deltaTab).toHaveAttribute("aria-selected", "true"));
  });
});
