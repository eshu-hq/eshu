// runPageTest.ts - Runs one registered page test against a booted console.
//
// Side-effect-free so unit tests and one-off repros can import it; the
// process entry point is runPerPageE2E.ts.

import type { Page } from "playwright";
import { describeScreen, pageReadyTimeoutMs, waitForRealPage } from "./pageReady.ts";
import type { PageTest, PageTestResult } from "./types.ts";

const navTimeoutMs = 30000;
const settleMs = 1500;

export async function runPageTest(
  page: Page,
  baseUrl: string,
  test: PageTest,
  readyTimeoutMs = pageReadyTimeoutMs,
): Promise<PageTestResult> {
  const start = Date.now();
  const consoleErrors: string[] = [];

  const onConsole = (msg: { type: () => string; text: () => string }): void => {
    if (msg.type() === "error" && !msg.text().includes("Download the React DevTools")) {
      consoleErrors.push(msg.text());
    }
  };
  page.on("console", onConsole);

  try {
    await page.goto(`${baseUrl}${test.path}`, {
      waitUntil: "domcontentloaded",
      timeout: navTimeoutMs,
    });
    await page.waitForTimeout(settleMs);
    await waitForRealPage(page, readyTimeoutMs);
    await test.assert(page);

    if (consoleErrors.length > 0) {
      return {
        path: test.path,
        label: test.label,
        passed: false,
        error: `console errors: ${consoleErrors.join("; ")}`,
        durationMs: Date.now() - start,
      };
    }
    return { path: test.path, label: test.label, passed: true, durationMs: Date.now() - start };
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    const withConsole =
      consoleErrors.length > 0 ? `${msg} (+ console errors: ${consoleErrors.join("; ")})` : msg;
    const errDetail = `${withConsole}\n        on screen: ${await describeScreen(page)}`;
    return {
      path: test.path,
      label: test.label,
      passed: false,
      error: errDetail,
      durationMs: Date.now() - start,
    };
  } finally {
    page.off("console", onConsole);
  }
}
