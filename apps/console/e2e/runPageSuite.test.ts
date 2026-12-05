import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { runPageSuite } from "./runPageSuite.ts";
import { fakePage } from "./fakeReadyPage.ts";
import type { PageTest } from "./types.ts";

const route: PageTest = {
  path: "/status",
  label: "Status",
  area: "operations",
  async assert() {},
};

describe("runPageSuite", () => {
  beforeEach(() => {
    vi.spyOn(process.stdout, "write").mockImplementation(() => true);
  });
  afterEach(() => {
    vi.restoreAllMocks();
  });

  // getPage starts Vite before it launches Chromium, so a failed boot has
  // already left a dev server behind unless the suite cleans it up.
  it("cleans up when the boot fails, and keeps the boot error", async () => {
    const cleanup = vi.fn(async () => undefined);
    const harness = {
      getPage: async () => {
        throw new Error("Executable doesn't exist");
      },
      getBaseUrl: () => "http://127.0.0.1:1",
      cleanup,
    };

    await expect(runPageSuite(harness, [route])).rejects.toThrow("Executable doesn't exist");
    expect(cleanup).toHaveBeenCalledTimes(1);
  });

  it("runs every page and cleans up once", async () => {
    document.body.innerHTML = '<div class="page-shell"><h1>Status</h1></div>';
    const cleanup = vi.fn(async () => undefined);
    const harness = {
      getPage: async () => ({ page: fakePage() }),
      getBaseUrl: () => "http://127.0.0.1:1",
      cleanup,
    };

    const results = await runPageSuite(harness, [route, route]);

    expect(results.map((result) => result.passed)).toEqual([true, true]);
    expect(cleanup).toHaveBeenCalledTimes(1);
  });
});
