import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { SecurityCloudflareEdgePanel } from "./SecurityCloudflareEdgePanel";
import { normalizeCloudflareRecords } from "../../api/securityCommandNormalize";
import type { CloudflareEdgeSummary } from "../../api/securityCommandTypes";

const wafSummary: CloudflareEdgeSummary = {
  dns_records: 0,
  zones: 1,
  waf_rulesets: 1,
  access_apps: 0,
  bypass_risk_count: 0,
  records: [
    {
      uid: "cf:waf:1",
      resource_type: "cloudflare_waf_ruleset",
      name: "default",
      zone_id: "zone-1",
      zone_name: "example.com",
      phase: "http_request_firewall_managed",
      kind: "zone",
      rule_count: 2,
      enabled_rule_count: 1,
      action_counts: { block: 1, log: 1 },
      managed_ruleset_refs: ["managed-owasp-core"],
      rule_summaries: [
        {
          rule_id: "rule-1",
          action: "block",
          enabled: true,
          ref: "block-bad-bots",
          description: "Block known bad bots",
          category: "managed",
          expression_fingerprint: "sha256:abc123",
        },
        { rule_id: "rule-2", action: "log", enabled: false },
      ],
      origin_bypass_state: "unknown",
      status: "enabled",
    },
  ],
};

describe("SecurityCloudflareEdgePanel WAF rulesets", () => {
  it("renders zone, phase, and rule counts and expands rule summaries on click", () => {
    render(
      <SecurityCloudflareEdgePanel
        client={undefined}
        cf={wafSummary}
        cfFallback={false}
        onInspectHost={() => undefined}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /WAF Rulesets \(1\)/ }));

    expect(screen.getByText("example.com")).toBeTruthy();
    expect(screen.getByText(/http_request_firewall_managed/)).toBeTruthy();
    expect(screen.getByText(/1\s*\/\s*2/)).toBeTruthy();

    fireEvent.click(screen.getByText("default"));

    expect(screen.getByText("Block known bad bots")).toBeTruthy();
    expect(screen.getByText("block-bad-bots")).toBeTruthy();
    expect(screen.getByText("managed-owasp-core")).toBeTruthy();
  });

  it("normalizes WAF detail from the edge/cloudflare payload shape", () => {
    const records = normalizeCloudflareRecords([
      {
        uid: "cf:waf:1",
        resource_type: "cloudflare_waf_ruleset",
        name: "default",
        zone_id: "zone-1",
        zone_name: "example.com",
        phase: "http_ratelimit",
        kind: "zone",
        rule_count: 3,
        enabled_rule_count: 2,
        action_counts: { block: 2 },
        managed_ruleset_refs: ["managed-owasp-core"],
        rule_summaries: [
          { rule_id: "r-1", action: "block", enabled: true, description: "Rate limit login" },
        ],
        state: "enabled",
      },
    ]);
    expect(records).toHaveLength(1);
    expect(records[0].zone_name).toBe("example.com");
    expect(records[0].phase).toBe("http_ratelimit");
    expect(records[0].rule_count).toBe(3);
    expect(records[0].enabled_rule_count).toBe(2);
    expect(records[0].rule_summaries?.[0].description).toBe("Rate limit login");
    expect(records[0].action_counts?.block).toBe(2);
  });
});
