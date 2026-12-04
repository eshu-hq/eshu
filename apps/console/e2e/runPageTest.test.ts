import { describe, expect, it, vi } from "vitest";
import type { Page } from "playwright";
import { runPageTest } from "./runPageTest.ts";
import type { PageTest } from "./types.ts";

// A Page stand-in whose in-page functions run against the jsdom document, so
// the real readiness predicate is exercised without a browser.
function fakePage(): Page {
  const page = {
    on: vi.fn(),
    off: vi.fn(),
    goto: vi.fn(async () => null),
    url: () => "http://127.0.0.1:1/explorer",
    waitForTimeout: vi.fn(async () => undefined),
    evaluate: async (fn: (arg: unknown) => unknown, arg?: unknown) => fn(arg),
    waitForFunction: async (
      fn: (arg: unknown) => unknown,
      arg: unknown,
      options: { timeout: number },
    ) => {
      const deadline = Date.now() + options.timeout;
      while (!fn(arg)) {
        if (Date.now() >= deadline) throw new Error(`Timeout ${options.timeout}ms exceeded`);
        await new Promise((resolve) => setTimeout(resolve, 5));
      }
    },
  };
  return page as unknown as Page;
}

// Longer than the specs' 40-character floor, like the explorer placeholder.
const placeholder =
  '<div class="page-shell"><section class="page-shell" data-page-loading="">' +
  "<h1>Loading Graph Explorer</h1><p>Loading graph evidence.</p></section></div>";
const realPage = '<div class="page-shell"><h1>Graph Explorer</h1><p>Real content.</p></div>';

function specReading(seen: string[], failure?: string): PageTest {
  return {
    path: "/explorer",
    label: "Explorer",
    area: "graph",
    async assert() {
      seen.push(document.body.textContent ?? "");
      if (failure) throw new Error(failure);
    },
  };
}

describe("runPageTest", () => {
  it("does not assert until the real page replaced the loading placeholder", async () => {
    document.body.innerHTML = placeholder;
    const seen: string[] = [];
    setTimeout(() => {
      document.body.innerHTML = realPage;
    }, 50);

    const result = await runPageTest(fakePage(), "http://127.0.0.1:1", specReading(seen));

    expect(result.passed).toBe(true);
    expect(seen).toEqual(["Graph ExplorerReal content."]);
  });

  it("does not treat a document with no page shell as ready", async () => {
    document.body.innerHTML = "<p>Connecting</p>";
    const seen: string[] = [];

    const result = await runPageTest(fakePage(), "http://127.0.0.1:1", specReading(seen), 30);

    expect(result.passed).toBe(false);
    expect(seen).toEqual([]);
  });

  it("does not treat an empty page shell as ready", async () => {
    document.body.innerHTML = '<div class="page-shell"></div>';
    const seen: string[] = [];

    const result = await runPageTest(fakePage(), "http://127.0.0.1:1", specReading(seen), 30);

    expect(result.passed).toBe(false);
    expect(seen).toEqual([]);
  });

  it("fails and reports what was on screen when the placeholder never leaves", async () => {
    document.body.innerHTML = placeholder;
    const seen: string[] = [];

    const result = await runPageTest(fakePage(), "http://127.0.0.1:1", specReading(seen), 30);

    expect(result.passed).toBe(false);
    expect(seen).toEqual([]);
    expect(result.error).toContain("Timeout 30ms exceeded");
    expect(result.error).toContain('h1="Loading Graph Explorer"');
    expect(result.error).toContain("loading=true");
    expect(result.error).toContain("Loading graph evidence.");
  });

  it("reports what was on screen when a page assertion fails", async () => {
    document.body.innerHTML = realPage;

    const result = await runPageTest(
      fakePage(),
      "http://127.0.0.1:1",
      specReading([], "missing table"),
    );

    expect(result.passed).toBe(false);
    expect(result.error).toContain("missing table");
    expect(result.error).toContain('h1="Graph Explorer"');
    expect(result.error).toContain("loading=false");
  });
});
