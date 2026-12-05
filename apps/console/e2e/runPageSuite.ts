// runPageSuite.ts - Boots the console once, runs every page test, and always
// shuts the dev server and browser down.
//
// Side-effect-free so tests can import it; the process entry point is
// runPerPageE2E.ts.

import type { Page } from "playwright";
import { runPageTest } from "./runPageTest.ts";
import type { PageTest, PageTestResult } from "./types.ts";

export interface SuiteHarness {
  getPage: () => Promise<{ page: Page }>;
  getBaseUrl: () => string;
  cleanup: () => Promise<void>;
}

// runPageSuite runs the tests in order and prints one line per page. cleanup
// runs even when the boot rejects: getPage starts Vite before Chromium, and the
// dev server's free port means an orphan would never be noticed or reused.
export async function runPageSuite(
  harness: SuiteHarness,
  tests: readonly PageTest[],
): Promise<PageTestResult[]> {
  const results: PageTestResult[] = [];
  try {
    const { page } = await harness.getPage();
    for (const test of tests) {
      const result = await runPageTest(page, harness.getBaseUrl(), test);
      results.push(result);
      process.stdout.write(
        `  ${result.passed ? "PASS" : "FAIL"} ${test.path} (${test.label}) [${result.durationMs}ms]\n`,
      );
      if (result.error) {
        process.stdout.write(`        ${result.error}\n`);
      }
    }
  } finally {
    await harness.cleanup();
  }
  return results;
}
