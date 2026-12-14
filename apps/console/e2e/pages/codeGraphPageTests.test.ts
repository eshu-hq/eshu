// e2e/pages/codeGraphPageTests.test.ts
import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest } from "./codeGraph.e2e.ts";
import { allTests } from "../allPageTests.ts";

function stubPage(counts: Readonly<Record<string, number>>): Page {
  return {
    click: async () => undefined,
    fill: async () => undefined,
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
      first: () => ({ click: async () => undefined }),
    }),
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("Code Graph workbench E2E page test", () => {
  it("registers the /code-graph page test in allTests", () => {
    expect(pageTest.path).toBe("/code-graph");
    expect(pageTest.label).toBe("Code Graph");
    expect(allTests).toContain(pageTest);
  });

  it("verifies all 5 workbench tabs and their tables", async () => {
    const full = {
      ".page-shell": 1,
      '[role="tablist"] [role="tab"]': 5,
      '[data-testid="codegraph-call-chain"]': 1,
      '[data-testid="codegraph-call-chain"] tbody tr': 3,
      '[data-testid="codegraph-route-callers"]': 1,
      '[data-testid="codegraph-route-callers"] tbody tr': 3,
      '[data-testid="codegraph-divergence"]': 1,
      '[data-testid="codegraph-divergence"] tbody tr': 3,
      '[data-testid="codegraph-divergence-investigation"]': 1,
      '[data-testid="codegraph-flow"]': 1,
      '[data-testid="codegraph-flow"] tbody tr': 3,
      '[data-testid="codegraph-hints"]': 1,
      '[data-testid="codegraph-hints"] tbody tr': 3,
    };
    await expect(pageTest.assert(stubPage(full))).resolves.toBeUndefined();

    await expect(
      pageTest.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 2 })),
    ).rejects.toThrow("expected 5 Code Graph workbench tabs");
    await expect(
      pageTest.assert(stubPage({ ...full, '[data-testid="codegraph-hints"] tbody tr': 0 })),
    ).rejects.toThrow('timeout waiting for [data-testid="codegraph-hints"] tbody tr');
  });
});
