// runPerPageE2E.ts — Runner for per-page Playwright e2e tests (84 pages).
//
// Starts the Vite dev server + Chromium once, seeds localStorage for private
// mode, installs mock API handlers, then iterates through all registered page
// tests. Each page test navigates to its route and runs assertions.
//
// Run via: npx tsx apps/console/e2e/runPerPageE2E.ts

import { getPage, getBaseUrl, cleanup } from "./setup.js";
import type { PageTestResult } from "./types.js";
import { allTests } from "./allPageTests.js";
import { runPageTest } from "./runPageTest.ts";

async function main(): Promise<void> {
  process.stdout.write(`console-e2e-mock: starting (${allTests.length} pages)\n`);
  const { page } = await getPage();

  const results: PageTestResult[] = [];
  for (const test of allTests) {
    const result = await runPageTest(page, getBaseUrl(), test);
    results.push(result);
    process.stdout.write(
      `  ${result.passed ? "PASS" : "FAIL"} ${test.path} (${test.label}) [${result.durationMs}ms]\n`,
    );
    if (result.error) {
      process.stdout.write(`        ${result.error}\n`);
    }
  }

  const passed = results.filter((r) => r.passed).length;
  const failed = results.filter((r) => !r.passed).length;
  process.stdout.write(`console-e2e-mock: ${passed}/${results.length} passed, ${failed} failed\n`);

  await cleanup();
  if (failed > 0) process.exit(1);
}

void main();
