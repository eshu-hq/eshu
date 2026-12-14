import type { Page } from "playwright";
import type { PageTest } from "../types.ts";

export const pageTest: PageTest = {
  path: "/code-graph",
  label: "Code Graph",
  area: "graph",
  async assert(page: Page): Promise<void> {
    await page.waitForSelector(".page-shell", { timeout: 10000 });

    const tabCount = await page.locator('[role="tablist"] [role="tab"]').count();
    if (tabCount !== 5) {
      throw new Error(`expected 5 Code Graph workbench tabs, got ${tabCount}`);
    }

    // Tab 1: Call Graph & Compare — run a call chain.
    await page.waitForSelector('[data-testid="codegraph-call-chain"]', { timeout: 10000 });
    await page.fill('input[aria-label="Start function"]', "handleCheckout");
    await page.fill('input[aria-label="End function"]', "chargeCard");
    await page.click('button:has-text("Run call chain")');
    await page.waitForSelector('[data-testid="codegraph-call-chain"] tbody tr', {
      timeout: 10000,
    });
    const chainRows = await page.locator('[data-testid="codegraph-call-chain"] tbody tr').count();
    if (chainRows < 1) {
      throw new Error(`call chain table rendered only ${chainRows} rows`);
    }

    // Tab 2: Route Callers.
    await page.click('button:has-text("Route Callers")');
    await page.waitForSelector('[data-testid="codegraph-route-callers"]', { timeout: 10000 });
    await page.fill('input[aria-label="Route path"]', "/api/checkout");
    await page.click('button:has-text("Trace route")');
    await page.waitForSelector('[data-testid="codegraph-route-callers"] tbody tr', {
      timeout: 10000,
    });

    // Tab 3: Code Divergence findings + investigation.
    await page.click('button:has-text("Code Divergence")');
    await page.waitForSelector('[data-testid="codegraph-divergence"]', { timeout: 10000 });
    await page.click('button:has-text("Load findings")');
    await page.waitForSelector('[data-testid="codegraph-divergence"] tbody tr', {
      timeout: 10000,
    });
    await page
      .locator('[data-testid="codegraph-divergence"] tbody .codegraph-row-btn')
      .first()
      .click();
    await page.waitForSelector('[data-testid="codegraph-divergence-investigation"]', {
      timeout: 10000,
    });

    // Tab 4: Control/Data Flow.
    await page.click('button:has-text("Control/Data Flow")');
    await page.waitForSelector('[data-testid="codegraph-flow"]', { timeout: 10000 });
    await page.fill('input[aria-label="Flow symbol"]', "flowFn");
    await page.click('button:has-text("Load flow")');
    await page.waitForSelector('[data-testid="codegraph-flow"] tbody tr', { timeout: 10000 });

    // Tab 5: Semantic Code Hints.
    await page.click('button:has-text("Semantic Code Hints")');
    await page.waitForSelector('[data-testid="codegraph-hints"]', { timeout: 10000 });
    await page.click('button:has-text("Load hints")');
    await page.waitForSelector('[data-testid="codegraph-hints"] tbody tr', { timeout: 10000 });
    const hintRows = await page.locator('[data-testid="codegraph-hints"] tbody tr').count();
    if (hintRows < 1) {
      throw new Error(`semantic hints table rendered only ${hintRows} rows`);
    }
  },
};
