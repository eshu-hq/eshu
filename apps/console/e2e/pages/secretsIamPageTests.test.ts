import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { allTests } from "../allPageTests.ts";
import { pageTest as secretsIam } from "./secretsIam.e2e.ts";

interface StubState {
  readonly clicks: string[];
  readonly fills: [string, string][];
}

function stubPage(
  counts: Readonly<Record<string, number>>,
  url = "http://localhost:4173/secrets-iam?scope_id=scope-prod&tab=paths&chain_id=chain%3A001",
  state: StubState = { clicks: [], fills: [] },
): Page {
  return {
    click: async (selector: string) => {
      state.clicks.push(selector);
    },
    fill: async (selector: string, value: string) => {
      state.fills.push([selector, value]);
    },
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
      first: () => ({
        click: async () => {
          state.clicks.push(selector);
        },
      }),
    }),
    url: () => url,
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("Secrets/IAM workbench E2E page test", () => {
  it("registers the /secrets-iam page test in allTests", () => {
    expect(secretsIam.path).toBe("/secrets-iam");
    expect(secretsIam.area).toBe("security");
    expect(allTests).toContain(secretsIam);
  });

  it("verifies scope anchor submission, S3 grant posture, 5 tabs, inspector, and cross-tab pivots", async () => {
    const full = {
      ".page-shell": 1,
      ".secrets-iam-scope-prompt": 1,
      '[data-testid="secrets-iam-grant-posture"]': 1,
      ".secrets-iam-truth": 1,
      '[role="tablist"] [role="tab"]': 5,
      "#secrets-iam-panel-chains .secrets-iam-table tbody tr": 3,
      "#secrets-iam-panel-paths .secrets-iam-table tbody tr": 2,
      "#secrets-iam-panel-privileges .secrets-iam-table tbody tr": 2,
      "#secrets-iam-panel-gaps .secrets-iam-table tbody tr": 2,
      '[data-testid="secrets-iam-chain-inspector"]': 1,
    };
    const state: StubState = { clicks: [], fills: [] };
    await expect(secretsIam.assert(stubPage(full, undefined, state))).resolves.toBeUndefined();
    expect(state.fills).toEqual([['input[aria-label="Scope id"]', "scope-prod"]]);
    expect(state.clicks).toContain('button:has-text("Load posture")');
    expect(state.clicks).toContain("#secrets-iam-tab-chains");
    expect(state.clicks).toContain('button:has-text("View access paths")');
    expect(state.clicks).toContain("#secrets-iam-tab-privileges");
    expect(state.clicks).toContain("#secrets-iam-tab-gaps");

    await expect(
      secretsIam.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 4 })),
    ).rejects.toThrow("expected 5 Secrets/IAM workbench tabs");

    await expect(
      secretsIam.assert(
        stubPage({ ...full, "#secrets-iam-panel-chains .secrets-iam-table tbody tr": 1 }),
      ),
    ).rejects.toThrow("trust chains table rendered only 1 rows");

    await expect(
      secretsIam.assert(stubPage(full, "http://localhost:4173/secrets-iam?scope_id=scope-prod")),
    ).rejects.toThrow("unexpected access-paths pivot URL");
  });
});
