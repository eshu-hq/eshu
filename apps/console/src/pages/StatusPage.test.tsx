import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { StatusPage } from "./StatusPage";
import type { EshuApiClient } from "../api/client";

// The page joins three bounded status reads. The mock client answers each by
// path so the rendered hero %, the per-collector state badges + progress bars,
// and the live-refresh poll can be asserted without a live backend.
function statusClient(overrides?: { freshnessState?: string }): EshuApiClient {
  return {
    get: async (path: string) => {
      if (path.includes("/status/collector-readiness")) {
        return {
          data: {
            readiness: [
              {
                collector_kind: "git",
                display_name: "Git",
                instance_id: "git-1",
                claim_state: "claim_driven",
                promotion_state: "implemented",
              },
              {
                collector_kind: "sbom_attestation",
                display_name: "SBOM",
                instance_id: "sbom-1",
                promotion_state: "failed",
              },
              {
                collector_kind: "aws",
                display_name: "AWS Cloud",
                instance_id: "aws-1",
                promotion_state: "implemented",
              },
            ],
          },
          error: null,
          truth: {
            profile: "production",
            level: "exact",
            capability: "status.collector_readiness",
            freshness: { state: "fresh" },
          },
        };
      }
      if (path.includes("/status/freshness-causality")) {
        return {
          data: {
            state: overrides?.freshnessState ?? "building",
            generations: { active: 2, pending: 3, completed: 5, superseded: 0, failed: 0 },
            pending_projection: { outstanding: 12, dead_letter: 1, domains: 2 },
          },
          error: null,
          truth: null,
        };
      }
      throw new Error(`unexpected get ${path}`);
    },
    getJson: async (path: string) => {
      if (path.includes("/index-status")) {
        return {
          status: "indexing",
          repository_count: 900,
          queue: { outstanding: 200, in_flight: 10, succeeded: 800, dead_letter: 1 },
          coordinator: {
            collector_instances: [
              {
                instance_id: "git-1",
                collector_kind: "git",
                enabled: true,
                last_observed_at: new Date(Date.now() - 40000).toISOString(),
              },
              {
                instance_id: "sbom-1",
                collector_kind: "sbom_attestation",
                enabled: true,
                last_observed_at: new Date(Date.now() - 5000000).toISOString(),
              },
              {
                instance_id: "aws-1",
                collector_kind: "aws",
                enabled: true,
                last_observed_at: new Date(Date.now() - 60000).toISOString(),
              },
            ],
            collector_backpressure: [
              {
                collector_kind: "git",
                collector_instance_id: "git-1",
                pending: 34,
                claimed: 2,
                dead_letter: 0,
              },
              {
                collector_kind: "sbom_attestation",
                collector_instance_id: "sbom-1",
                pending: 8,
                dead_letter: 3,
              },
            ],
          },
        };
      }
      if (path.includes("/status/ingesters")) {
        return {
          ingesters: [{ name: "git-1", kind: "git", fact_count: 142900, health: "healthy" }],
        };
      }
      throw new Error(`unexpected getJson ${path}`);
    },
  } as unknown as EshuApiClient;
}

