// setup.ts — Shared Playwright/Vite setup for per-page e2e tests.
//
// Starts the Vite dev server once, launches Chromium once, and installs mock
// API handlers. All page test files share this browser + server context.

import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium, type Browser, type Page } from "playwright";
import { installMockApi } from "./mockApi.ts";
import { stopLiveE2EDevServer, type LiveE2EDevServer } from "./liveE2EDevServer.ts";
import { startMockDevServer } from "./mockDevServer.ts";

let _server: LiveE2EDevServer | undefined;
let _browser: Browser | undefined;

const consoleDir = resolve(fileURLToPath(import.meta.url), "..", "..");
const repoRoot = resolve(consoleDir, "..", "..");
const navTimeoutMs = 30000;

export async function getPage(): Promise<{ page: Page; baseUrl: string }> {
  if (!_server) {
    _server = await startMockDevServer(repoRoot);
  }
  if (!_browser) {
    _browser = await chromium.launch();
  }
  const context = await _browser.newContext();

  await context.addInitScript(() => {
    window.localStorage.setItem(
      "eshu.console.environment",
      JSON.stringify({
        mode: "private",
        apiBaseUrl: "/eshu-api/",
        recentApiBaseUrls: ["/eshu-api/"],
      }),
    );
  });

  const page = await context.newPage();
  await installMockApi(page);

  // Navigate to base to trigger the boot sequence; wait for connected pill.
  await page.goto(_server.baseUrl, { waitUntil: "domcontentloaded", timeout: navTimeoutMs });
  await page.waitForSelector(".source-pill.src-connected", { timeout: navTimeoutMs });

  return { page, baseUrl: _server.baseUrl };
}

export function getBaseUrl(): string {
  if (!_server) throw new Error("Dev server not started");
  return _server.baseUrl;
}

export async function cleanup(): Promise<void> {
  if (_browser) {
    await _browser.close().catch(() => undefined);
    _browser = undefined;
  }
  if (_server) {
    await stopLiveE2EDevServer(_server);
    _server = undefined;
  }
}

export { navTimeoutMs };
