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

type ConsoleListener = (message: { type: () => string; text: () => string }) => void;

// fakePage whose first navigation logs one browser console error to whoever is
// listening at that moment. listenerCount shows what was left subscribed.
export function fakePageLoggingOnce(text: string): { page: Page; listenerCount: () => number } {
  const page = fakePage();
  const listeners = new Set<ConsoleListener>();
  let pending = true;
  page.on = ((_event: string, listener: ConsoleListener) => {
    listeners.add(listener);
    return page;
  }) as unknown as Page["on"];
  page.off = ((_event: string, listener: ConsoleListener) => {
    listeners.delete(listener);
    return page;
  }) as unknown as Page["off"];
  page.goto = (async () => {
    if (pending) {
      pending = false;
      for (const listener of listeners) listener({ type: () => "error", text: () => text });
    }
    return null;
  }) as unknown as Page["goto"];
  return { page, listenerCount: () => listeners.size };
}