describe("StatusPage", () => {
  beforeEach(() => {
    vi.useRealTimers();
  });
  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
  });

  it("shows the loading state until the overview resolves", () => {
    const client = {
      get: () => new Promise(() => {}),
      getJson: () => new Promise(() => {}),
    } as unknown as EshuApiClient;
    render(<StatusPage client={client} />);
    expect(screen.getByText(/Loading status/i)).toBeInTheDocument();
  });

  it("renders the hero indexing percentage and the per-collector live-state table", async () => {
    const client = statusClient();
    const { container } = render(<StatusPage client={client} />);
    // Hero indexing percent is present.
    expect(await screen.findByText(/% indexed/i)).toBeInTheDocument();
    // The page gates wait for the loading marker to leave with the data.
    expect(container.querySelector("[data-page-loading]")).toBeNull();
    // The three collectors appear by display name in their table rows. The
    // collector glyph also renders short kind text (e.g. "Git"), so assert on
    // the row's <strong> display-name element specifically.
    expect(await screen.findByRole("cell", { name: /Git\b.*poll/i })).toBeInTheDocument();
    expect(screen.getByText("SBOM")).toBeInTheDocument();
    expect(screen.getByText("AWS Cloud")).toBeInTheDocument();
    // Catch-up classifications surface as readable labels.
    expect(screen.getAllByText(/Catching Up/i).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/Stalled/i).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/Up To Date/i).length).toBeGreaterThan(0);
  });

  it("renders progress bars for each collector row", async () => {
    const client = statusClient();
    render(<StatusPage client={client} />);
    await screen.findByText("SBOM");
    const bars = screen.getAllByRole("progressbar");
    // One hero ring + one per collector row (3).
    expect(bars.length).toBeGreaterThanOrEqual(4);
  });

  it("renders the pipeline / service state section", async () => {
    const client = statusClient();
    render(<StatusPage client={client} />);
    expect(await screen.findByText(/Pipeline/i)).toBeInTheDocument();
  });

  it("live-refreshes on an interval", async () => {
    const get = vi.fn(async (path: string) => {
      if (path.includes("/status/collector-readiness"))
        return { data: { readiness: [] }, error: null, truth: null };
      return {
        data: { state: "fresh", generations: {}, pending_projection: {} },
        error: null,
        truth: null,
      };
    });
    const getJson = vi.fn(async () => ({ coordinator: { collector_instances: [] } }));
    const client = { get, getJson } as unknown as EshuApiClient;
    render(<StatusPage client={client} pollMs={50} />);
    await waitFor(() => expect(get).toHaveBeenCalled());
    const firstCount = get.mock.calls.length;
    await waitFor(() => expect(get.mock.calls.length).toBeGreaterThan(firstCount), {
      timeout: 1000,
    });
  });

  it("does not blank to a spinner on subsequent refreshes — shows last-good data while in flight", async () => {
    // Track how many times the readiness endpoint is called so we can tell
    // when the second (refresh) cycle has started but not yet resolved.
    let readinessCallCount = 0;
    // Resolvers for each readiness call, so we can control when they complete.
    const readinessResolvers: Array<() => void> = [];

    const client: EshuApiClient = {
      get: async (path: string) => {
        if (path.includes("collector-readiness")) {
          readinessCallCount++;
          await new Promise<void>((resolve) => {
            readinessResolvers.push(resolve);
          });
          return { data: { readiness: [] }, error: null, truth: null };
        }
        if (path.includes("freshness-causality")) {
          return {
            data: {
              state: "fresh",
              generations: { active: 1, pending: 0 },
              pending_projection: { outstanding: 0, dead_letter: 0 },
            },
            error: null,
            truth: null,
          };
        }
        return { data: null, error: null, truth: null };
      },
      getJson: async () => ({
        coordinator: { collector_instances: [], collector_backpressure: [] },
      }),
    } as unknown as EshuApiClient;

    render(<StatusPage client={client} pollMs={50} />);

    // The first load fires immediately. Wait until the first readiness call is
    // pending, then resolve it so the first overview renders.
    await waitFor(() => expect(readinessCallCount).toBeGreaterThanOrEqual(1));
    readinessResolvers[0]?.();

    // Hero must now be visible (first load complete).
    await screen.findByText(/% indexed/i);
    expect(screen.queryByText(/Loading status/i)).toBeNull();

    // Wait for the second poll cycle to start (readiness called again).
    await waitFor(() => expect(readinessCallCount).toBeGreaterThanOrEqual(2), { timeout: 2000 });

    // While the second cycle's readiness is in-flight (not yet resolved),
    // the page must show last-good data — NOT a loading spinner.
    expect(screen.queryByText(/Loading status/i)).toBeNull();
    expect(screen.getByText(/% indexed/i)).toBeInTheDocument();

    // Resolve the second call to clean up.
    readinessResolvers[1]?.();
  });

  it("shows an explicit unavailable state when the source is down", async () => {
    const client = {
      get: async () => {
        throw new Error("offline");
      },
      getJson: async () => {
        throw new Error("offline");
      },
    } as unknown as EshuApiClient;
    render(<StatusPage client={client} />);
    expect(await screen.findByText(/unavailable/i)).toBeInTheDocument();
  });

  it("renders collector instance IDs alongside display names, filters by state/text, and toggles polling pause", async () => {
    const client = statusClient();
    render(<StatusPage client={client} pollMs={50000} />);

    expect(await screen.findByText("aws-1")).toBeInTheDocument();
    expect(screen.getByText("sbom-1")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Stalled (1)" }));
    expect(screen.getByText("sbom-1")).toBeInTheDocument();
    expect(screen.queryByText("aws-1")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "All (3)" }));
    fireEvent.change(screen.getByLabelText("Filter collectors"), { target: { value: "aws-1" } });
    expect(screen.getByText("aws-1")).toBeInTheDocument();
    expect(screen.queryByText("sbom-1")).not.toBeInTheDocument();

    const pauseBtn = screen.getByRole("button", { name: "Pause polling" });
    expect(pauseBtn).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(pauseBtn);
    expect(screen.getByRole("button", { name: "Resume polling" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
  });

  it("stops scheduled polls when paused, refreshes once on demand while paused, and resumes polling", async () => {
    vi.useFakeTimers();
    const get = vi.fn(async (path: string) => {
      if (path.includes("/status/collector-readiness")) {
        return { data: { readiness: [] }, error: null, truth: null };
      }
      return {
        data: { state: "fresh", generations: {}, pending_projection: {} },
        error: null,
        truth: null,
      };
    });
    const getJson = vi.fn(async () => ({ coordinator: { collector_instances: [] } }));
    const client = { get, getJson } as unknown as EshuApiClient;

    render(<StatusPage client={client} pollMs={1000} />);
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    const afterInitial = get.mock.calls.length;
    expect(afterInitial).toBeGreaterThan(0);

    // Pause stops scheduled ticks (even one already armed before Pause).
    fireEvent.click(screen.getByRole("button", { name: "Pause polling" }));
    await act(async () => {
      vi.advanceTimersByTime(5000);
      await Promise.resolve();
    });
    expect(get.mock.calls.length).toBe(afterInitial);

    // Refresh now while paused performs one cycle and stays paused.
    fireEvent.click(screen.getByRole("button", { name: "Refresh now" }));
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    const afterManual = get.mock.calls.length;
    expect(afterManual).toBeGreaterThan(afterInitial);
    await act(async () => {
      vi.advanceTimersByTime(5000);
      await Promise.resolve();
    });
    expect(get.mock.calls.length).toBe(afterManual);

    // Resume triggers an immediate refresh and re-arms scheduled ticks.
    fireEvent.click(screen.getByRole("button", { name: "Resume polling" }));
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    const afterResume = get.mock.calls.length;
    expect(afterResume).toBeGreaterThan(afterManual);
    await act(async () => {
      vi.advanceTimersByTime(1000);
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(get.mock.calls.length).toBeGreaterThan(afterResume);
  });

  it("wraps the Collectors status table in a keyboard-focusable horizontal scroll region", async () => {
    expect(readFileSync(resolve(__dirname, "StatusPage.tsx"), "utf8")).toMatch(
      /import\s+["']\.\/liveInventory\.css["'];/,
    );
    const styleEl = document.createElement("style");
    styleEl.textContent = readFileSync(resolve(__dirname, "liveInventory.css"), "utf8");
    document.head.appendChild(styleEl);
    try {
      render(<StatusPage client={statusClient()} pollMs={0} />);
      const region = await screen.findByRole("region", { name: "Collectors status table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(window.getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      styleEl.remove();
    }
  });
});
