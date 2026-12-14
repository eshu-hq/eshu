import { describe, expect, it } from "vitest";

import { demoResponse } from "./demoRouter";
import { demoServiceReportResponse } from "./demoServiceReportFixtures";

describe("demoServiceReportFixtures", () => {
  it("serves a wire-faithful investigation packet with Go-canonical coverage_summary, families, and roles", () => {
    const result = demoServiceReportResponse(
      "/api/v0/investigations/services/checkout-service",
      new URLSearchParams(),
    );
    expect(result?.ok).toBe(true);
    if (result?.ok !== true) return;
    const data = result.data as Record<string, unknown>;
    expect(data["service_name"]).toBe("checkout-service");
    expect(data["service_context_path"]).toBe("/api/v0/services/checkout-service/context");
    const cov = data["coverage_summary"] as Record<string, unknown>;
    expect(cov["result_limit"]).toBe(50);
    expect(cov["downstream_read_limit"]).toBe(25);
    expect(cov["evidence_file_read_limit"]).toBe(5000);
    expect(data["evidence_families_found"]).toEqual(["api_surface", "deployment_lanes"]);
    const repos = data["repositories_with_evidence"] as Record<string, unknown>[];
    expect(repos[0]?.["repo_id"]).toBe("repository:checkout-service");
    expect(repos[0]?.["roles"]).toEqual(["service_owner", "deployment_source"]);
    expect(JSON.stringify(data)).not.toContain("arn:aws");
  });

  it("defaults downstream_read_limit to 25 when omitted and bounds dependents without truncating infra", () => {
    const omitted = demoServiceReportResponse(
      "/api/v0/services/checkout-service/context",
      new URLSearchParams(),
    );
    expect(omitted?.ok).toBe(true);
    if (omitted?.ok !== true) return;
    const omittedData = omitted.data as Record<string, unknown>;
    expect((omittedData["infrastructure"] as unknown[]).length).toBe(3);
    expect((omittedData["cloud_resources"] as unknown[]).length).toBe(2);
    expect((omittedData["dependents"] as unknown[]).length).toBe(2);
    expect(
      ((omittedData["deployment_evidence"] as Record<string, unknown>)["artifacts"] as unknown[])
        .length,
    ).toBe(1);

    const bounded = demoServiceReportResponse(
      "/api/v0/services/checkout-service/context",
      new URLSearchParams("downstream_read_limit=1&evidence_detail=handles"),
    );
    expect(bounded?.ok).toBe(true);
    if (bounded?.ok !== true) return;
    const boundedData = bounded.data as Record<string, unknown>;
    expect((boundedData["dependents"] as unknown[]).length).toBe(1);
    expect(boundedData["dependents_truncated"]).toBe(true);
    expect((boundedData["infrastructure"] as unknown[]).length).toBe(3);
    expect(boundedData["partial_reasons"]).toEqual([
      "demo fixture omits provisioning chains",
      "dependents_truncated",
    ]);
    const rl = boundedData["result_limits"] as Record<string, unknown>;
    expect(rl["dependent_count"]).toBe(2);
    expect(rl["truncated"]).toBe(true);
    expect(rl["cloud_resource_count"]).toBeUndefined();
    const overview = boundedData["deployment_overview"] as Record<string, unknown>;
    expect(overview["cloud_resource_count"]).toBe(2);
    const handlesArtifacts = (boundedData["deployment_evidence"] as Record<string, unknown>)[
      "artifacts"
    ] as Record<string, unknown>[];
    expect(handlesArtifacts).toHaveLength(1);
    expect(handlesArtifacts[0]?.["source_tool"]).toBeUndefined();
    expect(JSON.stringify(boundedData)).not.toMatch(/123456789012|999999999999|arn:aws:iam/);

    const zeroLimit = demoServiceReportResponse(
      "/api/v0/services/checkout-service/context",
      new URLSearchParams("downstream_read_limit=0"),
    );
    expect(zeroLimit?.ok).toBe(true);
    if (zeroLimit?.ok === true) {
      const zeroRl = (zeroLimit.data as Record<string, unknown>)["result_limits"] as Record<
        string,
        unknown
      >;
      expect(zeroRl["downstream_read_limit"]).toBe(25);
    }

    const negLimit = demoServiceReportResponse(
      "/api/v0/services/checkout-service/context",
      new URLSearchParams("downstream_read_limit=-1"),
    );
    expect(negLimit).toMatchObject({
      code: "invalid_argument",
      detail: "downstream_read_limit must be a non-negative integer",
      ok: false,
    });

    const badLimit = demoServiceReportResponse(
      "/api/v0/services/checkout-service/context",
      new URLSearchParams("downstream_read_limit=abc"),
    );
    expect(badLimit).toMatchObject({
      code: "invalid_argument",
      detail: "downstream_read_limit must be a non-negative integer",
      ok: false,
    });
  });

  it("rejects unknown demo services with Go-parity not_found error", async () => {
    const result = demoServiceReportResponse(
      "/api/v0/investigations/services/ghost",
      new URLSearchParams(),
    );
    expect(result?.ok).toBe(false);
    if (result?.ok === false) {
      expect(result.code).toBe("not_found");
    }

    const routed = await demoResponse(
      "/api/v0/investigations/services/ghost",
      "GET",
      new URLSearchParams(),
      null,
    );
    expect(routed?.error?.code).toBe("not_found");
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
