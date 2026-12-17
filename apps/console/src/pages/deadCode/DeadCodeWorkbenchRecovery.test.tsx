// pages/deadCode/DeadCodeWorkbenchRecovery.test.tsx
// Verifies 2-hop Previous/Next offset-history pagination, stale-row clearing on
// failed refetch (resetDataOnReload: true), and offset-preserving Retry recovery
// across all three /dead-code tabs (#12806).

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { demoModel } from "../../console/demoModel";
import { DeadCodePage } from "../DeadCodePage";

function scanEnvelope(offset: number, nextOffset: number | null, symbol: string) {
  return {
    data: {
      analysis: { dead_code_language_maturity: { go: "derived" } },
      display_truncated: nextOffset !== null,
      limit: 2,
      next_offset: nextOffset,
      offset,
      pagination: {
        has_more: nextOffset !== null,
        limit: 2,
        next_args: nextOffset !== null ? { offset: nextOffset } : null,
        offset,
      },
      results: [
        {
          classification: "unused",
          entity_id: `fn:${symbol}`,
          file_path: `internal/${symbol}.go`,
          labels: ["Function"],
          language: "go",
          name: symbol,
          repo_id: "repository:ledger-service",
          repo_name: "ledger-service",
          start_line: 10,
        },
      ],
      truncated: nextOffset !== null,
    },
    error: null,
    truth: {
      capability: "code_quality.dead_code",
      freshness: { state: "fresh" },
      level: "derived",
      profile: "production",
    },
  };
}

function crossRepoEnvelope(offset: number, nextOffset: number | null, symbol: string) {
  return {
    data: {
      analysis: {},
      boundary_consumer_evidence: [],
      boundary_consumer_evidence_count: 0,
      bucket_counts: {
        dead: 1,
        live_by_consumer: 0,
        suppressed: 0,
        suppressed_truncated: false,
        unknown: 0,
      },
      candidate_buckets: {
        dead: [
          {
            classification: "dead",
            confidence_label: "medium",
            consumer_evidence: [],
            consumer_evidence_count: 0,
            consumer_evidence_source: "entity",
            entity_id: `fn:${symbol}`,
            file_path: `src/${symbol}.ts`,
            labels: ["Function"],
            language: "typescript",
            name: symbol,
            repo_id: "repository:checkout-service",
            repo_name: "checkout-service",
          },
        ],
        live_by_consumer: [],
        suppressed: [],
        unknown: [],
      },
      evidence_detail: "handles",
      limit: 2,
      next_offset: nextOffset,
      offset,
      pagination: {
        has_more: nextOffset !== null,
        limit: 2,
        next_args: nextOffset !== null ? { offset: nextOffset } : null,
        offset,
      },
      repo_id: "repository:checkout-service",
      truncated: nextOffset !== null,
    },
    error: null,
    truth: {
      capability: "code_quality.dead_code",
      freshness: { state: "fresh" },
      level: "derived",
      profile: "production",
    },
  };
}

function investigationEnvelope(offset: number, nextOffset: number | null, symbol: string) {
  return {
    data: {
      analysis: {},
      bucket_counts: { ambiguous: 0, cleanup_ready: 1, suppressed: 0, suppressed_truncated: false },
      candidate_buckets: {
        ambiguous: [],
        cleanup_ready: [
          {
            classification: "unused",
            entity_id: `fn:${symbol}`,
            file_path: `internal/${symbol}.go`,
            labels: ["Function"],
            language: "go",
            name: symbol,
            repo_id: "repository:ledger-service",
            repo_name: "ledger-service",
          },
        ],
        suppressed: [],
      },
      coverage: {
        active_candidates_seen: offset + 1,
        freshness_state: "content_index_available",
        scope_type: "whole_index",
      },
      exactness_blockers: {},
      language_maturity: { go: "derived" },
      limit: 2,
      next_offset: nextOffset,
      offset,
      pagination: {
        has_more: nextOffset !== null,
        limit: 2,
        next_args: nextOffset !== null ? { offset: nextOffset } : null,
        offset,
      },
      recommended_next_calls: [],
      root_policy: { generated_code_excluded: true, tests_excluded: true },
      truncated: nextOffset !== null,
    },
    error: null,
    truth: {
      capability: "code_quality.dead_code",
      freshness: { state: "fresh" },
      level: "derived",
      profile: "production",
    },
  };
}

