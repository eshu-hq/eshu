// pages/ChangedSinceWorkbench.test.tsx
// Workbench, pagination, recovery, lazy-tab isolation, keyboard navigation,
// and standalone router-free rendering tests for /changed-since (#12821).

import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, useNavigate } from "react-router";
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

  it("re-discovers and loads Generation Delta after a delta -> service -> delta round trip", async () => {
    const calls: string[] = [];
    render(
      <MemoryRouter initialEntries={["/changed-since"]}>
        <ChangedSincePage client={wireFixtureClient(calls)} repositories={repositories} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("src/handlers/delta_01.ts")).toBeInTheDocument();

    // Switch delta -> service: repository since_generation_id must not leak into Service Changes.
    fireEvent.click(screen.getByRole("tab", { name: "Service Changes" }));
    expect(await screen.findByTestId("changed-since-service-tab")).toBeInTheDocument();
    expect(screen.getByLabelText<HTMLInputElement>("Since generation").value).toBe("");
    // No misleading catalog workload datalist on Service ID input.
    expect(screen.getByLabelText("Service ID").getAttribute("list")).toBeNull();
    expect(document.getElementById("changed-since-service-options")).toBeNull();

    // Return service -> delta: Generation Delta must reload data rather than landing empty.
    fireEvent.click(screen.getByRole("tab", { name: "Generation Delta" }));
    expect(await screen.findByTestId("changed-since-delta-tab")).toBeInTheDocument();
    expect(await screen.findByText("src/handlers/delta_01.ts")).toBeInTheDocument();
  });

  it("clamps out-of-range sample_limit query params to [1, 200] across all three tabs", async () => {
    const deltaCalls: string[] = [];
    const deltaView = render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?mode=repository&repository=repository%3Acheckout-service&since_generation_id=gen-checkout-011&sample_limit=500",
        ]}
      >
        <ChangedSincePage client={wireFixtureClient(deltaCalls)} repositories={repositories} />
      </MemoryRouter>,
    );
    await waitFor(() =>
      expect(
        deltaCalls.some(
          (path) =>
            path.startsWith("/api/v0/freshness/changed-since") && path.includes("sample_limit=200"),
        ),
      ).toBe(true),
    );
    deltaView.unmount();

    const serviceCalls: string[] = [];
    const serviceView = render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?tab=service&mode=service&service_id=checkout-service&since_generation_id=svc-gen-checkout-001&sample_limit=0",
        ]}
      >
        <ChangedSincePage client={wireFixtureClient(serviceCalls)} repositories={repositories} />
      </MemoryRouter>,
    );
    await waitFor(() =>
      expect(
        serviceCalls.some(
          (path) =>
            path.startsWith("/api/v0/freshness/services/changed-since") &&
            path.includes("sample_limit=1"),
        ),
      ).toBe(true),
    );
    serviceView.unmount();

    const packetCalls: string[] = [];
    render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?tab=packet&mode=repository&repository=repository%3Acheckout-service&since_generation_id=gen-checkout-011&sample_limit=500",
        ]}
      >
        <ChangedSincePage client={wireFixtureClient(packetCalls)} repositories={repositories} />
      </MemoryRouter>,
    );
    await waitFor(() =>
      expect(
        packetCalls.some(
          (path) =>
            path.startsWith("/api/v0/freshness/changed-since") && path.includes("sample_limit=200"),
        ),
      ).toBe(true),
    );
  });

  it("discloses capped scope_ids when 409 ambiguous service error sets details.truncated", async () => {
    const get = vi.fn(async () => {
      throw new EshuEnvelopeError({
        code: "ambiguous",
        details: {
          scope_ids: [
            "git-repository-scope:sample/checkout-service",
            "git-repository-scope:sample/checkout-legacy",
          ],
          truncated: true,
        },
        message: "service_id has lineage in more than one ingestion scope",
      });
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

    expect(await screen.findByText(/capped list of admitted scopes/i)).toBeInTheDocument();
  });

  it("ignores ambiguous scope updates from a superseded aborted service request", async () => {
    let rejectFirst!: (reason?: unknown) => void;
    let callCount = 0;
    const get = vi.fn(async () => {
      callCount += 1;
      if (callCount === 1) {
        return new Promise((_resolve, reject) => {
          rejectFirst = reject;
        });
      }
      throw new Error("second request timeout");
    });

    function ServiceSwitchHarness(): React.JSX.Element {
      const navigate = useNavigate();
      return (
        <>
          <button
            onClick={() => {
              void navigate(
                "/changed-since?tab=service&mode=service&service_id=checkout-service&since_generation_id=svc-gen-checkout-002",
              );
            }}
            type="button"
          >
            Supersede service query
          </button>
          <ChangedSincePage client={{ get } as unknown as EshuApiClient} />
        </>
      );
    }

    render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?tab=service&mode=service&service_id=checkout-service&since_generation_id=svc-gen-checkout-001",
        ]}
      >
        <ServiceSwitchHarness />
      </MemoryRouter>,
    );

    await waitFor(() => expect(get).toHaveBeenCalledTimes(1));

    // Supersede the first request with a second query that fails with a plain non-ambiguous error,
    // keeping the error block mounted so any leaked ambiguous scope buttons would render.
    fireEvent.click(screen.getByRole("button", { name: "Supersede service query" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("second request timeout");

    // Reject the aborted first request with a 409 ambiguous error; it must be ignored.
    await act(async () => {
      rejectFirst(
        new EshuEnvelopeError({
          code: "ambiguous",
          details: { scope_ids: ["stale-scope:1"], truncated: true },
          message: "stale ambiguous error",
        }),
      );
      await Promise.resolve();
    });

    expect(screen.queryByRole("button", { name: "stale-scope:1" })).not.toBeInTheDocument();
  });

  it("shows truth freshness detail on unavailable service delta without invented reason codes", async () => {
    const get = vi.fn(async () => ({
      data: {
        categories: [],
        current_active_generation_id: "",
        offset: 0,
        sample_limit: 25,
        scope_id: "git-repository-scope:sample/checkout-service",
        service_id: "checkout-service",
        since_generation_id: "svc-gen-checkout-001",
        unattributed: false,
        unavailable: true,
      },
      error: null,
      truth: {
        basis: "semantic_facts",
        capability: "freshness.service_changed_since",
        freshness: {
          detail:
            "the service has no current active materialization generation, so a changed-since diff cannot be computed yet",
          state: "unavailable",
        },
        level: "exact",
        profile: "production",
      },
    }));

    render(
      <MemoryRouter
        initialEntries={[
          "/changed-since?tab=service&mode=service&service_id=checkout-service&since_generation_id=svc-gen-checkout-001",
        ]}
      >
        <ChangedSincePage client={{ get } as unknown as EshuApiClient} />
      </MemoryRouter>,
    );

    expect(
      await screen.findByText(
        "the service has no current active materialization generation, so a changed-since diff cannot be computed yet",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText("no_active_generation")).not.toBeInTheDocument();
  });

  it("does not refetch /generations when baseline auto-selection sets since_generation_id", async () => {
    const calls: string[] = [];
    render(
      <MemoryRouter
        initialEntries={["/changed-since?mode=repository&repository=repository%3Acheckout-service"]}
      >
        <ChangedSincePage client={wireFixtureClient(calls)} repositories={repositories} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("src/handlers/delta_01.ts")).toBeInTheDocument();
    const generationCalls = calls.filter((path) =>
      path.startsWith("/api/v0/freshness/generations"),
    );
    expect(generationCalls).toHaveLength(1);
    expect(generationCalls[0]).toBe(
      "/api/v0/freshness/generations?repository=repository%3Acheckout-service&limit=10",
    );
  });

  it("truncates long generation IDs with a full title, keeps Use baseline nowrap, and applies self-contained horizontal scroll CSS", async () => {
    const css = readFileSync(resolve(__dirname, "./changedSincePage.css"), "utf8");
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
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

      expect(await screen.findByText("gen-checkout-012")).toBeInTheDocument();
      const region = screen.getByRole("region", { name: "Generation lifecycle table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(getComputedStyle(region).overflowX).toBe("auto");

      const genId = screen.getByText("gen-checkout-012");
      expect(genId).toHaveAttribute("title", "gen-checkout-012");
      expect(getComputedStyle(genId).textOverflow).toBe("ellipsis");

      const baselineBtn = within(region).getAllByRole("button", { name: "Use baseline" })[0];
      expect(getComputedStyle(baselineBtn).whiteSpace).toBe("nowrap");
    } finally {
      style.remove();
    }
  });
});
