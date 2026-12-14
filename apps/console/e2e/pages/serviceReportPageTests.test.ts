// e2e/pages/serviceReportPageTests.test.ts
// Companion unit tests verifying the /service-report Playwright page specs
// stay registered and enforce the zero-inactive-tab-request invariant.

import type { Page } from "playwright";
import { describe, expect, it, vi } from "vitest";
import { allTests } from "../allPageTests.ts";
import { pageTest as serviceReportTest } from "./serviceReport.e2e.ts";
import { pageTest as serviceReportPaymentsTest } from "./serviceReportPayments.e2e.ts";

describe("serviceReport e2e page specs", () => {
  it("registers both service-report page specs in allTests with distinct paths and labels", () => {
    expect(serviceReportTest.path).toBe("/service-report");
    expect(serviceReportPaymentsTest.path).toBe("/service-report/payments-api");
    expect(serviceReportTest.label).not.toBe(serviceReportPaymentsTest.label);
    expect(allTests).toContain(serviceReportTest);
    expect(allTests).toContain(serviceReportPaymentsTest);
  });

  it("rejects premature /context requests emitted during reload while Tab 1 is active", async () => {
    const listeners: Array<(req: { url(): string }) => void> = [];
    const fakePage = {
      getByRole: vi.fn((role: string) => ({
        allTextContents: vi.fn(async () =>
          role === "tab"
            ? [
                "Investigation Packet & Citations",
                "Runtime Context & Infrastructure",
                "Evidence Gaps & Raw Sections",
              ]
            : [],
        ),
        click: vi.fn(async () => undefined),
      })),
      on: vi.fn((event: string, cb: (req: { url(): string }) => void) => {
        if (event === "request") listeners.push(cb);
      }),
      reload: vi.fn(async () => {
        for (const cb of listeners) {
          cb({
            url: () =>
              "http://127.0.0.1:4173/eshu-api/api/v0/services/checkout-service/context?evidence_detail=handles",
          });
        }
      }),
      waitForSelector: vi.fn(async () => undefined),
    } as unknown as Page;

    await expect(serviceReportTest.assert(fakePage)).rejects.toThrow(
      /context tab fired 1 request\(s\) while packet tab was active/,
    );
  });

  it("passes when /context is fetched only after clicking Runtime Context & Infrastructure", async () => {
    const listeners: Array<(req: { url(): string }) => void> = [];
    const fakePage = {
      getByRole: vi.fn((role: string, opts?: { name?: string }) => ({
        allTextContents: vi.fn(async () =>
          role === "tab"
            ? [
                "Investigation Packet & Citations",
                "Runtime Context & Infrastructure",
                "Evidence Gaps & Raw Sections",
              ]
            : [],
        ),
        click: vi.fn(async () => {
          if (opts?.name === "Runtime Context & Infrastructure") {
            for (const cb of listeners) {
              cb({
                url: () =>
                  "http://127.0.0.1:4173/eshu-api/api/v0/services/checkout-service/context?downstream_read_limit=25&evidence_detail=handles",
              });
            }
          }
        }),
      })),
      on: vi.fn((event: string, cb: (req: { url(): string }) => void) => {
        if (event === "request") listeners.push(cb);
      }),
      reload: vi.fn(async () => undefined),
      waitForSelector: vi.fn(async () => undefined),
    } as unknown as Page;

    await expect(serviceReportTest.assert(fakePage)).resolves.toBeUndefined();
  });
});
