// api/findingsWorkbench.test.ts
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  findingsWorkbenchPaths,
  loadCloudFindingsPage,
  loadCloudFindingsSummary,
  loadCodeScanningAlertsPage,
  loadSecretScanningAlertsPage,
} from "./findingsWorkbench";

const okTruth = {
  level: "exact" as const,
  basis: "test",
  capability: "test",
  profile: "test",
  freshness: { state: "fresh" as const },
};

function stubClient(data: unknown): {
  readonly calls: string[];
  readonly client: EshuApiClient;
  readonly get: ReturnType<typeof vi.fn>;
} {
  const calls: string[] = [];
  const get = vi.fn(async (path: string) => {
    calls.push(path);
    return { data, error: null, truth: okTruth };
  });
  return {
    calls,
    get,
    client: {
      baseUrl: "http://example.test",
      get,
      post: vi.fn(),
    } as unknown as EshuApiClient,
  };
}

describe("findingsWorkbench API loaders", () => {
  it("encodes cloud findings summary query parameters, clamps bounds, and normalizes response", async () => {
    const { calls, client } = stubClient({
      group_by: "severity",
      total_findings: 5,
      groups: [
        {
          key: "CRITICAL",
          count: 2,
          by_severity: { CRITICAL: 2 },
          exploit_available_count: 1,
          fix_available_count: 2,
          cross_tool_deduped_count: 1,
        },
      ],
      count: 1,
      limit: 200,
      offset: 0,
      next_offset: 1,
      totals: { exploit_available: 1, fix_available: 2, cross_tool_deduped: 1 },
      truncated: true,
      pagination: { total_count: 3, next_args: { offset: 1 } },
    });

    const res = await loadCloudFindingsSummary(client, {
      groupBy: "severity",
      accountId: "111111111111",
      exploitAvailable: true,
      limit: 999,
      offset: -5,
    });

    expect(calls[0]).toContain(`${findingsWorkbenchPaths.cloudFindingsSummary}?`);
    expect(calls[0]).toContain("group_by=severity");
    expect(calls[0]).toContain("limit=200");
    expect(calls[0]).toContain("offset=0");
    expect(calls[0]).toContain("account_id=111111111111");
    expect(calls[0]).toContain("exploit_available=true");
    expect(res.data.totalFindings).toBe(5);
    expect(res.data.totalGroups).toBe(3);
    expect(res.data.nextOffset).toBe(1);
    expect(res.data.groups[0]?.bySeverity.CRITICAL).toBe(2);
  });

  it("normalizes cloud findings and rejects unsafe non-https console_url", async () => {
    const { calls, client } = stubClient({
      findings: [
        {
          uid: "finding:1",
          finding_id: "gd-1",
          source_service: "guardduty",
          source_services: ["guardduty", "securityhub"],
          severity_label: "CRITICAL",
          severity_rank: 4,
          severity_score: 9.2,
          record_state: "ACTIVE",
          title: "Probe alert",
          console_url: "javascript:alert(1)",
          affected_resources: [
            {
              resource_uid: "aws:ec2:i-1",
              resource_id: "i-1",
              resource_type: "aws_ec2_instance",
            },
          ],
        },
      ],
      count: 1,
      limit: 25,
      offset: 0,
      truncated: false,
      pagination: { total_count: 1, total_count_accuracy: "exact" },
    });

    const res = await loadCloudFindingsPage(client, {
      query: "probe",
      sort: "event_count_desc",
      limit: 25,
    });

    expect(calls[0]).toContain("q=probe");
    expect(calls[0]).toContain("sort=event_count_desc");
    expect(res.data.findings[0]?.consoleUrl).toBe("");
    expect(res.data.findings[0]?.sourceServices).toEqual(["guardduty", "securityhub"]);
    expect(res.data.totalCount).toBe(1);
  });

  it("loads code scanning alerts with cursor and strips non-https source_url", async () => {
    const { calls, client } = stubClient({
      alerts: [
        {
          alert_key: "cs:1",
          repository_id: "repository:checkout-service",
          rule_id: "js/sql-injection",
          cwes: ["CWE-89"],
          source_url: "http://insecure.example/alert/1",
          start_line: 12,
        },
      ],
      count: 1,
      limit: 10,
      truncated: true,
      next_cursor: "tok-2",
    });

    const res = await loadCodeScanningAlertsPage(client, {
      repositoryId: "repository:checkout-service",
      severity: "critical",
      cursor: "tok-1",
      limit: 10,
    });

    expect(calls[0]).toContain("repository_id=repository%3Acheckout-service");
    expect(calls[0]).toContain("severity=critical");
    expect(calls[0]).toContain("cursor=tok-1");
    expect(res.data.nextCursor).toBe("tok-2");
    expect(res.data.alerts[0]?.sourceUrl).toBe("");
    expect(res.data.alerts[0]?.cwes).toEqual(["CWE-89"]);
  });

  it("loads secret scanning alerts preserving metadata_only and https source_url", async () => {
    const { calls, client } = stubClient({
      alerts: [
        {
          alert_key: "ss:1",
          repository_id: "repository:checkout-service",
          secret_type: "aws_access_key_id",
          validity: "active",
          publicly_leaked: true,
          push_protection_bypassed: true,
          multi_repo: false,
          source_url: "https://github.com/sample/checkout-service/security/secret-scanning/1",
        },
      ],
      count: 1,
      limit: 50,
      truncated: false,
      metadata_only: true,
    });

    const res = await loadSecretScanningAlertsPage(client, {
      validity: "active",
      state: "open",
    });

    expect(calls[0]).toContain("validity=active");
    expect(calls[0]).toContain("state=open");
    expect(res.data.metadataOnly).toBe(true);
    expect(res.data.alerts[0]?.publiclyLeaked).toBe(true);
    expect(res.data.alerts[0]?.sourceUrl).toBe(
      "https://github.com/sample/checkout-service/security/secret-scanning/1",
    );
  });

  it("rethrows caller AbortError without wrapping into a generic message", async () => {
    const controller = new AbortController();
    const abortErr = new DOMException("aborted", "AbortError");
    const client = {
      baseUrl: "http://example.test",
      get: vi.fn(async () => {
        controller.abort();
        throw abortErr;
      }),
      post: vi.fn(),
    } as unknown as EshuApiClient;

    await expect(loadCloudFindingsPage(client, {}, { signal: controller.signal })).rejects.toBe(
      abortErr,
    );
  });
});
