// runPerPageE2E.ts — Runner for per-page Playwright e2e tests (84 pages).
//
// Starts the Vite dev server + Chromium once, seeds localStorage for private
// mode, installs mock API handlers, then iterates through all registered page
// tests. Each page test navigates to its route and runs assertions.
//
// Run via: npx tsx apps/console/e2e/runPerPageE2E.ts

import { getPage, getBaseUrl, cleanup } from "./setup.js";
import { allTests } from "./allPageTests.js";
import { runPageSuite } from "./runPageSuite.ts";

async function main(): Promise<void> {
  process.stdout.write(`console-e2e-mock: starting (${allTests.length} pages)\n`);
  const results = await runPageSuite({ getPage, getBaseUrl, cleanup }, allTests);

  const passed = results.filter((r) => r.passed).length;
  const failed = results.filter((r) => !r.passed).length;
  process.stdout.write(`console-e2e-mock: ${passed}/${results.length} passed, ${failed} failed\n`);

  // Exit only after runPageSuite has shut down Vite and Chromium.
  if (failed > 0) process.exit(1);
}

void main();
