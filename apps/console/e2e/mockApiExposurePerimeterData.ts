// mockApiExposurePerimeterData.ts — Synthetic AWS Security Group and Cloudflare
// Edge fixtures for Playwright E2E mocks (#12795). All IDs and domains are fictional.

export interface MockSecurityGroupWire {
  readonly account_id: string;
  readonly account_name: string;
  readonly arn: string;
  readonly attached_eni_count: number;
  readonly attachments: readonly {
    readonly eni_id: string;
    readonly eni_uid: string;
    readonly resource_id?: string;
    readonly resource_name?: string;
    readonly resource_type?: string;
    readonly resource_uid?: string;
  }[];
  readonly egress_rule_count: number;
  readonly egress_rules: readonly {
    readonly direction: string;
    readonly endpoint: string;
    readonly endpoint_type: string;
    readonly from_port?: number;
    readonly ip_protocol: string;
    readonly is_internet: boolean;
    readonly rule_uid: string;
    readonly source_kind: string;
    readonly to_port?: number;
  }[];
  readonly ingress_rule_count: number;
  readonly ingress_rules: readonly {
    readonly direction: string;
    readonly endpoint: string;
    readonly endpoint_type: string;
    readonly from_port?: number;
    readonly ip_protocol: string;
    readonly is_internet: boolean;
    readonly rule_uid: string;
    readonly source_kind: string;
    readonly to_port?: number;
  }[];
  readonly internet_egress_count: number;
  readonly internet_ingress_count: number;
  readonly name: string;
  readonly region: string;
  readonly resource_id: string;
  readonly risk_flags: readonly string[];
  readonly uid: string;
}

export interface MockCloudflareDnsWire {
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

export interface MockCloudflareResourceWire {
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

export const MOCK_SECURITY_GROUPS: readonly MockSecurityGroupWire[] = [
  {
    account_id: "111122223333",
    account_name: "prod-us",
    arn: "arn:aws:ec2:us-east-1:111122223333:security-group/sg-0a1b2c3d4e5f0001",
    attached_eni_count: 3,
    attachments: [
      {
        eni_id: "eni-01010101",
        eni_uid: "aws:ec2:network-interface:us-east-1:111122223333:eni-01010101",
        resource_id: "i-0a1b2c3d4e5f0001",
        resource_name: "checkout-bastion-1",
        resource_type: "aws_ec2_instance",
        resource_uid: "aws:ec2:instance:us-east-1:111122223333:i-0a1b2c3d4e5f0001",
      },
    ],
    egress_rule_count: 1,
    egress_rules: [
      {
        direction: "egress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        ip_protocol: "-1",
        is_internet: true,
        rule_uid: "sgr-egress-0001",
        source_kind: "aws_ec2_security_group_rule",
      },
    ],
    ingress_rule_count: 3,
    ingress_rules: [
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 22,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0001-ssh",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 22,
      },
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 5432,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0001-pg",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 5432,
      },
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 443,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0001-https",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 443,
      },
    ],
    internet_egress_count: 1,
    internet_ingress_count: 3,
    name: "prod-checkout-legacy-sg",
    region: "us-east-1",
    resource_id: "sg-0a1b2c3d4e5f0001",
    risk_flags: ["db_ports", "public_all_egress", "public_non_web", "ssh"],
    uid: "aws:ec2:security-group:us-east-1:111122223333:sg-0a1b2c3d4e5f0001",
  },
  {
    account_id: "111122223333",
    account_name: "prod-us",
    arn: "arn:aws:ec2:us-east-1:111122223333:security-group/sg-0a1b2c3d4e5f0002",
    attached_eni_count: 2,
    attachments: [
      {
        eni_id: "eni-02020202",
        eni_uid: "aws:ec2:network-interface:us-east-1:111122223333:eni-02020202",
        resource_id: "alb-checkout-prod",
        resource_name: "checkout-prod-alb",
        resource_type: "aws_elbv2_load_balancer",
        resource_uid: "aws:elbv2:load-balancer:us-east-1:111122223333:alb-checkout-prod",
      },
    ],
    egress_rule_count: 1,
    egress_rules: [
      {
        direction: "egress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        ip_protocol: "-1",
        is_internet: true,
        rule_uid: "sgr-egress-0002",
        source_kind: "aws_ec2_security_group_rule",
      },
    ],
    ingress_rule_count: 2,
    ingress_rules: [
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 8443,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0002-alt",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 8443,
      },
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 443,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0002-https",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 443,
      },
    ],
    internet_egress_count: 1,
    internet_ingress_count: 2,
    name: "prod-edge-origin-sg",
    region: "us-east-1",
    resource_id: "sg-0a1b2c3d4e5f0002",
    risk_flags: ["public_all_egress", "public_non_web"],
    uid: "aws:ec2:security-group:us-east-1:111122223333:sg-0a1b2c3d4e5f0002",
  },
  {
    account_id: "444455556666",
    account_name: "staging-us",
    arn: "arn:aws:ec2:us-west-2:444455556666:security-group/sg-0a1b2c3d4e5f0003",
    attached_eni_count: 1,
    attachments: [],
    egress_rule_count: 1,
    egress_rules: [],
    ingress_rule_count: 1,
    ingress_rules: [
      {
        direction: "ingress",
        endpoint: "0.0.0.0/0",
        endpoint_type: "cidr_block",
        from_port: 22,
        ip_protocol: "tcp",
        is_internet: true,
        rule_uid: "sgr-in-0003-ssh",
        source_kind: "aws_ec2_security_group_rule",
        to_port: 22,
      },
    ],
    internet_egress_count: 0,
    internet_ingress_count: 1,
    name: "staging-admin-ssh-sg",
    region: "us-west-2",
    resource_id: "sg-0a1b2c3d4e5f0003",
    risk_flags: ["public_non_web", "ssh"],
    uid: "aws:ec2:security-group:us-west-2:444455556666:sg-0a1b2c3d4e5f0003",
  },
  {
    account_id: "444455556666",
    account_name: "staging-us",
    arn: "arn:aws:ec2:us-west-2:444455556666:security-group/sg-0a1b2c3d4e5f0004",
    attached_eni_count: 0,
    attachments: [],
    egress_rule_count: 0,
    egress_rules: [],
    ingress_rule_count: 1,
    ingress_rules: [],
    internet_egress_count: 0,
    internet_ingress_count: 0,
    name: "staging-orphaned-db-sg",
    region: "us-west-2",
    resource_id: "sg-0a1b2c3d4e5f0004",
    risk_flags: ["unused"],
    uid: "aws:ec2:security-group:us-west-2:444455556666:sg-0a1b2c3d4e5f0004",
  },
];

export const MOCK_CLOUDFLARE_DNS_RECORDS: readonly MockCloudflareDnsWire[] = [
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

export const MOCK_CLOUDFLARE_ZONES: readonly MockCloudflareResourceWire[] = [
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

export const MOCK_CLOUDFLARE_WAF_RULESETS: readonly MockCloudflareResourceWire[] = [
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
];

export const MOCK_CLOUDFLARE_ACCESS_APPS: readonly MockCloudflareResourceWire[] = [
  {
    account_id: "cf-acct-prod-01",
    name: "ops-admin-console",
    resource_id: "app-access-001",
    resource_type: "cloudflare_access_app",
    state: "active",
    uid: "cloudflare:access_app:cf-acct-prod-01:app-access-001",
  },
];
