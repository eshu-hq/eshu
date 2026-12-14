// pages/findings/FindingsWorkbenchRecovery.test.tsx
// Verifies non-clickable unknown/unattributed summary buckets and
// page-preserving Retry recovery across all 3 paginated tabs (#12791).

import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { demoModel } from "../../console/demoModel";
import { FindingsPage } from "../FindingsPage";

const okTruth = {
  level: "exact" as const,
  basis: "test",
  capability: "test",
  profile: "test",
  freshness: { state: "fresh" as const },
};

describe("FindingsPage recovery & bucket guardrails", () => {
  it("keeps resource_type and uncategorized buckets non-clickable, stacks trimmed summary offsets, and preserves list offset on Retry", async () => {
    const calls: string[] = [];
    let failOffset25Once = true;

    const client = {
      baseUrl: "http://example.test",
      post: vi.fn(),
      get: vi.fn(async (path: string) => {
        calls.push(path);
        const url = new URL(path, "http://example.test");
        if (path.startsWith("/api/v0/security/findings/summary")) {
          const groupBy = url.searchParams.get("group_by") ?? "account_id";
          const offset = Number(url.searchParams.get("offset") ?? "0");
          if (groupBy === "category") {
            return {
              truth: okTruth,
              error: null,
              data: {
                group_by: "category",
                total_findings: 5,
                groups:
                  offset === 0
                    ? [
                        {
                          key: "uncategorized",
                          count: 2,
                          by_severity: { MEDIUM: 2 },
                          exploit_available_count: 0,
                          fix_available_count: 0,
                          cross_tool_deduped_count: 0,
                        },
                        {
                          key: "vulnerability",
                          count: 2,
                          by_severity: { HIGH: 2 },
                          exploit_available_count: 1,
                          fix_available_count: 2,
                          cross_tool_deduped_count: 0,
                        },
                      ]
                    : [
                        {
                          key: "configuration",
                          count: 1,
                          by_severity: { LOW: 1 },
                          exploit_available_count: 0,
                          fix_available_count: 1,
                          cross_tool_deduped_count: 0,
                        },
                      ],
                count: offset === 0 ? 2 : 1,
                limit: 25,
                offset,
                // Simulate Go's 4 KiB budget trimming returning only 2 buckets (next_offset=2, not 25).
                next_offset: offset === 0 ? 2 : null,
                totals: { exploit_available: 1, fix_available: 3, cross_tool_deduped: 0 },
                truncated: offset === 0,
              },
            };
          }
          return {
            truth: okTruth,
            error: null,
            data: {
              group_by: "resource_type",
              total_findings: 3,
              groups: [
                {
                  key: "unattributed",
                  count: 2,
                  by_severity: { HIGH: 2 },
                  exploit_available_count: 0,
                  fix_available_count: 1,
                  cross_tool_deduped_count: 0,
                },
                {
                  key: "aws_ec2_instance",
                  count: 1,
                  by_severity: { CRITICAL: 1 },
                  exploit_available_count: 1,
                  fix_available_count: 1,
                  cross_tool_deduped_count: 0,
                },
              ],
              count: 2,
              limit: 25,
              offset: 0,
              next_offset: null,
              totals: { exploit_available: 1, fix_available: 2, cross_tool_deduped: 0 },
              truncated: false,
            },
          };
        }
        const offset = Number(url.searchParams.get("offset") ?? "0");
        if (offset === 25 && failOffset25Once) {
          failOffset25Once = false;
          throw new Error("transient cloud page-2 failure");
        }
        return {
          truth: okTruth,
          error: null,
          data: {
            findings: [
              {
                uid: `finding:offset-${offset}`,
                finding_id: `id-${offset}`,
                source_service: "guardduty",
                source_services: ["guardduty"],
                severity_label: "HIGH",
                severity_rank: 3,
                record_state: "ACTIVE",
                title: offset === 0 ? "Cloud finding page 1" : "Cloud finding page 2",
                finding_type: "TestType",
                last_seen_at: "2026-01-15T12:00:00Z",
                affected_resources: [],
              },
            ],
            count: 1,
            limit: 25,
            offset,
            truncated: offset === 0,
            pagination: {
              total_count: 26,
              total_count_accuracy: "lower_bound",
              ...(offset === 0 ? { next_args: { offset: 25 } } : {}),
            },
          },
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/findings?tab=cloud&group_by=resource_type&limit=25"]}>
        <FindingsPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    await screen.findByText("Cloud finding page 1");
    // resource_type buckets are rollup-only (neither unattributed nor aws_ec2_instance is a button).
    expect(screen.getByText("unattributed")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "unattributed" })).not.toBeInTheDocument();
    expect(screen.getByText("aws_ec2_instance")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "aws_ec2_instance" })).not.toBeInTheDocument();
    // lower_bound total wording is honest and does not mislabel total findings as pages.
    expect(screen.getByText("1 cloud findings · page 1")).toBeInTheDocument();
    expect(screen.getAllByText(/at least 26 matching/i).length).toBeGreaterThanOrEqual(1);

    // Switch to category: uncategorized is non-clickable, vulnerability is clickable, and
    // Previous buckets restores offset 0 after a 4 KiB-trimmed next_offset=2 jump.
    fireEvent.click(screen.getByRole("button", { name: "Category" }));
    await screen.findByText("uncategorized");
    expect(screen.queryByRole("button", { name: "uncategorized" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "vulnerability" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next buckets" }));
    await screen.findByRole("button", { name: "configuration" });
    fireEvent.click(screen.getByRole("button", { name: "Previous buckets" }));
    await screen.findByRole("button", { name: "vulnerability" });

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    await screen.findByRole("alert");
    expect(screen.getByRole("alert")).toHaveTextContent("transient cloud page-2 failure");

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await screen.findByText("Cloud finding page 2");
    expect(calls.filter((c) => c.includes("offset=25"))).toHaveLength(2);
  });

  it("preserves cursor and page number when retrying a failed page-2 load on Code Scanning", async () => {
    const calls: string[] = [];
    let failCursorOnce = true;

    const client = {
      baseUrl: "http://example.test",
      post: vi.fn(),
      get: vi.fn(async (path: string) => {
        calls.push(path);
        const url = new URL(path, "http://example.test");
        const cursor = url.searchParams.get("cursor");
        if (cursor === "code-cur-2" && failCursorOnce) {
          failCursorOnce = false;
          throw new Error("transient code scan cursor failure");
        }
        return {
          truth: okTruth,
          error: null,
          data: {
            alerts: [
              {
                scope_id: "scope:1",
                provider: "github",
                repository_id: "repository:demo",
                repository_name: "sample/demo",
                alert_key: cursor ? "cs:p2" : "cs:p1",
                rule_id: cursor ? "go/page-2-rule" : "go/page-1-rule",
                rule_name: cursor ? "Page 2 rule" : "Page 1 rule",
                severity: "high",
                state: "open",
                cwes: [],
                tool_name: "CodeQL",
                provider_updated_at: "2026-01-15T12:00:00Z",
              },
            ],
            count: 1,
            limit: 50,
            truncated: cursor === null,
            ...(cursor === null ? { next_cursor: "code-cur-2" } : {}),
          },
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/findings?tab=code"]}>
        <FindingsPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    await screen.findByText("go/page-1-rule");
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    await screen.findByRole("alert");
    expect(screen.getByRole("alert")).toHaveTextContent("transient code scan cursor failure");

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await screen.findByText("go/page-2-rule");
    expect(screen.getByText("1 code scanning alerts (page 2)")).toBeInTheDocument();
    expect(calls.filter((c) => c.includes("cursor=code-cur-2"))).toHaveLength(2);
  });

  it("preserves cursor and page number when retrying a failed page-2 load on Secret Scanning", async () => {
    const calls: string[] = [];
    let failCursorOnce = true;

    const client = {
      baseUrl: "http://example.test",
      post: vi.fn(),
      get: vi.fn(async (path: string) => {
        calls.push(path);
        const url = new URL(path, "http://example.test");
        const cursor = url.searchParams.get("cursor");
        if (cursor === "sec-cur-2" && failCursorOnce) {
          failCursorOnce = false;
          throw new Error("transient secret scan cursor failure");
        }
        return {
          truth: okTruth,
          error: null,
          data: {
            metadata_only: true,
            alerts: [
              {
                scope_id: "scope:1",
                provider: "github",
                repository_id: "repository:demo",
                repository_name: "sample/demo",
                alert_key: cursor ? "ss:p2" : "ss:p1",
                secret_type: cursor ? "stripe_api_key" : "aws_access_key_id",
                secret_type_display_name: cursor ? "Stripe Key Page 2" : "AWS Key Page 1",
                validity: "active",
                state: "open",
                provider_updated_at: "2026-01-15T12:00:00Z",
              },
            ],
            count: 1,
            limit: 50,
            truncated: cursor === null,
            ...(cursor === null ? { next_cursor: "sec-cur-2" } : {}),
          },
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/findings?tab=secrets"]}>
        <FindingsPage client={client} model={demoModel} />
      </MemoryRouter>,
    );

    await screen.findByText("AWS Key Page 1");
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    await screen.findByRole("alert");
    expect(screen.getByRole("alert")).toHaveTextContent("transient secret scan cursor failure");

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      expect(screen.getByText("Stripe Key Page 2")).toBeInTheDocument();
    });
    expect(calls.filter((c) => c.includes("cursor=sec-cur-2"))).toHaveLength(2);
  });
});
