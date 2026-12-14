import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  exposureWorkbenchPaths,
  loadCloudflareEdgePage,
  loadComputePosturePage,
  loadComputePostureSummary,
  loadSecurityGroupsPage,
} from "./exposureWorkbench";

describe("exposureWorkbench API loaders", () => {
  it("encodes compute posture summary query params, clamps bounds, and normalizes response", async () => {
    const get = vi.fn(async (_path: string, _opts?: { readonly signal?: AbortSignal }) => ({
      data: {
        group_by: "platform",
        groups: [
          {
            critical_count: 4,
            eol_resource_count: 1,
            fix_app_dep: 3,
            fix_kernel_reboot: 2,
            fix_os_update: 5,
            high_count: 9,
            key: "AMAZON_LINUX_2",
            low_count: 4,
            medium_count: 7,
            no_fix_yet: 2,
            public_exploit_count: 3,
            resource_count: 1,
            total_findings_count: 25,
            with_fix_available_count: 1,
            with_public_exploit_count: 1,
          },
        ],
        limit: 200,
        next_offset: 1,
        offset: 0,
        totals: {
          critical_count: 4,
          critical_with_exploit_and_fix_count: 2,
          eol_resources: 1,
          fix_app_dep: 3,
          fix_kernel_reboot: 2,
          fix_os_update: 5,
          high_count: 9,
          informational_count: 1,
          low_count: 4,
          medium_count: 7,
          no_fix_yet: 2,
          public_exploit_count: 3,
          total_findings_count: 25,
          total_resources: 1,
          with_fix_available: 1,
          with_public_exploit: 1,
        },
        truncated: true,
      },
      error: null,
      truth: { capability: "security.compute_posture.summary", level: "exact" },
    }));
    const client = { get } as unknown as EshuApiClient;
    const controller = new AbortController();

    const page = await loadComputePostureSummary(
      client,
      {
        accountId: "111122223333",
        env: "PROD",
        eolOnly: true,
        fixAvailable: true,
        groupBy: "platform",
        hasPublicExploit: false,
        limit: 999,
        offset: -5,
      },
      { signal: controller.signal },
    );

    const calledPath = get.mock.calls[0]?.[0] ?? "";
    expect(calledPath.startsWith(`${exposureWorkbenchPaths.computePostureSummary}?`)).toBe(true);
    const qs = new URLSearchParams(calledPath.split("?")[1]);
    expect(qs.get("group_by")).toBe("platform");
    expect(qs.get("limit")).toBe("200");
    expect(qs.get("offset")).toBe("0");
    expect(qs.get("account_id")).toBe("111122223333");
    expect(qs.get("env")).toBe("PROD");
    expect(qs.get("eol_only")).toBe("true");
    expect(qs.get("fix_available")).toBe("true");
    expect(qs.get("has_public_exploit")).toBe("false");
    expect(get.mock.calls[0]?.[1]).toEqual({ signal: controller.signal });
    expect(page.data.groups[0]?.key).toBe("AMAZON_LINUX_2");
    expect(page.data.totals.totalResources).toBe(1);
    expect(page.data.nextOffset).toBe(1);
  });

  it("normalizes compute posture list rows including open_internet_ports and pagination", async () => {
    const get = vi.fn(async () => ({
      data: {
        count: 1,
        items: [
          {
            account_alias: "prod-us",
            account_id: "111122223333",
            critical_count: 4,
            env: "PROD",
            eol_status: "EOL",
            exposure_tier: "PUBLIC_DIRECT",
            fix_app_dep: 1,
            fix_kernel_reboot: 2,
            fix_os_update: 3,
            high_count: 5,
            open_internet_ports: [22, 443, "bad"],
            platform: "AMAZON_LINUX_2",
            public_exploit_count: 2,
            region: "us-east-1",
            resource_arn: "arn:aws:ec2:us-east-1:111122223333:instance/i-1",
            resource_id: "i-1",
            resource_type: "AWS_EC2_INSTANCE",
            scan_status: "ACTIVE",
            total_findings_count: 12,
          },
        ],
        limit: 25,
        next_offset: 1,
        offset: 0,
        pagination: { total_count: 6, total_count_accuracy: "exact" },
        scoped: false,
        truncated: true,
      },
      error: null,
      truth: null,
    }));
    const client = { get } as unknown as EshuApiClient;

    const page = await loadComputePosturePage(client, { exposureTier: "PUBLIC_DIRECT" });
    expect(page.data.items).toHaveLength(1);
    expect(page.data.items[0]?.openInternetPorts).toEqual([22, 443]);
    expect(page.data.totalCount).toBe(6);
    expect(page.data.nextOffset).toBe(1);
  });

  it("loads security groups with include_rules and normalizes rules and attachments", async () => {
    const get = vi.fn(async (_path: string, _opts?: { readonly signal?: AbortSignal }) => ({
      data: {
        count: 1,
        limit: 25,
        offset: 0,
        pagination: { total_count: 1, total_count_accuracy: "exact" },
        security_groups: [
          {
            account_id: "111122223333",
            attached_eni_count: 1,
            attachments: [{ eni_id: "eni-1", eni_uid: "uid:eni-1", resource_name: "host-1" }],
            egress_rule_count: 0,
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
                rule_uid: "r-1",
                to_port: 22,
              },
            ],
            internet_egress_count: 0,
            internet_ingress_count: 1,
            name: "legacy-sg",
            region: "us-east-1",
            resource_id: "sg-1",
            risk_flags: ["ssh", "public_non_web"],
            uid: "uid:sg-1",
          },
        ],
        total_matched: 1,
        truncated: false,
      },
      error: null,
      truth: null,
    }));
    const client = { get } as unknown as EshuApiClient;

    const page = await loadSecurityGroupsPage(client, {
      includeRules: true,
      query: "legacy",
      risk: "ssh",
    });
    const qs = new URLSearchParams((get.mock.calls[0]?.[0] ?? "").split("?")[1]);
    expect(qs.get("include_rules")).toBe("true");
    expect(qs.get("risk")).toBe("ssh");
    expect(qs.get("q")).toBe("legacy");
    expect(page.data.securityGroups[0]?.ingressRules[0]?.fromPort).toBe(22);
    expect(page.data.securityGroups[0]?.attachments[0]?.resourceName).toBe("host-1");
  });

  it("loads Cloudflare edge posture with section_pagination and WAF rule summaries", async () => {
    const get = vi.fn(async () => ({
      data: {
        access_apps: [],
        count: 1,
        dns_records: [
          {
            account_id: "cf-1",
            downstream_toxic_host_count: 2,
            matched_origin_uid: "aws:alb:1",
            name: "app.example.test",
            origin_bypass_reason: "open sg",
            origin_bypass_risk: true,
            origin_bypass_state: "bypass_risk",
            proxied: true,
            resource_id: "dns-1",
            state: "active",
            uid: "uid:dns-1",
          },
        ],
        limit: 25,
        offset: 0,
        section_pagination: {
          dns_records: { count: 1, limit: 25, offset: 0, truncated: false },
        },
        summary: {
          access_apps_count: 0,
          downstream_toxic_hosts: 2,
          origin_bypass_risks: 1,
          protected_records: 0,
          proxied_records: 1,
          total_dns_records: 1,
          waf_rulesets_count: 1,
          zones_count: 1,
        },
        truncated: false,
        waf_rulesets: [
          {
            account_id: "cf-1",
            action_counts: { block: 3 },
            enabled_rule_count: 1,
            name: "waf-1",
            phase: "http_request_firewall_custom",
            resource_id: "rs-1",
            resource_type: "cloudflare_waf_ruleset",
            rule_count: 1,
            rule_summaries: [
              {
                action: "block",
                category: "bot",
                description: "Block bots",
                enabled: true,
                expression_fingerprint: "sha256:fp-1",
                ref: "ref-1",
                rule_id: "r-1",
              },
            ],
            state: "active",
            uid: "uid:waf-1",
            zone_name: "example.test",
          },
        ],
        zones: [
          {
            account_id: "cf-1",
            name: "example.test",
            resource_id: "z-1",
            resource_type: "cloudflare_zone",
            state: "active",
            uid: "uid:z-1",
          },
        ],
      },
      error: null,
      truth: null,
    }));
    const client = { get } as unknown as EshuApiClient;

    const page = await loadCloudflareEdgePage(client, {
      originBypassRisk: true,
      proxied: true,
      section: "all",
    });
    expect(page.data.summary.originBypassRisks).toBe(1);
    expect(page.data.wafRulesets[0]?.ruleSummaries[0]?.expressionFingerprint).toBe("sha256:fp-1");
    expect(page.data.sectionPagination.dns_records?.count).toBe(1);

    // Top-level nextOffset ignores cross-section next_args while section_pagination keeps it
    const crossSecClient = {
      get: vi.fn(async () => ({
        data: {
          access_apps: [],
          count: 1,
          dns_records: [],
          limit: 25,
          offset: 0,
          pagination: {
            has_more: true,
            next_args: { limit: 25, offset: 25, section: "zones" },
            total_count_accuracy: "lower_bound",
          },
          section_pagination: {
            dns_records: { count: 1, limit: 25, offset: 0, truncated: false },
            zones: {
              count: 25,
              limit: 25,
              offset: 0,
              pagination: {
                has_more: true,
                next_args: { limit: 25, offset: 25, section: "zones" },
              },
              truncated: true,
            },
          },
          summary: {},
          truncated: true,
          waf_rulesets: [],
          zones: [],
        },
        error: null,
        truth: null,
      })),
    } as unknown as EshuApiClient;
    const crossPage = await loadCloudflareEdgePage(crossSecClient, { section: "all" });
    expect(crossPage.data.nextOffset).toBeNull();
    expect(crossPage.data.sectionPagination.zones?.nextOffset).toBe(25);
  });

  it("propagates caller aborts unwrapped and surfaces envelope errors clearly", async () => {
    const controller = new AbortController();
    const abortErr = new DOMException("Aborted", "AbortError");
    const abortClient = {
      get: vi.fn(async () => {
        controller.abort();
        throw abortErr;
      }),
    } as unknown as EshuApiClient;
    await expect(
      loadComputePosturePage(abortClient, {}, { signal: controller.signal }),
    ).rejects.toBe(abortErr);

    const errClient = {
      get: vi.fn(async () => ({
        data: null,
        error: {
          code: "invalid_argument",
          message: "env must be one of PROD, NON-PROD, or UNKNOWN",
        },
        truth: null,
      })),
    } as unknown as EshuApiClient;
    await expect(loadComputePostureSummary(errClient, { env: "BAD" })).rejects.toThrow(
      "env must be one of PROD, NON-PROD, or UNKNOWN",
    );
  });
});
