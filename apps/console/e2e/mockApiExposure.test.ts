import { describe, expect, it } from "vitest";

import {
  buildCloudflareEdgeResponse,
  buildComputePostureListResponse,
  buildComputePostureSummaryResponse,
  buildSecurityGroupsResponse,
} from "./mockApiExposure.ts";

describe("mockApiExposure wire fidelity", () => {
  it("builds compute posture summary and list responses with Go-exact validation", () => {
    const sum = buildComputePostureSummaryResponse(
      new URLSearchParams("group_by=exposure_tier&limit=2&offset=0"),
    );
    expect(sum.status).toBe(200);
    if (sum.status !== 200) return;
    expect((sum.data.groups as unknown[]).length).toBe(2);
    expect(sum.data.truncated).toBe(true);
    expect(sum.data.next_offset).toBe(2);

    const list = buildComputePostureListResponse(new URLSearchParams("limit=2&offset=0"));
    expect(list.status).toBe(200);
    if (list.status !== 200) return;
    const items = list.data.items as { readonly critical_count: number }[];
    expect(items).toHaveLength(2);
    expect(items[0]!.critical_count).toBeGreaterThanOrEqual(items[1]!.critical_count);

    const bad = buildComputePostureListResponse(new URLSearchParams("scan_status=BOGUS"));
    expect(bad.status).toBe(400);
    if (bad.status === 400) {
      expect(bad.error).toBe(
        "scan_status must be one of ACTIVE, INACTIVE, UNSUPPORTED, SUSPENDED, TRUNCATED, or UNKNOWN",
      );
    }
  });

  it("builds security groups responses with Go risk ordering and include_rules support", () => {
    const res = buildSecurityGroupsResponse(new URLSearchParams("limit=2&include_rules=false"));
    expect(res.status).toBe(200);
    if (res.status !== 200) return;
    const sgs = res.data.security_groups as {
      readonly ingress_rules: readonly unknown[];
      readonly risk_flags: readonly string[];
    }[];
    expect(sgs).toHaveLength(2);
    expect(sgs[0]!.risk_flags.length).toBeGreaterThanOrEqual(sgs[1]!.risk_flags.length);
    expect(sgs[0]!.ingress_rules).toEqual([]);
    expect(res.data.truncated).toBe(true);

    const bad = buildSecurityGroupsResponse(new URLSearchParams("risk=bad"));
    expect(bad.status).toBe(400);
  });

  it("builds Cloudflare edge responses with section_pagination and bypass state validation", () => {
    const res = buildCloudflareEdgeResponse(new URLSearchParams("section=zones&limit=1&offset=0"));
    expect(res.status).toBe(200);
    if (res.status !== 200) return;
    expect((res.data.zones as unknown[]).length).toBe(1);
    expect((res.data.dns_records as unknown[]).length).toBe(0);
    expect(res.data.truncated).toBe(true);
    expect(res.data.next_offset).toBe(1);

    const bad = buildCloudflareEdgeResponse(new URLSearchParams("origin_bypass_state=not_a_state"));
    expect(bad.status).toBe(400);
    if (bad.status === 400) {
      expect(bad.error).toBe("origin_bypass_state must be one of bypass_risk, protected, unknown");
    }

    const longQuery = buildCloudflareEdgeResponse(new URLSearchParams(`q=${"x".repeat(129)}`));
    expect(longQuery.status).toBe(400);
    if (longQuery.status === 400) {
      expect(longQuery.error).toBe("q must be 1..128 characters");
    }

    // Mirrors Go edge_cloudflare.go:225-232: when section=all and DNS is complete
    // while zones truncates, top-level pagination adopts zones' next_args and
    // top-level next_offset stays omitted.
    const invTrunc = buildCloudflareEdgeResponse(
      new URLSearchParams("section=all&q=checkout&limit=1"),
    );
    expect(invTrunc.status).toBe(200);
    if (invTrunc.status === 200) {
      expect(invTrunc.data.truncated).toBe(true);
      expect(invTrunc.data.next_offset).toBeUndefined();
      const pg = invTrunc.data.pagination as { readonly next_args?: Record<string, unknown> };
      expect(pg.next_args).toEqual({ limit: 1, offset: 1, section: "zones" });
    }
  });
});
