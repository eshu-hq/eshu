import { describe, expect, it } from "vitest";

import { demoResponse } from "./demoRouter";
import { demoServiceReportResponse } from "./demoServiceReportFixtures";

describe("demoServiceReportFixtures", () => {
  it("serves a wire-faithful investigation packet for demo services", () => {
    const result = demoServiceReportResponse(
      "/api/v0/investigations/services/checkout-service",
      new URLSearchParams(),
    );
    expect(result?.ok).toBe(true);
    if (result?.ok !== true) return;
    const data = result.data as Record<string, unknown>;
    expect(data["service_name"]).toBe("checkout-service");
    expect(data["service_context_path"]).toBe("/api/v0/services/checkout-service/context");
    expect(Array.isArray(data["investigation_findings"])).toBe(true);
    expect(JSON.stringify(data)).not.toContain("arn:aws");
  });

  it("serves bounded context honoring evidence_detail and read limits", () => {
    const result = demoServiceReportResponse(
      "/api/v0/services/checkout-service/context",
      new URLSearchParams("downstream_read_limit=1&evidence_detail=handles"),
    );
    expect(result?.ok).toBe(true);
    if (result?.ok !== true) return;
    const data = result.data as Record<string, unknown>;
    expect((data["infrastructure"] as unknown[]).length).toBeLessThanOrEqual(1);
    expect(JSON.stringify(data)).not.toMatch(/123456789012|999999999999|arn:aws:iam/);
  });

  it("rejects unknown demo services with a server-parity error", () => {
    const result = demoServiceReportResponse(
      "/api/v0/investigations/services/ghost",
      new URLSearchParams(),
    );
    expect(result?.ok).toBe(false);
  });

  it("routes both service-report paths through demoResponse", async () => {
    const packet = await demoResponse(
      "/api/v0/investigations/services/payments-api",
      "GET",
      new URLSearchParams(),
      null,
    );
    expect(packet?.capability).toBe("platform_impact.context_overview");
    const context = await demoResponse(
      "/api/v0/services/payments-api/context",
      "GET",
      new URLSearchParams(),
      null,
    );
    expect(context?.capability).toBe("platform_impact.context_overview");
  });
});
