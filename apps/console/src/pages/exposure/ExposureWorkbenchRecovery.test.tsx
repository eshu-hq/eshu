import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { ExposurePathPage } from "../ExposurePathPage";

function LocationSearch(): React.JSX.Element {
  return <output data-testid="loc-search">{useLocation().search}</output>;
}

describe("ExposurePathPage recovery, rollup guardrails, and pagination invariants", () => {
  it("tracks a 2-hop offset history stack for trimmed compute summary pages and keeps eol_status + UNKNOWN buckets non-clickable", async () => {
    const requestedOffsets: string[] = [];
    const client = {
      get: vi.fn(async (rawPath: string) => {
        const [path, query = ""] = rawPath.split("?");
        const qs = new URLSearchParams(query);
        if (path === "/api/v0/security/compute-posture/summary") {
          const offset = qs.get("offset") ?? "0";
          const groupBy = qs.get("group_by") ?? "exposure_tier";
          requestedOffsets.push(`${groupBy}:${offset}`);
          if (groupBy === "eol_status") {
            return {
              data: {
                group_by: "eol_status",
                groups: [
                  {
                    key: "EOL",
                    resource_count: 2,
                    critical_count: 5,
                    high_count: 11,
                    medium_count: 9,
                    eol_resource_count: 2,
                    with_public_exploit_count: 2,
                    with_fix_available_count: 2,
                  },
                  {
                    key: "UNKNOWN",
                    resource_count: 1,
                    critical_count: 0,
                    high_count: 1,
                    medium_count: 0,
                    eol_resource_count: 0,
                    with_public_exploit_count: 0,
                    with_fix_available_count: 0,
                  },
                ],
                limit: 50,
                offset: 0,
                totals: {
                  total_resources: 3,
                  critical_count: 5,
                  eol_resources: 2,
                  with_fix_available: 2,
                },
                truncated: false,
              },
              error: null,
              truth: null,
            };
          }
          // Simulate 4 KiB-trimmed pages of size 2 even though limit=50
          const pages: Record<
            string,
            { groups: Record<string, unknown>[]; next_offset?: number; truncated: boolean }
          > = {
            "0": {
              groups: [
                {
                  key: "PUBLIC_DIRECT",
                  resource_count: 2,
                  critical_count: 5,
                  high_count: 11,
                  medium_count: 9,
                },
                {
                  key: "UNKNOWN",
                  resource_count: 1,
                  critical_count: 0,
                  high_count: 1,
                  medium_count: 0,
                },
              ],
              next_offset: 2,
              truncated: true,
            },
            "2": {
              groups: [
                {
                  key: "PUBLIC_VIA_EDGE",
                  resource_count: 2,
                  critical_count: 5,
                  high_count: 11,
                  medium_count: 9,
                },
                {
                  key: "PRIVATE",
                  resource_count: 1,
                  critical_count: 1,
                  high_count: 4,
                  medium_count: 3,
                },
              ],
              next_offset: 4,
              truncated: true,
            },
            "4": {
              groups: [
                {
                  key: "VPC_ONLY",
                  resource_count: 1,
                  critical_count: 0,
                  high_count: 0,
                  medium_count: 1,
                },
              ],
              truncated: false,
            },
          };
          const slice = pages[offset] ?? pages["0"]!;
          return {
            data: {
              group_by: groupBy,
              groups: slice.groups,
              limit: 50,
              ...(slice.next_offset !== undefined ? { next_offset: slice.next_offset } : {}),
              offset: Number(offset),
              totals: {
                total_resources: 7,
                critical_count: 11,
                eol_resources: 2,
                with_fix_available: 5,
              },
              truncated: slice.truncated,
            },
            error: null,
            truth: null,
          };
        }
        return {
          data: { count: 0, items: [], limit: 25, offset: 0, scoped: false, truncated: false },
          error: null,
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/exposure?tab=compute"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );

    // On offset 0: PUBLIC_DIRECT is clickable, UNKNOWN is a plain non-clickable span
    expect(await screen.findByRole("button", { name: "PUBLIC_DIRECT" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "UNKNOWN" })).not.toBeInTheDocument();
    expect(
      screen.getByTitle("Unattributed exposure_tier bucket cannot be filtered directly"),
    ).toHaveTextContent("UNKNOWN");

    // 2-hop forward: 0 -> 2 -> 4, then Previous -> 2 (would fail if Math.max(0, 4 - 50) = 0!)
    fireEvent.click(screen.getByRole("button", { name: "Next buckets" }));
    expect(await screen.findByRole("button", { name: "PUBLIC_VIA_EDGE" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next buckets" }));
    expect(await screen.findByRole("button", { name: "VPC_ONLY" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Previous buckets" }));
    expect(await screen.findByRole("button", { name: "PUBLIC_VIA_EDGE" })).toBeInTheDocument();
    expect(requestedOffsets).toContain("exposure_tier:2");
    expect(requestedOffsets[requestedOffsets.length - 1]).toBe("exposure_tier:2");

    // Switch to eol_status dimension: EOL bucket must be non-clickable rollup-only
    fireEvent.click(screen.getByRole("button", { name: "EOL status" }));
    const eolSpans = await screen.findAllByTitle(
      "EOL status rollup is informational only; use the EOL-only toggle to filter resources",
    );
    expect(eolSpans.some((el) => el.textContent === "EOL")).toBe(true);
    expect(screen.queryByRole("button", { name: "EOL" })).not.toBeInTheDocument();
  });

  it("preserves non-zero offset on Retry in Compute, Security Groups, and Cloudflare Edge tabs", async () => {
    const calls: string[] = [];
    let failFirstCompute = true;
    let failFirstSg = true;
    let failFirstEdge = true;

    const client = {
      get: vi.fn(async (rawPath: string) => {
        calls.push(rawPath);
        const [path] = rawPath.split("?");
        if (path === "/api/v0/security/compute-posture/summary") {
          return {
            data: {
              group_by: "exposure_tier",
              groups: [],
              limit: 50,
              offset: 0,
              totals: {},
              truncated: false,
            },
            error: null,
            truth: null,
          };
        }
        if (path === "/api/v0/security/compute-posture") {
          if (failFirstCompute) {
            failFirstCompute = false;
            return {
              data: null,
              error: { code: "unavailable", message: "compute timeout" },
              truth: null,
            };
          }
          return {
            data: { count: 0, items: [], limit: 25, offset: 25, scoped: false, truncated: false },
            error: null,
            truth: null,
          };
        }
        if (path === "/api/v0/security/network/security-groups") {
          if (failFirstSg) {
            failFirstSg = false;
            return {
              data: null,
              error: { code: "unavailable", message: "sg timeout" },
              truth: null,
            };
          }
          return {
            data: {
              count: 0,
              limit: 25,
              offset: 25,
              security_groups: [],
              total_matched: 30,
              truncated: false,
            },
            error: null,
            truth: null,
          };
        }
        if (path === "/api/v0/security/edge/cloudflare") {
          if (failFirstEdge) {
            failFirstEdge = false;
            return {
              data: null,
              error: { code: "unavailable", message: "edge timeout" },
              truth: null,
            };
          }
          return {
            data: {
              access_apps: [],
              count: 0,
              dns_records: [],
              limit: 25,
              offset: 25,
              section_pagination: {},
              summary: {},
              truncated: false,
              waf_rulesets: [],
              zones: [],
            },
            error: null,
            truth: null,
          };
        }
        return { data: null, error: null, truth: null };
      }),
    } as unknown as EshuApiClient;

    // 1. Compute tab offset-preserving Retry
    const c1 = render(
      <MemoryRouter initialEntries={["/exposure?tab=compute&offset=25"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );
    expect(await screen.findByText(/compute timeout/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      const computeCalls = calls.filter((p) => p.startsWith("/api/v0/security/compute-posture?"));
      expect(computeCalls).toHaveLength(2);
      expect(computeCalls[1]).toContain("offset=25");
    });
    c1.unmount();

    // 2. Security Groups tab offset-preserving Retry
    const c2 = render(
      <MemoryRouter initialEntries={["/exposure?tab=security-groups&offset=25"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );
    expect(await screen.findByText(/sg timeout/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      const sgCalls = calls.filter((p) =>
        p.startsWith("/api/v0/security/network/security-groups?"),
      );
      expect(sgCalls).toHaveLength(2);
      expect(sgCalls[1]).toContain("offset=25");
    });
    c2.unmount();

    // 3. Cloudflare Edge tab offset-preserving Retry
    render(
      <MemoryRouter initialEntries={["/exposure?tab=edge&offset=25"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );
    expect(await screen.findByText(/edge timeout/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    await waitFor(() => {
      const edgeCalls = calls.filter((p) => p.startsWith("/api/v0/security/edge/cloudflare?"));
      expect(edgeCalls).toHaveLength(2);
      expect(edgeCalls[1]).toContain("offset=25");
    });
  });

  it("clears tab-scoped URL filter parameters when switching tabs", async () => {
    const client = {
      get: vi.fn(async () => ({
        data: {
          count: 0,
          group_by: "exposure_tier",
          groups: [],
          items: [],
          limit: 25,
          offset: 0,
          security_groups: [],
          total_matched: 0,
          totals: {},
          truncated: false,
        },
        error: null,
        truth: null,
      })),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/exposure?tab=compute&env=PROD&offset=25"]}>
        <ExposurePathPage client={client} />
        <LocationSearch />
      </MemoryRouter>,
    );

    expect(await screen.findByTestId("exposure-compute-tab")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("tab", { name: "Security Groups" }));
    expect(await screen.findByTestId("exposure-security-groups-tab")).toBeInTheDocument();
    expect(screen.getByTestId("loc-search")).toHaveTextContent("?tab=security-groups");

    fireEvent.click(screen.getByRole("tab", { name: "Service Ingress Path" }));
    expect(await screen.findByTestId("exposure-ingress-tab")).toBeInTheDocument();
    expect(screen.getByTestId("loc-search")).toBeEmptyDOMElement();
  });

  it("tracks a 2-hop offset history stack for trimmed compute list pages on Previous", async () => {
    const listOffsets: string[] = [];
    const makeRow = (id: string) => ({
      account_id: "111122223333",
      critical_count: 1,
      env: "PROD",
      eol_status: "ACTIVE",
      exposure_tier: "PUBLIC_DIRECT",
      high_count: 1,
      platform: "AMAZON_LINUX_2",
      region: "us-east-1",
      resource_arn: `arn:aws:ec2:us-east-1:111122223333:instance/${id}`,
      resource_id: id,
      resource_type: "AWS_EC2_INSTANCE",
      scan_status: "ACTIVE",
    });
    const client = {
      get: vi.fn(async (rawPath: string) => {
        const [path, query = ""] = rawPath.split("?");
        const qs = new URLSearchParams(query);
        if (path === "/api/v0/security/compute-posture/summary") {
          return {
            data: {
              group_by: "exposure_tier",
              groups: [],
              limit: 50,
              offset: 0,
              totals: {},
              truncated: false,
            },
            error: null,
            truth: null,
          };
        }
        const off = qs.get("offset") ?? "0";
        listOffsets.push(off);
        if (off === "0") {
          return {
            data: {
              count: 2,
              items: [makeRow("i-hop0")],
              limit: 25,
              next_offset: 2,
              offset: 0,
              truncated: true,
            },
            error: null,
            truth: null,
          };
        }
        if (off === "2") {
          return {
            data: {
              count: 2,
              items: [makeRow("i-hop2")],
              limit: 25,
              next_offset: 4,
              offset: 2,
              truncated: true,
            },
            error: null,
            truth: null,
          };
        }
        return {
          data: { count: 1, items: [makeRow("i-hop4")], limit: 25, offset: 4, truncated: false },
          error: null,
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/exposure?tab=compute"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("i-hop0")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("i-hop2")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    expect(await screen.findByText("i-hop4")).toBeInTheDocument();

    // Previous pops 2 from history stack (arithmetic 4 - 25 = 0 would fail)
    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("i-hop2")).toBeInTheDocument();
    expect(listOffsets[listOffsets.length - 1]).toBe("2");
  });
});
