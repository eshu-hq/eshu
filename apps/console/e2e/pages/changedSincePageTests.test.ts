// e2e/pages/changedSincePageTests.test.ts
// Companion contract tests verifying both /changed-since Playwright page specs
// stay registered in allTests and enforce the 3-tab and zero-inactive-tab invariants.

import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { pageTest as changedSinceTest } from "./changedSince.e2e.ts";
import { pageTest as changedSincePacketTest } from "./changedSincePacket.e2e.ts";
import { allTests } from "../allPageTests.ts";

function stubPage(counts: Readonly<Record<string, number>>, emitRequestOnWait?: string): Page {
  const listeners: Array<(req: { url(): string }) => void> = [];
  return {
    click: async () => undefined,
    locator: (selector: string) => ({
      count: async () => counts[selector] ?? 0,
    }),
    on: (event: string, cb: (req: { url(): string }) => void) => {
      if (event === "request") listeners.push(cb);
    },
    waitForSelector: async (selector: string) => {
      if (emitRequestOnWait && selector === '[data-testid="changed-since-delta-table"] tbody tr') {
        for (const cb of listeners) cb({ url: () => emitRequestOnWait });
      }
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
  } as unknown as Page;
}

describe("Changed Since workbench E2E page tests", () => {
  it("registers both changed-since page specs in allTests with distinct paths and labels", () => {
    expect(changedSinceTest.path).toBe("/changed-since");
    expect(changedSincePacketTest.path).toBe("/changed-since?tab=packet");
    expect(changedSinceTest.label).not.toBe(changedSincePacketTest.label);
    expect(allTests).toContain(changedSinceTest);
    expect(allTests).toContain(changedSincePacketTest);
  });

  it("verifies all 3 workbench tabs and rejects premature service requests while delta tab is active", async () => {
    const full = {
      ".changed-since-page": 1,
      ".page-shell": 1,
      '[data-testid="changed-since-delta-tab"]': 1,
      '[data-testid="changed-since-delta-table"] tbody tr': 2,
      '[data-testid="changed-since-generations-table"] tbody tr': 10,
      '[data-testid="changed-since-packet-tab"]': 1,
      '[data-testid="changed-since-service-tab"]': 1,
      '[role="tablist"] [role="tab"]': 3,
    };
    await expect(changedSinceTest.assert(stubPage(full))).resolves.toBeUndefined();

    await expect(
      changedSinceTest.assert(stubPage({ ...full, '[role="tablist"] [role="tab"]': 1 })),
    ).rejects.toThrow("expected 3 Changed Since workbench tabs, got 1");

    await expect(
      changedSinceTest.assert(
        stubPage(full, "http://127.0.0.1:4173/eshu-api/api/v0/freshness/services/changed-since"),
      ),
    ).rejects.toThrow(/service tab fired 1 request\(s\) while delta tab was active/);
  });

  it("verifies the packet comparison E2E spec requires packet hops", async () => {
    const full = {
      ".changed-since-packet": 1,
      ".changed-since-packet-hop": 3,
      ".page-shell": 1,
      '[data-testid="changed-since-packet-tab"]': 1,
    };
    await expect(changedSincePacketTest.assert(stubPage(full))).resolves.toBeUndefined();
    await expect(
      changedSincePacketTest.assert(stubPage({ ...full, ".changed-since-packet-hop": 0 })),
    ).rejects.toThrow("Packet comparison rendered 0 evidence hops");
  });
});
