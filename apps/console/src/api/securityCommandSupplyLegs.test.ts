import { describe, expect, it } from "vitest";

import { EshuApiHttpError, type EshuApiClient } from "./client";
import { loadDependabotReconciliations, loadSupplyChainWorkspace } from "./securityCommand";
import { clearSecurityCommandCache } from "./securityCommandCache";

describe("securityCommand supply-chain and Dependabot per-leg failure flags", () => {
  it("flags cveUnavailable and kevTruncated independently without collapsing to healthy empty", async () => {
    clearSecurityCommandCache();
    const client = {
      get: async (path: string) => {
        if (path.includes("group_by=cve_id")) {
          throw new EshuApiHttpError(503, { code: "unavailable", message: "cve leg down" });
        }
        if (path.includes("severity=critical")) {
          return {
            data: {
              findings: Array.from({ length: 50 }, (_, idx) => ({
                cve_id: `CVE-2026-${1000 + idx}`,
                severity: "CRITICAL",
              })),
            },
            error: null,
            truth: null,
          };
        }
        return { data: { buckets: [], findings: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    const data = await loadSupplyChainWorkspace(client, "precise");
    expect(data.cveUnavailable).toBe(true);
    expect(data.kevUnavailable).toBe(false);
    expect(data.kevTruncated).toBe(true);
    expect(data.kevFindings).toHaveLength(50);
  });

  it("flags countUnavailable when /reconciliations/count fails while inventory succeeds", async () => {
    clearSecurityCommandCache();
    const client = {
      get: async (path: string) => {
        if (path.includes("/reconciliations/count")) {
          throw new EshuApiHttpError(503, { code: "unavailable", message: "count leg down" });
        }
        return { data: { buckets: [], reconciliations: [] }, error: null, truth: null };
      },
    } as unknown as EshuApiClient;

    const data = await loadDependabotReconciliations(client);
    expect(data.countUnavailable).toBe(true);
  });

  it("caps in-flight supply-chain and Dependabot requests at 2 concurrent calls with 30s timeout", async () => {
    clearSecurityCommandCache();
    let inFlight = 0;
    let peakInFlight = 0;
    const timeouts: (number | undefined)[] = [];
    const client = {
      get: async (_path: string, options?: { readonly timeoutMs?: number }) => {
        inFlight += 1;
        peakInFlight = Math.max(peakInFlight, inFlight);
        timeouts.push(options?.timeoutMs);
        await Promise.resolve();
        inFlight -= 1;
        return {
          data: { buckets: [], findings: [], reconciliations: [] },
          error: null,
          truth: null,
        };
      },
    } as unknown as EshuApiClient;

    await loadSupplyChainWorkspace(client, "precise");
    await loadDependabotReconciliations(client);

    expect(peakInFlight).toBeLessThanOrEqual(2);
    expect(timeouts.length).toBeGreaterThanOrEqual(8);
    expect(timeouts.every((ms) => ms === 30_000)).toBe(true);
  });

  it("starts subsequent legs immediately as slots free without head-of-line blocking behind a slow leg", async () => {
    clearSecurityCommandCache();
    let releaseSlowEcosystem!: () => void;
    const slowEcosystem = new Promise<void>((resolve) => {
      releaseSlowEcosystem = resolve;
    });
    const started: string[] = [];
    let inFlight = 0;
    let peakInFlight = 0;

    const client = {
      get: async (path: string) => {
        started.push(path);
        inFlight += 1;
        peakInFlight = Math.max(peakInFlight, inFlight);
        try {
          if (path.includes("group_by=ecosystem")) {
            await slowEcosystem;
          } else {
            await Promise.resolve();
          }
          return { data: { buckets: [], findings: [] }, error: null, truth: null };
        } finally {
          inFlight -= 1;
        }
      },
    } as unknown as EshuApiClient;

    const pending = loadSupplyChainWorkspace(client, "precise");
    // Wait a few microtasks so leg 2 (cve_id) and both KEV legs can run while
    // leg 1 (ecosystem) is still pending in slot 1.
    for (let i = 0; i < 6; i += 1) {
      await Promise.resolve();
    }

    expect(started.some((p) => p.includes("severity=critical"))).toBe(true);
    expect(started.some((p) => p.includes("severity=high"))).toBe(true);
    expect(peakInFlight).toBeLessThanOrEqual(2);

    releaseSlowEcosystem();
    await pending;
  });
});
