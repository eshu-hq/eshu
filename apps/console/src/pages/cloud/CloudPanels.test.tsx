import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { EMPTY_CLOUD_FILTERS, cloudFilterKey } from "./cloudFilters";
import { CloudFilterToolbar } from "./CloudFilterToolbar";
import { CloudFleetSummary, distinctLabel } from "./CloudFleetSummary";
import { CloudResourceInspector } from "./CloudResourceInspector";
import CloudResourcesPanel from "./CloudResourcesPanel";
import CloudTopologyPanel from "./CloudTopologyPanel";
import type { EshuApiClient } from "../../api/client";
import type { CloudResourceRow } from "../../api/cloudResources";
import type { CloudResourceSummary } from "../../api/cloudResourceSummary";

const truth = {
  profile: "production",
  level: "exact",
  capability: "c",
  freshness: { state: "fresh" },
};

function row(overrides: Partial<CloudResourceRow> = {}): CloudResourceRow {
  return {
    id: "cloud:aws:acct-1:us-east-1:role",
    resourceType: "aws_iam_role",
    name: "checkout-task",
    provider: "aws",
    region: "us-east-1",
    accountId: "acct-1",
    arn: "arn:aws:iam::123456789012:role/checkout-task",
    serviceName: "iam",
    serviceKind: "iam",
    state: "active",
    managementOrigin: "declared",
    owningRepoId: "repository:checkout-service",
    terraformStateAddress: "module.checkout.aws_iam_role.task",
    attributes: { max_session_duration: "3600" },
    ...overrides,
  };
}

