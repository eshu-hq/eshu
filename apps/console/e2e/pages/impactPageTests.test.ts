import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { IMPACT_SELECTORS, pageTest as affected } from "./impact.e2e.ts";
import { IMPACT_DEPLOYMENT_SELECTORS, pageTest as deployment } from "./impactDeployment.e2e.ts";
import { IMPACT_PACKET_SELECTORS, pageTest as packet } from "./impactPacket.e2e.ts";

// stubPage answers waitForSelector for the selectors present in `counts` and
// rejects the rest, and reports `counts` from locator().count(), so each
// Impact tab check can be driven without a browser.
function stubPage(counts: Readonly<Record<string, number>>): Page {
  return {
    waitForSelector: async (selector: string) => {
      if ((counts[selector] ?? 0) > 0) return null;
      throw new Error(`timeout waiting for ${selector}`);
    },
    locator: (selector: string) => ({ count: async () => counts[selector] ?? 0 }),
  } as unknown as Page;
}

const shell = { ".page-shell": 1 } as const;

describe("Impact workbench page checks", () => {
  it("target each evidence tab by URL", () => {
    expect(affected.path).toBe("/impact?kind=service&target=checkout-service");
    expect(new URLSearchParams(deployment.path.split("?")[1]).get("tab")).toBe("deployment");
    expect(new URLSearchParams(packet.path.split("?")[1]).get("tab")).toBeNull();
    expect(packet.path).toContain("scope_id=scope-demo");
    expect(new Set([affected.label, deployment.label, packet.label]).size).toBe(3);
  });

  it("require truth, actionable rows, and two graph modes on Affected entities", async () => {
    const full = {
      ...shell,
      [IMPACT_SELECTORS.truth]: 2,
      [IMPACT_SELECTORS.activeAffectedTab]: 1,
      [IMPACT_SELECTORS.rowActions]: 3,
      [IMPACT_SELECTORS.graphModes]: 2,
    };
    await expect(affected.assert(stubPage(full))).resolves.toBeUndefined();
    await expect(
      affected.assert(stubPage({ ...full, [IMPACT_SELECTORS.truth]: 0 })),
    ).rejects.toThrow(IMPACT_SELECTORS.truth);
    await expect(
      affected.assert(stubPage({ ...full, [IMPACT_SELECTORS.rowActions]: 1 })),
    ).rejects.toThrow("only 1 actionable rows");
    await expect(
      affected.assert(stubPage({ ...full, [IMPACT_SELECTORS.graphModes]: 1 })),
    ).rejects.toThrow("only 1 graph modes");
  });

  it("require the deployment narrative and an inspect pivot", async () => {
    const full = {
      ...shell,
      [IMPACT_DEPLOYMENT_SELECTORS.activeTab]: 1,
      [IMPACT_DEPLOYMENT_SELECTORS.narrative]: 1,
      [IMPACT_DEPLOYMENT_SELECTORS.inspect]: 2,
    };
    await expect(deployment.assert(stubPage(full))).resolves.toBeUndefined();
    await expect(
      deployment.assert(stubPage({ ...full, [IMPACT_DEPLOYMENT_SELECTORS.inspect]: 0 })),
    ).rejects.toThrow("no inspect pivots");
    await expect(
      deployment.assert(stubPage({ ...full, [IMPACT_DEPLOYMENT_SELECTORS.narrative]: 0 })),
    ).rejects.toThrow("impact-narrative");
  });

  it("require the packet tab to open and render the mocked packet", async () => {
    const full = {
      ...shell,
      [IMPACT_PACKET_SELECTORS.activeTab]: 1,
      [IMPACT_PACKET_SELECTORS.packetId]: 1,
    };
    await expect(packet.assert(stubPage(full))).resolves.toBeUndefined();
    await expect(
      packet.assert(stubPage({ ...full, [IMPACT_PACKET_SELECTORS.packetId]: 0 })),
    ).rejects.toThrow("investigation-evidence-packet");
  });
});