describe("DeadCodePage pagination, stale-row reset, and Retry recovery", () => {
  it("supports 2-hop Previous/Next, clears stale rows on error, and recovers via offset-preserving Retry on Tab 1", async () => {
    let failOffset5 = true;
    const post = vi.fn(async (_path: string, body: Record<string, unknown>) => {
      const offset = typeof body.offset === "number" ? body.offset : 0;
      if (offset === 0) return scanEnvelope(0, 2, "scanHop0");
      if (offset === 2) return scanEnvelope(2, 5, "scanHop1");
      if (offset === 5) {
        if (failOffset5) {
          failOffset5 = false;
          throw new Error("temporary scan backend error");
        }
        return scanEnvelope(5, null, "scanHop2");
      }
      return scanEnvelope(offset, null, "unexpected");
    });
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/dead-code?limit=2"]}>
        <DeadCodePage client={client} model={{ ...demoModel, findings: [], source: "live" }} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("Unreferenced symbol scanHop0")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("Unreferenced symbol scanHop1")).toBeInTheDocument();

    // Hop 2 fails: stale scanHop1 row MUST be cleared while error alert renders.
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("temporary scan backend error");
    expect(screen.queryByText("Unreferenced symbol scanHop1")).not.toBeInTheDocument();

    // Retry preserves offset=5 and recovers scanHop2.
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Unreferenced symbol scanHop2")).toBeInTheDocument();

    // 2-hop Previous pops non-uniform offset history 5 -> 2 -> 0.
    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("Unreferenced symbol scanHop1")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("Unreferenced symbol scanHop0")).toBeInTheDocument();
  });

  it("supports 2-hop pagination, stale-row reset, and offset-preserving Retry on Tab 2 (Cross-Repo)", async () => {
    let failOffset5 = true;
    const post = vi.fn(async (_path: string, body: Record<string, unknown>) => {
      const offset = typeof body.offset === "number" ? body.offset : 0;
      if (offset === 0) return crossRepoEnvelope(0, 2, "crossHop0");
      if (offset === 2) return crossRepoEnvelope(2, 5, "crossHop1");
      if (offset === 5) {
        if (failOffset5) {
          failOffset5 = false;
          throw new Error("cross-repo store timeout");
        }
        return crossRepoEnvelope(5, null, "crossHop2");
      }
      return crossRepoEnvelope(offset, null, "unexpected");
    });
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    render(
      <MemoryRouter
        initialEntries={["/dead-code?tab=cross-repo&repo_id=repository:checkout-service&limit=2"]}
      >
        <DeadCodePage client={client} model={{ ...demoModel, findings: [], source: "live" }} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("crossHop0")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("crossHop1")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("cross-repo store timeout");
    expect(screen.queryByText("crossHop1")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("crossHop2")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("crossHop1")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("crossHop0")).toBeInTheDocument();
  });

  it("supports 2-hop pagination, stale-row reset, and offset-preserving Retry on Tab 3 (Investigation)", async () => {
    let failOffset4 = true;
    const post = vi.fn(async (_path: string, body: Record<string, unknown>) => {
      const offset = typeof body.offset === "number" ? body.offset : 0;
      if (offset === 0) return investigationEnvelope(0, 2, "invHop0");
      if (offset === 2) return investigationEnvelope(2, 4, "invHop1");
      if (offset === 4) {
        if (failOffset4) {
          failOffset4 = false;
          throw new Error("investigation deadline exceeded");
        }
        return investigationEnvelope(4, null, "invHop2");
      }
      return investigationEnvelope(offset, null, "unexpected");
    });
    const client = { get: vi.fn(), post } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/dead-code?tab=investigate&limit=2"]}>
        <DeadCodePage client={client} model={{ ...demoModel, findings: [], source: "live" }} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("invHop0")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("invHop1")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("investigation deadline exceeded");
    expect(screen.queryByText("invHop1")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("invHop2")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("invHop1")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("invHop0")).toBeInTheDocument();
    await waitFor(() =>
      expect(
        post.mock.calls.some(
          ([path, body]) =>
            path === "/api/v0/code/dead-code/investigate" &&
            (body as Record<string, unknown>).offset === 4,
        ),
      ).toBe(true),
    );
  });

  it("offers Retry repositories on the scan toolbar when repository catalog fails to load", async () => {
    const retry = vi.fn();
    const client = {
      get: vi.fn(),
      post: vi.fn(async () => ({
        data: { limit: 25, next_offset: null, offset: 0, results: [], truncated: false },
        error: null,
        truth: {
          capability: "code_quality.dead_code",
          freshness: { state: "fresh" },
          level: "derived",
          profile: "production",
        },
      })),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/dead-code"]}>
        <DeadCodePage
          client={client}
          model={{ ...demoModel, findings: [], source: "live" }}
          repositoryCatalog={{
            error: "timed out",
            kind: "unavailable",
            repositories: [],
            retry,
          }}
        />
      </MemoryRouter>,
    );

    const retryBtn = await screen.findByRole("button", { name: "Retry repositories" });
    fireEvent.click(retryBtn);
    expect(retry).toHaveBeenCalledTimes(1);
  });
});
