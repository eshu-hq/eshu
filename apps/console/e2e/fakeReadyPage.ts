// fakeReadyPage.ts - Test double shared by the runner and a11y scan tests.

import { vi } from "vitest";
import type { Page } from "playwright";

// A Page stand-in whose in-page functions run against the jsdom document, so
// the real readiness predicate is exercised without a browser.
export function fakePage(): Page {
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
