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
});
