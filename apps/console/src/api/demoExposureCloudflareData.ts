// api/demoExposureCloudflareData.ts
// Synthetic Cloudflare Edge DNS, zone, WAF ruleset, and Access app fixtures
// for demo mode (#12795). All IDs, domains, and fingerprints are fictional.

export interface DemoCloudflareDnsWire {
  readonly account_id: string;
  readonly downstream_toxic_host_count: number;
  readonly matched_origin_uid: string;
  readonly name: string;
  readonly origin_bypass_reason: string;
  readonly origin_bypass_risk: boolean;
  readonly origin_bypass_state: string;
  readonly proxied: boolean;
  readonly resource_id: string;
  readonly state: string;
  readonly uid: string;
}

export interface DemoCloudflareResourceWire {
  readonly account_id: string;
  readonly action_counts?: Readonly<Record<string, number>>;
  readonly enabled_rule_count?: number;
  readonly kind?: string;
  readonly managed_ruleset_refs?: readonly string[];
  readonly name: string;
  readonly phase?: string;
  readonly resource_id: string;
  readonly resource_type: string;
  readonly rule_count?: number;
  readonly rule_summaries?: readonly {
    readonly action: string;
    readonly category: string;
    readonly description: string;
    readonly enabled: boolean;
    readonly expression_fingerprint: string;
    readonly ref: string;
    readonly rule_id: string;
  }[];
  readonly rule_summaries_truncated?: boolean;
  readonly source_fact_id?: string;
  readonly state: string;
  readonly uid: string;
  readonly zone_id?: string;
  readonly zone_name?: string;
  readonly zone_uid?: string;
}

export const DEMO_CLOUDFLARE_DNS_RECORDS: readonly DemoCloudflareDnsWire[] = [
  {
    account_id: "cf-acct-prod-01",
    downstream_toxic_host_count: 2,
    matched_origin_uid: "aws:elbv2:load-balancer:us-east-1:111122223333:alb-checkout-prod",
    name: "checkout.example.test",
    origin_bypass_reason:
      "origin security group allows 0.0.0.0/0 on tcp/443 outside Cloudflare IP ranges",
    origin_bypass_risk: true,
    origin_bypass_state: "bypass_risk",
    proxied: true,
    resource_id: "dns-rec-0001",
    state: "active",
    uid: "cloudflare:dns_record:cf-acct-prod-01:dns-rec-0001",
  },
  {
    account_id: "cf-acct-prod-01",
    downstream_toxic_host_count: 1,
    matched_origin_uid: "aws:ec2:instance:us-east-1:111122223333:i-0a1b2c3d4e5f0001",
    name: "legacy-api.example.test",
    origin_bypass_reason:
      "DNS record is not proxied (gray cloud) and resolves directly to public origin",
    origin_bypass_risk: true,
    origin_bypass_state: "bypass_risk",
    proxied: false,
    resource_id: "dns-rec-0002",
    state: "active",
    uid: "cloudflare:dns_record:cf-acct-prod-01:dns-rec-0002",
  },
  {
    account_id: "cf-acct-prod-01",
    downstream_toxic_host_count: 0,
    matched_origin_uid: "aws:elbv2:load-balancer:us-east-1:111122223333:alb-payments-prod",
    name: "payments.example.test",
    origin_bypass_reason: "origin ingress restricted to Cloudflare prefix list",
    origin_bypass_risk: false,
    origin_bypass_state: "protected",
    proxied: true,
    resource_id: "dns-rec-0003",
    state: "active",
    uid: "cloudflare:dns_record:cf-acct-prod-01:dns-rec-0003",
  },
  {
    account_id: "cf-acct-stage-02",
    downstream_toxic_host_count: 0,
    matched_origin_uid: "",
    name: "docs-preview.example.test",
    origin_bypass_reason: "origin target could not be matched to a materialized cloud resource",
    origin_bypass_risk: false,
    origin_bypass_state: "unknown",
    proxied: true,
    resource_id: "dns-rec-0004",
    state: "active",
    uid: "cloudflare:dns_record:cf-acct-stage-02:dns-rec-0004",
  },
];

