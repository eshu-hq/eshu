import { describe, expect, it } from "vitest";

import { loadAdvisoryCveCorrelation } from "./cveCorrelation";
import { createDemoApiClient } from "./demoClient";
import { loadSupplyChainImpactPacket } from "./investigationPacket";
import { loadVulnerabilityImpactFindingsPage } from "./vulnerability";

describe("demo vulnerability workbench routes", () => {
  it("returns CVE-specific 6-stage correlation and rejects malformed CVE IDs", async () => {
    const client = createDemoApiClient();
    const flagship = await loadAdvisoryCveCorrelation(client, "CVE-2025-55182");
    expect(flagship.cveId).toBe("CVE-2025-55182");
    expect(flagship.summary.correlatesCodeAndCloud).toBe(true);
    expect(flagship.summary.codeReposCount).toBe(1);

    const other = await loadAdvisoryCveCorrelation(client, "CVE-2024-0001");
    expect(other.cveId).toBe("CVE-2024-0001");
    expect(other.summary.correlatesCodeAndCloud).toBe(false);
    expect(other.summary.codeReposCount).toBe(1);
    expect(other.missingBridges[0]?.code).toBe("no_cloud_findings");

    await expect(loadAdvisoryCveCorrelation(client, "not-a-cve")).rejects.toThrow(
      "cve_id must match CVE-YYYY-NNNN (at least 4 digits)",
    );
  });

  it("serves a valid supply-chain impact investigation packet in demo mode", async () => {
    const client = createDemoApiClient();
    const res = await loadSupplyChainImpactPacket(client, {
      cveId: "CVE-2025-55182",
      packageId: "pkg:npm/react-server-dom",
      maxSourceFacts: 50,
    });
    expect(res.packet.schema).toBe("investigation_evidence_packet.v2");
    expect(res.packet.packetId).toBe(
      "investigation-evidence-packet:CVE-2025-55182:pkg:npm/react-server-dom",
    );
    expect(res.packet.validation.valid).toBe(true);
  });

  it("filters demo impact findings by package_id and decodes service_ids", async () => {
    const client = createDemoApiClient();
    const matched = await loadVulnerabilityImpactFindingsPage(client, "CVE-2025-55182", {
      limit: 25,
      packageId: "pkg:npm/react-server-dom",
    });
    expect(matched.rows).toHaveLength(2);
    expect(matched.rows[0]?.serviceIds).toEqual(["checkout-service"]);
    expect(matched.rows[0]?.workloadIds).toEqual(["workload:checkout-service"]);

    const unmatched = await loadVulnerabilityImpactFindingsPage(client, "CVE-2025-55182", {
      limit: 25,
      packageId: "pkg:npm/nonexistent",
    });
    expect(unmatched.rows).toHaveLength(0);
  });
});
