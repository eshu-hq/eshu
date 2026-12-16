import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "../../api/client";
import { ExposurePathPage } from "../ExposurePathPage";

describe("ExposurePathPage regression invariants (P1/P2/P3)", () => {
  it("in section=all with complete DNS and truncated zones, never jumps DNS and pages zones via More zones", async () => {
    const calls: string[] = [];
    const client = {
      get: vi.fn(async (rawPath: string) => {
        calls.push(rawPath);
        const qs = new URLSearchParams(rawPath.split("?")[1] ?? "");
        if (qs.get("section") === "zones") {
          return {
            data: {
              access_apps: [],
              count: 1,
              dns_records: [],
              limit: 25,
              offset: Number(qs.get("offset") ?? "0"),
              section_pagination: {
                zones: { count: 1, limit: 25, offset: 25, truncated: false },
              },
              summary: {
                total_dns_records: 1,
                zones_count: 1,
                waf_rulesets_count: 0,
                access_apps_count: 0,
              },
              truncated: false,
              waf_rulesets: [],
              zones: [
                {
                  account_id: "cf-1",
                  name: "page2.example.test",
                  resource_id: "z-26",
                  resource_type: "cloudflare_zone",
                  state: "active",
                  uid: "uid:z-26",
                },
              ],
            },
            error: null,
            truth: null,
          };
        }
        // Go-shaped response: DNS is complete, zones is truncated, top-level
        // pagination adopts zones' next_args while top-level next_offset is omitted.
        return {
          data: {
            access_apps: [],
            count: 1,
            dns_records: [
              {
                account_id: "cf-1",
                downstream_toxic_host_count: 0,
                matched_origin_uid: "",
                name: "app.example.test",
                origin_bypass_reason: "",
                origin_bypass_risk: false,
                origin_bypass_state: "protected",
                proxied: true,
                resource_id: "dns-1",
                state: "active",
                uid: "uid:dns-1",
              },
            ],
            limit: 25,
            offset: 0,
            pagination: {
              has_more: true,
              limit: 25,
              next_args: { limit: 25, offset: 25, section: "zones" },
              offset: 0,
              returned: 1,
              total_count_accuracy: "lower_bound",
            },
            section_pagination: {
              dns_records: { count: 1, limit: 25, offset: 0, truncated: false },
              zones: {
                count: 25,
                limit: 25,
                next_offset: 25,
                offset: 0,
                pagination: {
                  has_more: true,
                  next_args: { limit: 25, offset: 25, section: "zones" },
                },
                truncated: true,
              },
            },
            summary: {
              access_apps_count: 0,
              downstream_toxic_hosts: 0,
              origin_bypass_risks: 0,
              protected_records: 1,
              proxied_records: 1,
              total_dns_records: 1,
              waf_rulesets_count: 0,
              zones_count: 25,
            },
            truncated: true,
            waf_rulesets: [],
            zones: [
              {
                account_id: "cf-1",
                name: "page1.example.test",
                resource_id: "z-1",
                resource_type: "cloudflare_zone",
                state: "active",
                uid: "uid:z-1",
              },
            ],
          },
          error: null,
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/exposure?tab=edge"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );

    expect(await screen.findByText("app.example.test")).toBeInTheDocument();
    // Honest page-scoped wording on the WAF & Access tile
    expect(screen.getByText(/25\+ zones · 0 Access apps · on page/)).toBeInTheDocument();
    // Bottom DNS pager must NOT appear or enable Next when DNS itself is complete
    expect(screen.queryByRole("button", { name: "Next" })).not.toBeInTheDocument();
    // Clicking "More zones →" transitions cleanly to section=zones&offset=25
    fireEvent.click(screen.getByRole("button", { name: "More zones →" }));
    expect(await screen.findByText("page2.example.test")).toBeInTheDocument();
    expect(calls.some((p) => p.includes("section=zones") && p.includes("offset=25"))).toBe(true);
  });

  it("hides stale summary buckets while group_by reloads and does not refetch the compute list", async () => {
    let listCalls = 0;
    const pendingAccountSummary = new Promise<never>(() => undefined);
    const client = {
      get: vi.fn(async (rawPath: string) => {
        const [path, query = ""] = rawPath.split("?");
        const qs = new URLSearchParams(query);
        if (path === "/api/v0/security/compute-posture/summary") {
          if (qs.get("group_by") === "account_id") return pendingAccountSummary;
          return {
            data: {
              group_by: "platform",
              groups: [
                {
                  key: "AMAZON_LINUX_2",
                  resource_count: 2,
                  critical_count: 4,
                  high_count: 9,
                  medium_count: 7,
                },
              ],
              limit: 50,
              offset: 0,
              totals: {
                total_resources: 2,
                critical_count: 4,
                eol_resources: 1,
                with_fix_available: 2,
              },
              truncated: false,
            },
            error: null,
            truth: null,
          };
        }
        listCalls += 1;
        return {
          data: {
            count: 1,
            items: [
              {
                account_id: "111122223333",
                critical_count: 4,
                env: "PROD",
                eol_status: "EOL",
                exposure_tier: "PUBLIC_DIRECT",
                high_count: 9,
                platform: "AMAZON_LINUX_2",
                region: "us-east-1",
                resource_arn: "arn:aws:ec2:us-east-1:111122223333:instance/i-1",
                resource_id: "i-1",
                resource_type: "AWS_EC2_INSTANCE",
                scan_status: "ACTIVE",
              },
            ],
            limit: 25,
            offset: 0,
            scoped: false,
            truncated: false,
          },
          error: null,
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <MemoryRouter initialEntries={["/exposure?tab=compute&group_by=platform"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );

    expect(await screen.findByRole("button", { name: "AMAZON_LINUX_2" })).toBeInTheDocument();
    expect(listCalls).toBe(1);

    fireEvent.click(screen.getByRole("button", { name: "Account" }));
    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "AMAZON_LINUX_2" })).not.toBeInTheDocument();
    });
    expect(listCalls).toBe(1);
  });

  it("clears previous rows on failed filter refetch so stale data never appears under an error alert", async () => {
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
        if (qs.get("region") === "eu-west-1") {
          return {
            data: null,
            error: { code: "unavailable", message: "region read failed" },
            truth: null,
          };
        }
        return {
          data: {
            count: 1,
            items: [
              {
                account_id: "111122223333",
                critical_count: 2,
                env: "PROD",
                eol_status: "ACTIVE",
                exposure_tier: "PUBLIC_DIRECT",
                high_count: 3,
                platform: "AMAZON_LINUX_2",
                region: "us-east-1",
                resource_arn: "arn:aws:ec2:us-east-1:111122223333:instance/i-east",
                resource_id: "i-east",
                resource_type: "AWS_EC2_INSTANCE",
                scan_status: "ACTIVE",
              },
            ],
            limit: 25,
            offset: 0,
            scoped: false,
            truncated: false,
          },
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

    expect(await screen.findByText("i-east")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Compute region"), { target: { value: "eu-west-1" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));

    expect(await screen.findByText(/region read failed/)).toBeInTheDocument();
    expect(screen.queryByText("i-east")).not.toBeInTheDocument();
  });

  it("renders lower_bound security group totals honestly and labels unfetched Cloudflare sections", async () => {
    const client = {
      get: vi.fn(async (rawPath: string) => {
        const [path] = rawPath.split("?");
        if (path === "/api/v0/security/network/security-groups") {
          return {
            data: {
              count: 1,
              limit: 25,
              offset: 0,
              pagination: { total_count: 1000, total_count_accuracy: "lower_bound" },
              security_groups: [
                {
                  account_id: "111122223333",
                  attached_eni_count: 1,
                  attachments: [],
                  egress_rule_count: 0,
                  egress_rules: [],
                  ingress_rule_count: 1,
                  ingress_rules: [],
                  internet_egress_count: 0,
                  internet_ingress_count: 1,
                  name: "capped-sg",
                  region: "us-east-1",
                  resource_id: "sg-cap",
                  risk_flags: ["ssh"],
                  uid: "uid:sg-cap",
                },
              ],
              total_matched: 1000,
              truncated: true,
            },
            error: null,
            truth: null,
          };
        }
        return {
          data: {
            access_apps: [],
            count: 1,
            dns_records: [],
            limit: 25,
            offset: 0,
            section_pagination: {
              dns_records: { count: 0, limit: 25, offset: 0, truncated: false },
            },
            summary: {
              access_apps_count: 0,
              downstream_toxic_hosts: 0,
              origin_bypass_risks: 0,
              protected_records: 0,
              proxied_records: 0,
              total_dns_records: 0,
              waf_rulesets_count: 0,
              zones_count: 0,
            },
            truncated: false,
            waf_rulesets: [],
            zones: [],
          },
          error: null,
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;

    const sgView = render(
      <MemoryRouter initialEntries={["/exposure?tab=security-groups"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );
    expect(await screen.findByText("1.0k+")).toBeInTheDocument();
    expect(screen.getByText(/fetch cap reached/i)).toBeInTheDocument();
    expect(screen.getByText(/at least 1000 matched \(lower bound\)/i)).toBeInTheDocument();
    sgView.unmount();

    render(
      <MemoryRouter initialEntries={["/exposure?tab=edge&section=dns_records"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );
    expect(await screen.findByText("not fetched in dns_records view")).toBeInTheDocument();
    expect(screen.queryByText(/0 zones/i)).not.toBeInTheDocument();
  });

  it("clears previous rows on failed filter refetch in Security Groups and Cloudflare Edge tabs", async () => {
    const client = {
      get: vi.fn(async (rawPath: string) => {
        const [path, query = ""] = rawPath.split("?");
        const qs = new URLSearchParams(query);
        if (path === "/api/v0/security/network/security-groups") {
          if (qs.get("region") === "eu-west-1") {
            return {
              data: null,
              error: { code: "unavailable", message: "sg region failed" },
              truth: null,
            };
          }
          return {
            data: {
              count: 1,
              limit: 25,
              offset: 0,
              security_groups: [
                {
                  account_id: "111122223333",
                  attached_eni_count: 1,
                  attachments: [],
                  egress_rule_count: 0,
                  egress_rules: [],
                  ingress_rule_count: 1,
                  ingress_rules: [],
                  internet_egress_count: 0,
                  internet_ingress_count: 1,
                  name: "sg-east-live",
                  region: "us-east-1",
                  resource_id: "sg-east",
                  risk_flags: ["ssh"],
                  uid: "uid:sg-east",
                },
              ],
              total_matched: 1,
              truncated: false,
            },
            error: null,
            truth: null,
          };
        }
        if (qs.get("q") === "broken") {
          return {
            data: null,
            error: { code: "unavailable", message: "edge filter failed" },
            truth: null,
          };
        }
        return {
          data: {
            access_apps: [],
            count: 1,
            dns_records: [
              {
                account_id: "cf-1",
                downstream_toxic_host_count: 0,
                matched_origin_uid: "",
                name: "edge-live.example.test",
                origin_bypass_reason: "",
                origin_bypass_risk: false,
                origin_bypass_state: "protected",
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
            summary: { total_dns_records: 1, proxied_records: 1, protected_records: 1 },
            truncated: false,
            waf_rulesets: [],
            zones: [],
          },
          error: null,
          truth: null,
        };
      }),
    } as unknown as EshuApiClient;

    const sgView = render(
      <MemoryRouter initialEntries={["/exposure?tab=security-groups"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );
    expect(await screen.findByText("sg-east-live")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Security group region"), {
      target: { value: "eu-west-1" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(await screen.findByText(/sg region failed/)).toBeInTheDocument();
    expect(screen.queryByText("sg-east-live")).not.toBeInTheDocument();
    sgView.unmount();

    render(
      <MemoryRouter initialEntries={["/exposure?tab=edge"]}>
        <ExposurePathPage client={client} />
      </MemoryRouter>,
    );
    expect(await screen.findByText("edge-live.example.test")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Cloudflare DNS search"), {
      target: { value: "broken" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply filters" }));
    expect(await screen.findByText(/edge filter failed/)).toBeInTheDocument();
    expect(screen.queryByText("edge-live.example.test")).not.toBeInTheDocument();
  });
});