export const DEMO_CLOUDFLARE_ZONES: readonly DemoCloudflareResourceWire[] = [
  {
    account_id: "cf-acct-prod-01",
    name: "example.test",
    resource_id: "zone-prod-001",
    resource_type: "cloudflare_zone",
    state: "active",
    uid: "cloudflare:zone:cf-acct-prod-01:zone-prod-001",
  },
  {
    account_id: "cf-acct-stage-02",
    name: "staging.example.test",
    resource_id: "zone-stage-002",
    resource_type: "cloudflare_zone",
    state: "active",
    uid: "cloudflare:zone:cf-acct-stage-02:zone-stage-002",
  },
];

export const DEMO_CLOUDFLARE_WAF_RULESETS: readonly DemoCloudflareResourceWire[] = [
  {
    account_id: "cf-acct-prod-01",
    action_counts: { block: 4, execute: 2, log: 1 },
    enabled_rule_count: 6,
    kind: "zone",
    managed_ruleset_refs: ["cf-managed-owasp-core", "cf-managed-free-rules"],
    name: "prod-checkout-waf-custom",
    phase: "http_request_firewall_custom",
    resource_id: "rs-waf-001",
    resource_type: "cloudflare_waf_ruleset",
    rule_count: 7,
    rule_summaries: [
      {
        action: "block",
        category: "bot_protection",
        description: "Block unverified credential stuffing POSTs on checkout",
        enabled: true,
        expression_fingerprint: "sha256:fp-checkout-bot-0001",
        ref: "rule-block-bot-checkout",
        rule_id: "r-001",
      },
      {
        action: "execute",
        category: "managed_owasp",
        description: "Execute OWASP Core Ruleset with anomaly threshold 40",
        enabled: true,
        expression_fingerprint: "sha256:fp-owasp-core-0002",
        ref: "rule-exec-owasp",
        rule_id: "r-002",
      },
    ],
    rule_summaries_truncated: false,
    source_fact_id: "fact:cf:waf:rs-waf-001",
    state: "active",
    uid: "cloudflare:waf_ruleset:cf-acct-prod-01:rs-waf-001",
    zone_id: "zone-prod-001",
    zone_name: "example.test",
    zone_uid: "cloudflare:zone:cf-acct-prod-01:zone-prod-001",
  },
  {
    account_id: "cf-acct-prod-01",
    action_counts: { managed_challenge: 2 },
    enabled_rule_count: 2,
    kind: "zone",
    managed_ruleset_refs: [],
    name: "prod-rate-limit-api",
    phase: "http_ratelimit",
    resource_id: "rs-waf-002",
    resource_type: "cloudflare_waf_ruleset",
    rule_count: 2,
    rule_summaries: [
      {
        action: "managed_challenge",
        category: "rate_limit",
        description: "Challenge burst traffic above 120 req/min on /api/v0/*",
        enabled: true,
        expression_fingerprint: "sha256:fp-ratelimit-api-0003",
        ref: "rule-rl-api",
        rule_id: "r-003",
      },
    ],
    rule_summaries_truncated: false,
    source_fact_id: "fact:cf:waf:rs-waf-002",
    state: "active",
    uid: "cloudflare:waf_ruleset:cf-acct-prod-01:rs-waf-002",
    zone_id: "zone-prod-001",
    zone_name: "example.test",
    zone_uid: "cloudflare:zone:cf-acct-prod-01:zone-prod-001",
  },
];

export const DEMO_CLOUDFLARE_ACCESS_APPS: readonly DemoCloudflareResourceWire[] = [
  {
    account_id: "cf-acct-prod-01",
    name: "ops-admin-console",
    resource_id: "app-access-001",
    resource_type: "cloudflare_access_app",
    state: "active",
    uid: "cloudflare:access_app:cf-acct-prod-01:app-access-001",
  },
  {
    account_id: "cf-acct-stage-02",
    name: "staging-storybook",
    resource_id: "app-access-002",
    resource_type: "cloudflare_access_app",
    state: "active",
    uid: "cloudflare:access_app:cf-acct-stage-02:app-access-002",
  },
];
