import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { IAC_SELECTORS, pageTest as resources } from "./iac.e2e.ts";
import { IAC_MODULES_SELECTORS, pageTest as modules } from "./iacModules.e2e.ts";
import { IAC_PROVIDERS_SELECTORS, pageTest as providers } from "./iacProviders.e2e.ts";

// stubPage answers waitForSelector for the selectors present in `counts` and
// rejects the rest, reports `counts` from locator().count(), and records
// clicks, so each IaC tab check can be driven without a browser.
function stubPage(counts: Readonly<Record<string, number>>, clicks: string[] = []): Page {
  return {
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
      first: () => ({
        click: async () => {
          clicks.push(selector);
        },
      }),
    }),
  } as unknown as Page;
}

const shell = { ".page-shell": 1 } as const;

describe("IaC workbench page checks", () => {
  it("target each workbench tab by URL", () => {
    expect(resources.path).toBe("/iac");
    expect(new URLSearchParams(providers.path.split("?")[1]).get("tab")).toBe("providers");
    expect(new URLSearchParams(modules.path.split("?")[1]).get("tab")).toBe("modules");
    expect(new Set([resources.label, providers.label, modules.label]).size).toBe(3);
  });

  it("require rows, the summary, five kind chips, and inspector pivots on Resources", async () => {
    const full = {
      ...shell,
      [IAC_SELECTORS.activeTab]: 1,
      [IAC_SELECTORS.summary]: 1,
      [IAC_SELECTORS.rows]: 3,
      [IAC_SELECTORS.kindChips]: 5,
      [IAC_SELECTORS.inspector]: 1,
      [IAC_SELECTORS.pivots]: 4,
    };
    const clicks: string[] = [];
    await expect(resources.assert(stubPage(full, clicks))).resolves.toBeUndefined();
    expect(clicks).toEqual([IAC_SELECTORS.rowOpen]);
    await expect(resources.assert(stubPage({ ...full, [IAC_SELECTORS.rows]: 2 }))).rejects.toThrow(
      "only 2 rows",
    );
    await expect(
      resources.assert(stubPage({ ...full, [IAC_SELECTORS.kindChips]: 3 })),
    ).rejects.toThrow("3 kind chips");
    await expect(
      resources.assert(stubPage({ ...full, [IAC_SELECTORS.summary]: 0 })),
    ).rejects.toThrow("current IaC objects");
    await expect(
      resources.assert(stubPage({ ...full, [IAC_SELECTORS.pivots]: 2 })),
    ).rejects.toThrow("only 2 pivots");
  });

  it("require declarations, a state binding, and source links on the Provider catalog", async () => {
    const full = {
      ...shell,
      [IAC_PROVIDERS_SELECTORS.activeTab]: 1,
      [IAC_PROVIDERS_SELECTORS.summary]: 1,
      [IAC_PROVIDERS_SELECTORS.stateBinding]: 1,
      [IAC_PROVIDERS_SELECTORS.rows]: 9,
      [IAC_PROVIDERS_SELECTORS.sourceLinks]: 8,
    };
    await expect(providers.assert(stubPage(full))).resolves.toBeUndefined();
    await expect(
      providers.assert(stubPage({ ...full, [IAC_PROVIDERS_SELECTORS.rows]: 4 })),
    ).rejects.toThrow("only 4 declarations");
    await expect(
      providers.assert(stubPage({ ...full, [IAC_PROVIDERS_SELECTORS.sourceLinks]: 0 })),
    ).rejects.toThrow("no source links");
  });

  it("require blast-radius pivots and a resolved repository on the Module catalog", async () => {
    const full = {
      ...shell,
      [IAC_MODULES_SELECTORS.activeTab]: 1,
      [IAC_MODULES_SELECTORS.summary]: 1,
      [IAC_MODULES_SELECTORS.resolvedRepo]: 2,
      [IAC_MODULES_SELECTORS.blastRadius]: 6,
    };
    await expect(modules.assert(stubPage(full))).resolves.toBeUndefined();
    await expect(
      modules.assert(stubPage({ ...full, [IAC_MODULES_SELECTORS.resolvedRepo]: 0 })),
    ).rejects.toThrow("platform-modules");
    await expect(
      modules.assert(stubPage({ ...full, [IAC_MODULES_SELECTORS.blastRadius]: 1 })),
    ).rejects.toThrow("only 1 blast-radius pivots");
  });
});
