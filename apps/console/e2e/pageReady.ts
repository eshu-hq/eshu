// pageReady.ts - "No longer only a loading placeholder" check shared by every
// page test and the a11y audit.
//
// App.tsx wraps all routes in div.page-shell, and the route placeholders are
// page shells with real text, so neither a selector nor a character floor can
// tell a loading page from a loaded one. A placeholder that is a route's whole
// content carries data-page-loading (apps/console/src/components/PageLoading.tsx)
// and this waits for it to go. Panels still loading under a page's own heading
// carry no marker, so a page that passes may still be filling in.

import type { Page } from "playwright";

export const pageReadyTimeoutMs = 10000;

const loadingSelector = "[data-page-loading]";

// Serialized into the browser: keep it free of closures and inner functions.
function isRealPageMounted(selector: string): boolean {
  const shell = document.querySelector(".page-shell");
  return (
    shell !== null &&
    (shell.textContent ?? "").trim().length > 0 &&
    document.querySelector(selector) === null
  );
}

// waitForRealPage resolves once the console shell has content and no loading
// placeholder remains, and throws after timeoutMs otherwise.
export async function waitForRealPage(page: Page, timeoutMs = pageReadyTimeoutMs): Promise<void> {
  await page.waitForFunction(isRealPageMounted, loadingSelector, { timeout: timeoutMs });
}

// describeScreen returns a one-line summary of what the page shows, for
// failure logs. It never throws, so it cannot mask the original failure.
export async function describeScreen(page: Page): Promise<string> {
  try {
    const screen = await page.evaluate((selector) => {
      const root = document.querySelector(".page-shell") ?? document.body;
      return {
        h1: root.querySelector("h1")?.textContent?.trim() ?? "",
        loading: document.querySelector(selector) !== null,
        text: (root.textContent ?? "").replace(/\s+/g, " ").trim().slice(0, 200),
      };
    }, loadingSelector);
    return (
      `url=${page.url()} h1=${JSON.stringify(screen.h1)} ` +
      `loading=${String(screen.loading)} text=${JSON.stringify(screen.text)}`
    );
  } catch (err) {
    return `unreadable (${err instanceof Error ? err.message : String(err)})`;
  }
}
