import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { ChangedSinceGenerationsPanel } from "./ChangedSinceGenerationsPanel";
import type { GenerationLifecyclePage } from "../../api/changedSince";

const LONG_GEN_ID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef";

const samplePage: GenerationLifecyclePage = {
  count: 1,
  generations: [
    {
      activatedAt: "2026-12-15T00:00:00Z",
      collectorKind: "git",
      currentActiveGenerationId: LONG_GEN_ID,
      freshnessHint: "fresh",
      generationId: LONG_GEN_ID,
      ingestedAt: "2026-12-15T00:00:00Z",
      isActive: false,
      latestFailure: "",
      observedAt: "2026-12-15T00:00:00Z",
      queueDeadLetter: 0,
      queueFailed: 0,
      queueInFlight: 0,
      queueOutstanding: 0,
      queueRetrying: 0,
      queueSucceeded: 12,
      queueTotal: 12,
      scopeId: "git-repository-scope:sample/api",
      scopeKind: "git_repository",
      sourceSystem: "git",
      status: "superseded",
      supersededAt: "2026-12-15T01:00:00Z",
      triggerKind: "push",
    },
  ],
  hasMore: false,
  limit: 10,
  nextOffset: null,
  offset: 0,
  pagination: null,
  truncated: false,
  truth: {
    basis: "semantic_facts",
    capability: "freshness.generations",
    freshness: { state: "fresh" },
    level: "exact",
    profile: "production",
  },
};

describe("ChangedSinceGenerationsPanel", () => {
  it("renders a keyboard-focusable scroll region with truncated long generation IDs and nowrap baseline buttons", () => {
    const css = readFileSync(resolve(__dirname, "../changedSincePage.css"), "utf8");
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
      const onSelectBaseline = vi.fn();
      render(
        <div className="changed-since-page">
          <ChangedSinceGenerationsPanel
            busy={false}
            canLoad={true}
            error=""
            generations={samplePage}
            limit={10}
            offset={0}
            onChangeLimit={vi.fn()}
            onChangeStatus={vi.fn()}
            onNextPage={vi.fn()}
            onPrevPage={vi.fn()}
            onRetry={vi.fn()}
            onSelectBaseline={onSelectBaseline}
            selectedBaselineId=""
            status=""
          />
        </div>,
      );

      const region = screen.getByRole("region", { name: "Generation lifecycle table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(getComputedStyle(region).overflowX).toBe("auto");

      const table = screen.getByTestId("changed-since-generations-table");
      expect(table).toHaveClass("changed-since-gen-table");
      expect(table).not.toHaveClass("wide");

      expect(css).toMatch(/\.changed-since-gen-id\s*\{[^}]*max-width:\s*18ch;/s);

      const genId = screen.getByText(LONG_GEN_ID);
      expect(genId).toHaveClass("changed-since-gen-id");
      expect(genId).toHaveAttribute("title", LONG_GEN_ID);
      const genIdStyle = getComputedStyle(genId);
      // jsdom 25 returns the authored "18ch" value; jsdom 31 resolves 18ch at
      // its default 8px character width to "144px" per CSSOM.
      expect(genIdStyle.maxWidth).toMatch(/^(?:18ch|144px)$/);
      expect(genIdStyle.overflow).toBe("hidden");
      expect(genIdStyle.whiteSpace).toBe("nowrap");
      expect(genIdStyle.textOverflow).toBe("ellipsis");

      const btn = within(region).getByRole("button", { name: "Use baseline" });
      expect(getComputedStyle(btn).whiteSpace).toBe("nowrap");
      fireEvent.click(btn);
      expect(onSelectBaseline).toHaveBeenCalledWith(LONG_GEN_ID);
    } finally {
      style.remove();
    }
  });
});
