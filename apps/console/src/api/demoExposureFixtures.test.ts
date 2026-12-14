import { describe, expect, it } from "vitest";

import { demoExposureResponse } from "./demoExposureFixtures";
import { demoResponse } from "./demoRouter";

describe("demoExposureFixtures", () => {
  it("serves compute posture summary rollups, totals, pagination, and Go-exact 400 errors", () => {
    const ok = demoExposureResponse(
      "/api/v0/security/compute-posture/summary",
      new URLSearchParams("group_by=exposure_tier&limit=2&offset=0"),
    );
    expect(ok?.ok).toBe(true);
    if (!ok || !ok.ok) return;
    const groups = ok.data.groups as { readonly key: string; readonly resource_count: number }[];
    expect(groups).toHaveLength(2);
    expect(ok.data.truncated).toBe(true);
    expect(ok.data.next_offset).toBe(2);
    expect((ok.data.totals as { readonly total_resources: number }).total_resources).toBe(6);

    const badEnv = demoExposureResponse(
      "/api/v0/security/compute-posture/summary",
      new URLSearchParams("env=STAGING"),
    );
    expect(badEnv).toEqual({
      capability: "security.compute_posture.summary",
      detail: "env must be one of PROD, NON-PROD, or UNKNOWN",
      ok: false,
    });

    const badGroup = demoExposureResponse(
      "/api/v0/security/compute-posture/summary",
      new URLSearchParams("group_by=bogus"),
    );
    expect(badGroup).toEqual({
      capability: "security.compute_posture.summary",
      detail:
        "group_by must be one of platform, account_id, env, resource_type, exposure_tier, or eol_status",
      ok: false,
    });
  });

  it("filters and sorts compute posture list matching Go ORDER BY and env normalization", () => {
    const res = demoExposureResponse(
      "/api/v0/security/compute-posture",
      new URLSearchParams("env=PRODUCTION&eol_only=true"),
    );
    expect(res?.ok).toBe(true);
    if (!res || !res.ok) return;
    const items = res.data.items as {
      readonly critical_count: number;
      readonly env: string;
      readonly eol_status: string;
      readonly resource_id: string;
    }[];
    expect(items).toHaveLength(1);
    expect(items[0]?.resource_id).toBe("i-0a1b2c3d4e5f0001");
    expect(items[0]?.env).toBe("PROD");
    expect(items[0]?.eol_status).toBe("EOL");

    const badBool = demoExposureResponse(
      "/api/v0/security/compute-posture",
      new URLSearchParams("has_public_exploit=maybe"),
    );
    expect(badBool).toEqual({
      capability: "security.compute_posture.list",
      detail: "has_public_exploit must be a boolean (true or false)",
      ok: false,
    });
  });

  it("handles security groups filtering, include_rules=false, sorting, and Go-exact 400s", () => {
    const res = demoExposureResponse(
      "/api/v0/security/network/security-groups",
      new URLSearchParams("risk=ssh&include_rules=false"),
    );
    expect(res?.ok).toBe(true);
    if (!res || !res.ok) return;
    const sgs = res.data.security_groups as {
      readonly ingress_rules: readonly unknown[];
      readonly name: string;
      readonly risk_flags: readonly string[];
    }[];
    expect(sgs.length).toBeGreaterThanOrEqual(2);
    expect(sgs[0]?.name).toBe("prod-checkout-legacy-sg");
    expect(sgs[0]?.ingress_rules).toEqual([]);

    const badRisk = demoExposureResponse(
      "/api/v0/security/network/security-groups",
      new URLSearchParams("risk=invalid"),
    );
    expect(badRisk).toEqual({
      capability: "security.network.security_groups",
      detail: "risk must be one of public_non_web, public_all_egress, ssh, db_ports, unused",
      ok: false,
    });

    const longRegion = demoExposureResponse(
      "/api/v0/security/network/security-groups",
      new URLSearchParams(`region=${"a".repeat(65)}`),
    );
    expect(longRegion).toEqual({
      capability: "security.network.security_groups",
      detail: "region must be 1..64 characters",
      ok: false,
    });
  });

  it("handles Cloudflare edge sections, section_pagination, origin bypass filters, and router dispatch", async () => {
    const res = await demoResponse(
      "/api/v0/security/edge/cloudflare",
      "GET",
      new URLSearchParams("origin_bypass_state=bypass_risk&section=all"),
      undefined,
    );
    expect(res?.error).toBeUndefined();
    const data = res?.data as {
      readonly dns_records: readonly { readonly origin_bypass_risk: boolean }[];
      readonly summary: { readonly origin_bypass_risks: number };
      readonly waf_rulesets: readonly unknown[];
    };
    expect(data.dns_records).toHaveLength(2);
    expect(data.dns_records.every((r) => r.origin_bypass_risk)).toBe(true);
    expect(data.summary.origin_bypass_risks).toBe(2);
    expect(data.waf_rulesets.length).toBeGreaterThanOrEqual(1);

    const badSec = await demoResponse(
      "/api/v0/security/edge/cloudflare",
      "GET",
      new URLSearchParams("section=invalid"),
      undefined,
    );
    expect(badSec?.error?.code).toBe("invalid_argument");
    expect(badSec?.error?.message).toBe(
      "section must be one of all, dns_records, zones, waf_rulesets, access_apps",
    );

    const invTrunc = demoExposureResponse(
      "/api/v0/security/edge/cloudflare",
      new URLSearchParams("section=all&q=checkout&limit=1"),
    );
    expect(invTrunc?.ok).toBe(true);
    if (invTrunc?.ok) {
      expect(invTrunc.data.truncated).toBe(true);
      expect(invTrunc.data.next_offset).toBeUndefined();
      const pg = invTrunc.data.pagination as { readonly next_args?: Record<string, unknown> };
      expect(pg.next_args).toEqual({ limit: 1, offset: 1, section: "zones" });
    }
  });
});
