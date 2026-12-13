import type { Page } from "playwright";
import { describe, expect, it } from "vitest";

import { CLOUD_DRIFT_SELECTORS, pageTest as runtime } from "./cloudDrift.e2e.ts";
import {
  CLOUD_DRIFT_TERRAFORM_SELECTORS,
  pageTest as terraform,
} from "./cloudDriftTerraform.e2e.ts";
import { allTests } from "../allPageTests.ts";

// stubPage answers waitForSelector for the selectors present in `counts` and
// rejects the rest, reports `counts` from locator().count(), and records
// clicks, so each drift tab check can be driven without a browser.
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

describe("Cloud drift workbench page checks", () => {
  it("target each workbench tab by URL and are registered", () => {
    const runtimeParams = new URLSearchParams(runtime.path.split("?")[1]);
    expect(runtimeParams.get("tab")).toBeNull();
    expect(runtimeParams.get("scope_id")).toBe("aws:123456789012:us-east-1");
    const terraformParams = new URLSearchParams(terraform.path.split("?")[1]);
    expect(terraformParams.get("tab")).toBe("terraform");
    expect(terraformParams.get("tf_scope_id")).toBe("state_snapshot:s3:demo-prod");
    expect(allTests).toContain(runtime);
    expect(allTests).toContain(terraform);
    expect(runtime.label).not.toBe(terraform.label);
  });

  it("require loaded tiles, rows, pivots, an explanation, and a packet on Runtime", async () => {
    const s = CLOUD_DRIFT_SELECTORS;
    const full = {
      ...shell,
      [s.activeTab]: 1,
      [s.summary]: 1,
      [s.multiRows]: 4,
      [s.graphPivots]: 4,
      [s.explanationCards]: 4,
      [s.packet]: 1,
    };
    const clicks: string[] = [];
    await expect(runtime.assert(stubPage(full, clicks))).resolves.toBeUndefined();
    expect(clicks).toEqual([s.explain, s.loadPacket]);
    await expect(runtime.assert(stubPage({ ...full, [s.multiRows]: 3 }))).rejects.toThrow(
      "only 3 multi-cloud rows",
    );
    await expect(runtime.assert(stubPage({ ...full, [s.summary]: 0 }))).rejects.toThrow(
      "cloud-drift-summary",
    );
    await expect(runtime.assert(stubPage({ ...full, [s.graphPivots]: 1 }))).rejects.toThrow(
      "only 1 graph pivots",
    );
    await expect(runtime.assert(stubPage({ ...full, [s.explanationCards]: 1 }))).rejects.toThrow(
      "only 1 evidence cards",
    );
    await expect(runtime.assert(stubPage({ ...full, [s.packet]: 0 }))).rejects.toThrow(
      "evidence-packet-reader",
    );
  });

  it("require findings, both outcome badges, and inspector atoms on Terraform", async () => {
    const s = CLOUD_DRIFT_TERRAFORM_SELECTORS;
    const full = {
      ...shell,
      [s.activeTab]: 1,
      [s.rows]: 6,
      [s.outcomeGroups]: 2,
      [s.inspector]: 1,
      [s.atoms]: 5,
    };
    const clicks: string[] = [];
    await expect(terraform.assert(stubPage(full, clicks))).resolves.toBeUndefined();
    expect(clicks).toEqual([s.inspect]);
    await expect(terraform.assert(stubPage({ ...full, [s.rows]: 5 }))).rejects.toThrow(
      "only 5 findings",
    );
    await expect(terraform.assert(stubPage({ ...full, [s.outcomeGroups]: 1 }))).rejects.toThrow(
      "1 outcome badges",
    );
    await expect(terraform.assert(stubPage({ ...full, [s.atoms]: 2 }))).rejects.toThrow(
      "only 2 atoms",
    );
  });
});
