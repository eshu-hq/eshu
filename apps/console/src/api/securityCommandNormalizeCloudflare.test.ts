import { describe, expect, it } from "vitest";

import { normalizeCloudflareRecords } from "./securityCommandNormalize";

describe("normalizeCloudflareRecords WAF ruleset detail", () => {
  it("hydrates zone/phase/rule detail from the edge/cloudflare payload", () => {
    const records = normalizeCloudflareRecords([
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
        ],
        state: "enabled",
      },
    ]);
    expect(records).toHaveLength(1);
    expect(records[0].zone_id).toBe("zone-1");
    expect(records[0].zone_name).toBe("example.com");
    expect(records[0].phase).toBe("http_request_firewall_managed");
    expect(records[0].kind).toBe("zone");
    expect(records[0].rule_count).toBe(2);
    expect(records[0].enabled_rule_count).toBe(1);
    expect(records[0].rule_summaries?.[0].description).toBe("Block known bad bots");
    expect(records[0].managed_ruleset_refs).toEqual(["managed-owasp-core"]);
  });

  it("hydrates rule detail from JSON-string properties on the inventory fallback", () => {
    const records = normalizeCloudflareRecords([
      {
        uid: "cf:waf:2",
        resource_type: "cloudflare_waf_ruleset",
        name: "default",
        properties: {
          zone_name: "example.com",
          phase: "http_ratelimit",
          rule_count: 1,
          enabled_rule_count: 1,
          action_counts_json: '{"block":1}',
          rule_summaries_json: '[{"rule_id":"r-1","action":"block","enabled":true}]',
        },
      },
    ]);
    expect(records[0].phase).toBe("http_ratelimit");
    expect(records[0].action_counts?.block).toBe(1);
    expect(records[0].rule_summaries?.[0].rule_id).toBe("r-1");
  });

  it("fails closed on malformed JSON-string rule detail", () => {
    const records = normalizeCloudflareRecords([
      {
        uid: "cf:waf:3",
        resource_type: "cloudflare_waf_ruleset",
        name: "default",
        properties: { rule_summaries_json: "[not json", action_counts_json: "{not json" },
      },
    ]);
    expect(records[0].rule_summaries).toBeUndefined();
    expect(records[0].action_counts).toBeUndefined();
  });
});