describe("CloudResourceInspector", () => {
  it("renders identity, IaC ownership, attributes and the explorer link", () => {
    const onClose = vi.fn();
    render(
      <MemoryRouter>
        <CloudResourceInspector row={row()} onClose={onClose} />
      </MemoryRouter>,
    );
    const dialog = screen.getByRole("dialog", { name: "checkout-task" });
    expect(within(dialog).getByText("cloud:aws:acct-1:us-east-1:role")).toBeInTheDocument();
    expect(within(dialog).getByText("declared")).toHaveClass("badge-teal");
    expect(within(dialog).getByRole("link", { name: "checkout-service" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Acheckout-service/source",
    );
    expect(within(dialog).getByText("module.checkout.aws_iam_role.task")).toBeInTheDocument();
    expect(
      within(dialog).getByRole("rowheader", { name: "max_session_duration" }),
    ).toBeInTheDocument();
    expect(within(dialog).getByRole("link", { name: "Open in Graph Explorer" })).toHaveAttribute(
      "href",
      "/explorer?q=cloud%3Aaws%3Aacct-1%3Aus-east-1%3Arole",
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "Close resource inspector" }));
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("copies the ARN and reports a missing clipboard honestly", async () => {
    const writeText = vi.fn(() => Promise.resolve());
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
    const { unmount } = render(
      <MemoryRouter>
        <CloudResourceInspector row={row()} onClose={() => undefined} />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Copy ARN" }));
    expect(writeText).toHaveBeenCalledWith("arn:aws:iam::123456789012:role/checkout-task");
    expect(await screen.findByRole("button", { name: "Copied" })).toBeInTheDocument();
    unmount();

    Object.defineProperty(navigator, "clipboard", { value: undefined, configurable: true });
    const { unmount: unmountMissing } = render(
      <MemoryRouter>
        <CloudResourceInspector row={row()} onClose={() => undefined} />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Copy ARN" }));
    expect(screen.getByRole("button", { name: "Copy failed" })).toBeInTheDocument();
    unmountMissing();

    const syncThrow = vi.fn(() => {
      throw new Error("clipboard denied");
    });
    Object.defineProperty(navigator, "clipboard", {
      value: { writeText: syncThrow },
      configurable: true,
    });
    render(
      <MemoryRouter>
        <CloudResourceInspector row={row()} onClose={() => undefined} />
      </MemoryRouter>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Copy ARN" }));
    expect(screen.getByRole("button", { name: "Copy failed" })).toBeInTheDocument();
  });

  it("omits empty sections for a sparse resource", () => {
    render(
      <MemoryRouter>
        <CloudResourceInspector
          row={row({ arn: "", owningRepoId: "", attributes: {}, managementOrigin: "" })}
          onClose={() => undefined}
        />
      </MemoryRouter>,
    );
    expect(screen.queryByRole("button", { name: "Copy ARN" })).not.toBeInTheDocument();
    expect(screen.queryByText("Attributes")).not.toBeInTheDocument();
  });
});

function summary(groupBy: string, groups: { key: string; count: number }[], truncated = false) {
  return {
    data: { group_by: groupBy, total: 42, groups, count: groups.length, limit: 100, truncated },
    error: null,
    truth,
  };
}

describe("CloudFleetSummary", () => {
  it("labels truncated distinct counts as lower bounds and disables the unknown facet", async () => {
    const get = vi.fn(async (path: string) => {
      const groupBy = new URL(path, "http://x").searchParams.get("group_by") ?? "";
      if (groupBy === "account_id")
        return summary(
          "account_id",
          [
            { key: "acct-1", count: 40 },
            { key: "unknown", count: 2 },
          ],
          true,
        );
      if (groupBy === "region") return summary("region", [{ key: "us-east-1", count: 42 }]);
      return summary("resource_type", [{ key: "aws_iam_role", count: 42 }]);
    });
    const onToggle = vi.fn();
    render(
      <CloudFleetSummary
        client={{ get } as unknown as EshuApiClient}
        filters={EMPTY_CLOUD_FILTERS}
        filterKey={cloudFilterKey(EMPTY_CLOUD_FILTERS)}
        pageRows={null}
        onToggleFilter={onToggle}
      />,
    );
    const accounts = await screen.findByRole("group", { name: "Accounts facets" });
    expect(screen.getByText("2+")).toBeInTheDocument();
    expect(within(accounts).getByRole("button", { name: /unknown/ })).toBeDisabled();
    fireEvent.click(within(accounts).getByRole("button", { name: /acct-1/ }));
    expect(onToggle).toHaveBeenCalledWith("accountId", "acct-1");
    expect(screen.getByRole("group", { name: "Resource families" })).toHaveTextContent(
      "Identity & access42",
    );
  });

  it("formats distinct counts", () => {
    const base = {
      groups: [{ key: "a", count: 1 }],
      truncated: false,
    } as unknown as CloudResourceSummary;
    expect(distinctLabel(base)).toBe("1");
    expect(distinctLabel({ ...base, truncated: true })).toBe("1+");
  });

  it("formats large fleet totals, facet counts, and family rollups with compact fmt notation", async () => {
    const get = vi.fn(async (path: string) => {
      const groupBy = new URL(path, "http://x").searchParams.get("group_by") ?? "";
      if (groupBy === "account_id") {
        return {
          data: {
            group_by: "account_id",
            total: 53715,
            groups: [{ key: "111122223333", count: 19114 }],
            count: 1,
            limit: 100,
            truncated: false,
          },
          error: null,
          truth,
        };
      }
      if (groupBy === "region") {
        return {
          data: {
            group_by: "region",
            total: 53715,
            groups: [{ key: "us-east-1", count: 45480 }],
            count: 1,
            limit: 100,
            truncated: false,
          },
          error: null,
          truth,
        };
      }
      return {
        data: {
          group_by: "resource_type",
          total: 53715,
          groups: [
            { key: "aws_ssm_parameter", count: 30864 },
            { key: "aws_iam_role", count: 7482 },
          ],
          count: 2,
          limit: 100,
          truncated: true,
        },
        error: null,
        truth,
      };
    });

    render(
      <CloudFleetSummary
        client={{ get } as unknown as EshuApiClient}
        filters={EMPTY_CLOUD_FILTERS}
        filterKey={cloudFilterKey(EMPTY_CLOUD_FILTERS)}
        pageRows={null}
        onToggleFilter={vi.fn()}
      />,
    );

    expect(await screen.findByText("53.7k")).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Accounts facets" })).toHaveTextContent(
      "11112222333319.1k",
    );
    expect(screen.getByRole("group", { name: "Regions facets" })).toHaveTextContent(
      "us-east-145.5k",
    );
    expect(screen.getByRole("group", { name: "Resource families" })).toHaveTextContent(
      "Other30.9k+",
    );
    expect(screen.getByRole("group", { name: "Resource families" })).toHaveTextContent(
      "Identity & access7.5k+",
    );
  });
});

describe("CloudFilterToolbar CSS layout", () => {
  it("gives the management origin select enough min-width to avoid clipping All origins", () => {
    const css = readFileSync(resolve(__dirname, "cloud.css"), "utf8");
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
      render(<CloudFilterToolbar applied={EMPTY_CLOUD_FILTERS} onApply={vi.fn()} />);
      const select = screen.getByRole("combobox", { name: "management origin filter" });
      expect(getComputedStyle(select).minWidth).toBe("120px");
    } finally {
      style.remove();
    }
  });
});

describe("CloudTopologyPanel", () => {
  it("renders the layered graph and an account selector for the current page", async () => {
    const get = vi.fn(async () => ({
      data: {
        resources: [
          { id: "r1", resource_type: "aws_iam_role", name: "role-a", account_id: "acct-1" },
          { id: "r2", resource_type: "aws_s3_bucket", name: "bucket-b", account_id: "acct-2" },
        ],
        count: 2,
        limit: 50,
        truncated: false,
      },
      error: null,
      truth,
    }));
    const { container } = render(
      <CloudTopologyPanel
        client={{ get } as unknown as EshuApiClient}
        filters={EMPTY_CLOUD_FILTERS}
        filterKey={cloudFilterKey(EMPTY_CLOUD_FILTERS)}
      />,
    );
    const selector = await screen.findByRole("group", { name: "Topology account" });
    expect(within(selector).getByRole("button", { name: "acct-1 · 1" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await waitFor(() => expect(container.querySelector(".gcanvas-svg")).not.toBeNull());
    fireEvent.click(within(selector).getByRole("button", { name: "acct-2 · 1" }));
    expect(screen.getByText(/acct-2 · page 1/)).toBeInTheDocument();
  });

  it("shows an honest empty state", async () => {
    const get = vi.fn(async () => ({
      data: { resources: [], count: 0, limit: 50, truncated: false },
      error: null,
      truth,
    }));
    render(
      <CloudTopologyPanel
        client={{ get } as unknown as EshuApiClient}
        filters={EMPTY_CLOUD_FILTERS}
        filterKey={cloudFilterKey(EMPTY_CLOUD_FILTERS)}
      />,
    );
    expect(await screen.findByText("No cloud resources match this scope.")).toBeInTheDocument();
  });
});

describe("CloudResourcesPanel", () => {
  it("does not reopen the inspector when paging forward and back", async () => {
    const get = vi.fn(async (path: string) => {
      if (path.includes("/api/v0/cloud/resources/summary")) {
        const groupBy = new URL(path, "http://x").searchParams.get("group_by") ?? "resource_type";
        return summary(groupBy, [{ key: "aws_iam_role", count: 2 }]);
      }
      if (path.includes("after_id=r1")) {
        return {
          data: {
            resources: [{ id: "r2", resource_type: "aws_iam_role", name: "role-page-2" }],
            count: 1,
            limit: 50,
            truncated: false,
          },
          error: null,
          truth,
        };
      }
      return {
        data: {
          resources: [{ id: "r1", resource_type: "aws_iam_role", name: "role-page-1" }],
          count: 1,
          limit: 50,
          truncated: true,
          next_cursor: { after_resource_type: "aws_iam_role", after_id: "r1" },
        },
        error: null,
        truth,
      };
    });
    render(
      <MemoryRouter>
        <CloudResourcesPanel
          client={{ get } as unknown as EshuApiClient}
          filters={EMPTY_CLOUD_FILTERS}
          filterKey={cloudFilterKey(EMPTY_CLOUD_FILTERS)}
          onToggleFilter={() => undefined}
        />
      </MemoryRouter>,
    );
    fireEvent.click(await screen.findByRole("button", { name: "role-page-1" }));
    expect(screen.getByRole("dialog", { name: "role-page-1" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Next/ }));
    await screen.findByRole("button", { name: "role-page-2" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Prev/ }));
    await screen.findByRole("button", { name: "role-page-1" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("wraps resource attributes table in a keyboard-focusable horizontal scroll region backed by cloud.css", async () => {
    const css = readFileSync(resolve(__dirname, "./cloud.css"), "utf8");
    const style = document.createElement("style");
    style.textContent = css;
    document.head.appendChild(style);
    try {
      const get = vi.fn(async (path: string) => {
        if (path.includes("/api/v0/cloud/resources/summary")) {
          const groupBy = new URL(path, "http://x").searchParams.get("group_by") ?? "resource_type";
          return summary(groupBy, [{ key: "aws_iam_role", count: 1 }]);
        }
        return {
          data: {
            resources: [
              {
                id: "r1",
                resource_type: "aws_iam_role",
                name: "role-with-attrs",
                attributes: {
                  assume_role_policy_arn:
                    "arn:aws:iam::123456789012:role/very-long-service-linked-role-name-for-scroll-test",
                },
              },
            ],
            count: 1,
            limit: 50,
            truncated: false,
          },
          error: null,
          truth,
        };
      });
      render(
        <MemoryRouter>
          <CloudResourcesPanel
            client={{ get } as unknown as EshuApiClient}
            filters={EMPTY_CLOUD_FILTERS}
            filterKey={cloudFilterKey(EMPTY_CLOUD_FILTERS)}
            onToggleFilter={() => undefined}
          />
        </MemoryRouter>,
      );
      fireEvent.click(await screen.findByRole("button", { name: "role-with-attrs" }));
      const region = await screen.findByRole("region", { name: "Resource attributes table" });
      expect(region).toHaveAttribute("tabindex", "0");
      expect(getComputedStyle(region).overflowX).toBe("auto");
    } finally {
      style.remove();
    }
  });

  it("shows em-dash posture tiles instead of zeros when both summary and page rows fail", async () => {
    const get = vi.fn(async () => {
      throw new Error("HTTP 503");
    });
    render(
      <MemoryRouter>
        <CloudResourcesPanel
          client={{ get } as unknown as EshuApiClient}
          filters={EMPTY_CLOUD_FILTERS}
          filterKey={cloudFilterKey(EMPTY_CLOUD_FILTERS)}
          onToggleFilter={() => undefined}
        />
      </MemoryRouter>,
    );

    expect(await screen.findByText(/Failed to load: HTTP 503/)).toBeInTheDocument();
    const posture = screen.getByRole("region", { name: "Cloud fleet posture" });
    for (const label of ["Cloud resources", "Accounts", "Resource types", "Regions"]) {
      const tile = within(posture).getByText(label).closest(".studio-bento-tile");
      expect(tile).toHaveTextContent("—");
      expect(tile).toHaveTextContent("API not available");
    }
  });

  it("includes visible Explore text in the resource table Graph Explorer link aria-label", async () => {
    const get = vi.fn(async (path: string) => {
      if (path.includes("/summary")) {
        return {
          data: { total: 1, by_provider: {}, by_account: {}, by_type: {}, by_region: {} },
          error: null,
          truth: null,
        };
      }
      return {
        data: {
          resources: [
            {
              id: "cloud:aws:iam_role:role-explore",
              resource_type: "aws_iam_role",
              name: "role-explore",
              provider: "aws",
              region: "us-east-1",
              account_id: "123456789012",
              state: "active",
            },
          ],
          has_more: false,
        },
        error: null,
        truth: null,
      };
    });
    render(
      <MemoryRouter>
        <CloudResourcesPanel
          client={{ get } as unknown as EshuApiClient}
          filters={EMPTY_CLOUD_FILTERS}
          filterKey={cloudFilterKey(EMPTY_CLOUD_FILTERS)}
          onToggleFilter={() => undefined}
        />
      </MemoryRouter>,
    );

    expect(
      await screen.findByRole("link", { name: "Explore role-explore in Graph Explorer" }),
    ).toHaveAttribute("href", "/explorer?q=cloud%3Aaws%3Aiam_role%3Arole-explore");
  });
});
