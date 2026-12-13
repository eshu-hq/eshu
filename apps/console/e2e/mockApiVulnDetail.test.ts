import { describe, expect, it } from "vitest";

import { EshuApiClient } from "../src/api/client";
import { loadAdvisoryCveCorrelation } from "../src/api/cveCorrelation";
import { loadSupplyChainImpactPacket } from "../src/api/investigationPacket";
import {
  loadVulnerabilityDetail,
  loadVulnerabilityImpactFindingsPage,
} from "../src/api/vulnerability";
import { inspectionRequest } from "../src/test/inspectionRequest";
import { vulnDetailMockResponse } from "./mockApiVulnDetail.ts";

function mockClient(): EshuApiClient {
  return new EshuApiClient({
    baseUrl: "http://mock.test",
    fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const req = inspectionRequest(input, init);
      const url = new URL(req.url);
      const result = vulnDetailMockResponse(url.pathname, req.method, url.searchParams);
      if (result === null) {
        return Response.json(
          { detail: `unmocked ${url.pathname}`, error: "Not Found" },
          { status: 404 },
        );
      }
      return Response.json(result.body, { status: result.status });
    },
  });
}

describe("vulnDetailMockResponse", () => {
  it("leaves boot-time /supply-chain/impact/findings (without cve_id/advisory_id) untouched", () => {
    expect(
      vulnDetailMockResponse(
        "/api/v0/supply-chain/impact/findings",
        "GET",
        new URLSearchParams("impact_status=affected_derived"),
      ),
    ).toBeNull();
    expect(
      vulnDetailMockResponse(
        "/api/v0/supply-chain/vulnerabilities/CVE-2024-0001",
        "POST",
        new URLSearchParams(),
      ),
    ).toBeNull();
  });

  it("serves Go EvidenceRow advisory detail, 404 unknown, and 400 empty id", async () => {
    const client = mockClient();
    const detail = await loadVulnerabilityDetail(client, "CVE-2024-0001");
    expect(detail.provenance).toBe("live");
    expect(detail.kev).toBe(true);
    expect(detail.kevEntries[0]?.dueDate).toBe("2024-05-06");
    expect(detail.sourceDisagreements).toHaveLength(1);
    expect(detail.affectedProducts).toHaveLength(1);
    expect(detail.packages.map((p) => p.name)).toContain("sample-lib");

    const medium = await loadVulnerabilityDetail(client, "CVE-2024-medium");
    expect(medium.truncation.truncated).toBe(true);
    expect(medium.truncation.affectedProductCount).toBe(64);

    const ghsa = await loadVulnerabilityDetail(client, "GHSA-yyyy");
    expect(ghsa.cveIds).toEqual([]);
    expect(ghsa.ghsaIds).toEqual(["GHSA-yyyy"]);

    expect(
      vulnDetailMockResponse(
        "/api/v0/supply-chain/vulnerabilities/CVE-1999-99999",
        "GET",
        new URLSearchParams(),
      ),
    ).toEqual({
      status: 404,
      body: { error: "Not Found", detail: "vulnerability not found" },
    });

    expect(
      vulnDetailMockResponse("/api/v0/supply-chain/vulnerabilities/", "GET", new URLSearchParams()),
    ).toEqual({
      status: 400,
      body: { error: "Bad Request", detail: "advisory_id is required" },
    });
  });

  it("pages advisory-scoped impact findings with cursors, package_id filtering, and Go detail/limit validation", async () => {
    const client = mockClient();
    const page1 = await loadVulnerabilityImpactFindingsPage(client, "CVE-2024-0001", { limit: 2 });
    expect(page1.rows).toHaveLength(2);
    expect(page1.rows[0]?.serviceIds).toEqual(["checkout-service"]);
    expect(page1.rows[0]?.workloadIds).toEqual(["workload:checkout-service"]);
    expect(page1.truncated).toBe(true);
    expect(page1.nextCursor).toBe("finding:002");

    const page2 = await loadVulnerabilityImpactFindingsPage(client, "CVE-2024-0001", {
      cursor: page1.nextCursor ?? undefined,
      limit: 2,
    });
    expect(page2.rows).toHaveLength(1);
    expect(page2.rows[0]?.impactStatus).toBe("not_affected_known_fixed");
    expect(page2.truncated).toBe(false);
    expect(page2.nextCursor).toBeNull();

    const pkgScoped = await loadVulnerabilityImpactFindingsPage(client, "CVE-2024-0001", {
      limit: 10,
      packageId: "pkg:npm/undici",
    });
    expect(pkgScoped.rows.map((r) => r.findingId)).toEqual(["finding:002"]);

    // Exact case-sensitive cve_id and package_id match (matches Go SQL predicates)
    const wrongCase = await loadVulnerabilityImpactFindingsPage(client, "CVE-2024-0001", {
      limit: 10,
      packageId: "PKG:NPM/UNDICI",
    });
    expect(wrongCase.rows).toHaveLength(0);
    const lowercaseCveRaw = vulnDetailMockResponse(
      "/api/v0/supply-chain/impact/findings",
      "GET",
      new URLSearchParams("cve_id=cve-2024-0001&limit=10"),
    );
    expect(((lowercaseCveRaw?.body.data as { findings: unknown[] }).findings ?? []).length).toBe(0);

    // detail=handles omits service_ids, workload_ids, and environments like Go FindingHandleRow
    const handlesRes = vulnDetailMockResponse(
      "/api/v0/supply-chain/impact/findings",
      "GET",
      new URLSearchParams("cve_id=CVE-2024-0001&detail=handles&limit=1"),
    );
    expect(handlesRes?.status).toBe(200);
    const firstHandle = ((handlesRes?.body.data as { findings: Record<string, unknown>[] })
      .findings ?? [])[0];
    expect(firstHandle?.service_ids).toBeUndefined();
    expect(firstHandle?.workload_ids).toBeUndefined();
    expect(firstHandle?.environments).toBeUndefined();

    // Go 400 validation for limit and detail
    expect(
      vulnDetailMockResponse(
        "/api/v0/supply-chain/impact/findings",
        "GET",
        new URLSearchParams("cve_id=CVE-2024-0001"),
      ),
    ).toEqual({ status: 400, body: { error: "Bad Request", detail: "limit is required" } });
    expect(
      vulnDetailMockResponse(
        "/api/v0/supply-chain/impact/findings",
        "GET",
        new URLSearchParams("cve_id=CVE-2024-0001&limit=201"),
      ),
    ).toEqual({
      status: 400,
      body: { error: "Bad Request", detail: "limit must be between 1 and 200" },
    });
    expect(
      vulnDetailMockResponse(
        "/api/v0/supply-chain/impact/findings",
        "GET",
        new URLSearchParams("cve_id=CVE-2024-0001&limit=10&detail=bogus"),
      ),
    ).toMatchObject({
      status: 400,
      body: {
        error: {
          code: "invalid_argument",
          message: "detail must be one of: handles, summary, full",
        },
      },
    });
  });

  it("serves investigation packet and 6-stage CVE correlation (with Go 400 validation)", async () => {
    const client = mockClient();
    const packet = await loadSupplyChainImpactPacket(client, {
      cveId: "CVE-2024-0001",
      packageId: "sample-lib",
      maxSourceFacts: 50,
    });
    expect(packet.packet.schema).toBe("investigation_evidence_packet.v2");
    expect(packet.packet.packetId).toBe("investigation-evidence-packet:CVE-2024-0001:sample-lib");

    const corr = await loadAdvisoryCveCorrelation(client, "CVE-2024-0001");
    expect(corr.cveId).toBe("CVE-2024-0001");
    expect(corr.summary.codeReposCount).toBe(2);
    expect(corr.summary.correlatesCodeAndCloud).toBe(true);
    expect(corr.missingBridges).toHaveLength(1);

    expect(
      vulnDetailMockResponse(
        "/api/v0/security/cve/not-a-cve/correlation",
        "GET",
        new URLSearchParams(),
      ),
    ).toEqual({
      status: 400,
      body: {
        error: "Bad Request",
        detail: "cve_id must match CVE-YYYY-NNNN (at least 4 digits)",
      },
    });
  });

  it("surfaces Go plain WriteError detail through EshuApiClient and workbench loaders", async () => {
    const client = mockClient();

    const missing = await loadVulnerabilityDetail(client, "CVE-1999-99999");
    expect(missing.provenance).toBe("unavailable");
    expect(missing.errorDetail).toBe("HTTP 404: vulnerability not found");

    await expect(
      loadVulnerabilityImpactFindingsPage(client, "CVE-2024-0001", { limit: 201 }),
    ).rejects.toThrow("HTTP 400: limit must be between 1 and 200");

    await expect(loadAdvisoryCveCorrelation(client, "not-a-cve")).rejects.toThrow(
      "cve_id must match CVE-YYYY-NNNN (at least 4 digits)",
    );
  });
});
