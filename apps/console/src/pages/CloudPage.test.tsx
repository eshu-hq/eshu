import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { CloudPage } from "./CloudPage";
import type { EshuApiClient } from "../api/client";

// CloudPage is the 3-tab Cloud workbench shell (#12705). Resources is the
// default tab; tab and filters live in the URL; paging is keyset-only and
// race-safe; the fleet strip uses /cloud/resources/summary and degrades to
// labeled page-level counts when the summary is unavailable.
const truth = {
  profile: "production",
  level: "exact",
  capability: "platform_impact.cloud_resource_list",
  freshness: { state: "fresh" },
};

function listEnvelope(resources: unknown[], opts: { truncated: boolean; after?: string }) {
  return {
    data: {
      resources,
      count: resources.length,
      limit: 50,
      truncated: opts.truncated,
      next_cursor: opts.truncated
        ? { after_resource_type: "aws_iam_role", after_id: opts.after ?? "last" }
        : undefined,
    },
    error: null,
    truth,
  };
}

function summaryEnvelope(groupBy: string, groups: { key: string; count: number }[], total = 0) {
  return {
    data: {
      group_by: groupBy,
      total: total || groups.reduce((sum, g) => sum + g.count, 0),
      groups,
      count: groups.length,
      limit: 100,
      truncated: false,
      scope: {},
    },
    error: null,
    truth,
  };
}

function row(id: string, name: string, extra: Record<string, unknown> = {}) {
  return {
    id,
    resource_type: "aws_iam_role",
    name,
    provider: "aws",
    region: "us-east-1",
    account_id: "123456789012",
    arn: `arn:aws:iam::123456789012:role/${name}`,
    service_name: "iam",
    state: "active",
    ...extra,
  };
}

type Handler = (path: string) => unknown;

function client(list: Handler, summary?: Handler): { client: EshuApiClient; paths: string[] } {
  const paths: string[] = [];
  const get = vi.fn((path: string) => {
    paths.push(path);
    if (path.startsWith("/api/v0/cloud/resources/summary")) {
      if (summary) return Promise.resolve(summary(path));
      const groupBy = new URL(path, "http://x").searchParams.get("group_by") ?? "";
      return Promise.resolve(
        summaryEnvelope(groupBy, [
          { key: groupBy === "region" ? "us-east-1" : "123456789012", count: 1700 },
        ]),
      );
    }
    if (path.startsWith("/api/v0/cloud/inventory")) {
      return Promise.resolve({
        data: { resources: [], count: 0, limit: 50, truncated: false },
        error: null,
        truth,
      });
    }
    return Promise.resolve(list(path));
  });
  return { client: { get } as unknown as EshuApiClient, paths };
}

function LocationProbe(): React.JSX.Element {
  const location = useLocation();
  return <output data-testid="location">{location.search}</output>;
}

function renderPage(api: EshuApiClient, entry = "/cloud") {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <CloudPage client={api} />
      <LocationProbe />
    </MemoryRouter>,
  );
}

const search = () => screen.getByTestId("location").textContent ?? "";

describe("CloudPage", () => {
  it("defaults to the Resources tab with enriched rows and fleet totals", async () => {
    const { client: api } = client(() =>
      listEnvelope(
        [
          row("r1", "role-a", {
            management_origin: "declared",
            owning_repo_id: "repository:checkout-service",
          }),
          row("r2", "role-b"),
        ],
        { truncated: false },
      ),
    );
    renderPage(api);

    expect(screen.getByRole("heading", { name: "Cloud" })).toBeInTheDocument();
    const resourcesTab = screen.getByRole("tab", { name: "Resources" });
    expect(resourcesTab).toHaveAttribute("aria-selected", "true");
    expect(resourcesTab).toHaveAttribute("aria-controls", "cloud-panel-resources");
    expect(screen.getByRole("tab", { name: "Topology" })).not.toHaveAttribute("aria-controls");
    expect(await screen.findByRole("button", { name: "role-a" })).toBeInTheDocument();
    const table = screen.getByRole("table");
    expect(within(table).getByText("Declared IaC")).toHaveClass("badge-violet");
    expect(screen.getByRole("link", { name: "checkout-service" })).toHaveAttribute(
      "href",
      "/repositories/repository%3Acheckout-service/source",
    );
    expect(screen.getByRole("link", { name: "Explore role-a in Graph Explorer" })).toHaveAttribute(
      "href",
      "/explorer?q=r1",
    );
    // The fleet total comes from /summary, not from the 2 rows on this page.
    const totalTile = (await screen.findByText("fleet total in scope")).closest(
      ".studio-bento-tile",
    );
    expect(totalTile).toHaveTextContent("Cloud resources");
    expect(totalTile).toHaveTextContent("1.7k");
    expect(screen.getByText("Infrastructure · Cloud Fleet")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Cloud resources table" })).toHaveAttribute(
      "tabindex",
      "0",
    );
    expect(screen.getAllByTitle("Truth: exact").length).toBeGreaterThan(0);
  });

  it("forwards the keyset cursor (not an offset) when paging next and back", async () => {
    const { client: api, paths } = client((path) => {
      if (path.includes("after_id=r1"))
        return listEnvelope([row("r2", "role-b")], { truncated: false });
      return listEnvelope([row("r1", "role-a")], { truncated: true, after: "r1" });
    });
    renderPage(api);

    await screen.findByRole("button", { name: "role-a" });
    fireEvent.click(screen.getByRole("button", { name: /Next/ }));
    await screen.findByRole("button", { name: "role-b" });
    const listPaths = paths.filter((p) => p.startsWith("/api/v0/cloud/resources?"));
    expect(listPaths[listPaths.length - 1]).toContain("after_id=r1");
    expect(listPaths.every((p) => !p.includes("offset"))).toBe(true);
    expect(screen.getByRole("button", { name: /Next/ })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: /Prev/ }));
    await screen.findByRole("button", { name: "role-a" });
    expect(screen.getByRole("button", { name: /Prev/ })).toBeDisabled();
  });

  it("never lets a stale Next response overwrite a newly filtered first page", async () => {
    let resolveNext: (value: unknown) => void = () => undefined;
    const { client: api } = client((path) => {
      if (path.includes("after_id=r1")) return new Promise((resolve) => (resolveNext = resolve));
      if (path.includes("resource_type=aws_s3_bucket"))
        return listEnvelope([row("s1", "bucket-filtered")], { truncated: false });
      return listEnvelope([row("r1", "role-a")], { truncated: true, after: "r1" });
    });
    renderPage(api);

    await screen.findByRole("button", { name: "role-a" });
    fireEvent.click(screen.getByRole("button", { name: /Next/ }));
    expect(screen.getByRole("button", { name: /Next/ })).toBeDisabled();
    expect(screen.getByRole("button", { name: /Prev/ })).toBeDisabled();
    fireEvent.change(screen.getByLabelText("resource type filter"), {
      target: { value: "aws_s3_bucket" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await screen.findByRole("button", { name: "bucket-filtered" });

    await act(async () => {
      resolveNext(listEnvelope([row("r2", "stale-role-b")], { truncated: false }));
    });
    expect(screen.queryByText("stale-role-b")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "bucket-filtered" })).toBeInTheDocument();
    // The filter change reset paging to page 1.
    expect(screen.getByText(/^Page 1 · 1 on this page/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Prev/ })).toBeDisabled();
  });

  it("applies every filter to the API and syncs it into the URL", async () => {
    const { client: api, paths } = client(() =>
      listEnvelope([row("r1", "role-a")], { truncated: false }),
    );
    renderPage(api);
    await screen.findByRole("button", { name: "role-a" });

    fireEvent.change(screen.getByLabelText("search cloud resources"), {
      target: { value: "checkout" },
    });
    fireEvent.change(screen.getByLabelText("provider filter"), { target: { value: "aws" } });
    fireEvent.change(screen.getByLabelText("management origin filter"), {
      target: { value: "observed" },
    });
    fireEvent.change(screen.getByLabelText("owning repository filter"), {
      target: { value: "repository:checkout-service" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    await waitFor(() =>
      expect(
        paths.some(
          (p) =>
            p.startsWith("/api/v0/cloud/resources?") &&
            p.includes("q=checkout") &&
            p.includes("provider=aws") &&
            p.includes("management_origin=observed") &&
            p.includes("owning_repo_id=repository%3Acheckout-service"),
        ),
      ).toBe(true),
    );
    expect(
      paths.some(
        (p) => p.startsWith("/api/v0/cloud/resources/summary") && p.includes("q=checkout"),
      ),
    ).toBe(true);
    const params = new URLSearchParams(search());
    expect(params.get("q")).toBe("checkout");
    expect(params.get("provider")).toBe("aws");
    expect(params.get("management_origin")).toBe("observed");
    expect(params.get("owning_repo_id")).toBe("repository:checkout-service");
    expect(params.has("tab")).toBe(false);
  });

  it("shows an inline hint instead of sending a 1-2 character search", async () => {
    const { client: api, paths } = client(() =>
      listEnvelope([row("r1", "role-a")], { truncated: false }),
    );
    renderPage(api);
    await screen.findByRole("button", { name: "role-a" });
    const before = paths.length;

    fireEvent.change(screen.getByLabelText("search cloud resources"), { target: { value: "ab" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(screen.getByRole("alert")).toHaveTextContent("Enter at least 3 characters to search");
    expect(paths.length).toBe(before);
    expect(paths.every((p) => !p.includes("q=ab"))).toBe(true);
  });

  it("hydrates filters and tab from the URL", async () => {
    const { client: api, paths } = client(() =>
      listEnvelope([row("r1", "role-a")], { truncated: false }),
    );
    renderPage(api, "/cloud?region=us-west-2&account_id=acct-1&q=ab");
    await screen.findByRole("button", { name: "role-a" });
    const first = paths.find((p) => p.startsWith("/api/v0/cloud/resources?")) ?? "";
    expect(first).toContain("region=us-west-2");
    expect(first).toContain("account_id=acct-1");
    expect(first).not.toContain("q=");
    expect(screen.getByLabelText("region filter")).toHaveValue("us-west-2");
  });

  it("toggles a server filter from a summary facet", async () => {
    const { client: api, paths } = client(() =>
      listEnvelope([row("r1", "role-a")], { truncated: false }),
    );
    renderPage(api);
    const accounts = await screen.findByRole("group", { name: "Accounts facets" });
    const pill = within(accounts).getByRole("button", { name: /123456789012/ });
    fireEvent.click(pill);
    await waitFor(() =>
      expect(new URLSearchParams(search()).get("account_id")).toBe("123456789012"),
    );
    await waitFor(() =>
      expect(
        paths.some(
          (p) => p.startsWith("/api/v0/cloud/resources?") && p.includes("account_id=123456789012"),
        ),
      ).toBe(true),
    );
    const pressed = await within(
      await screen.findByRole("group", { name: "Accounts facets" }),
    ).findByRole("button", { name: /123456789012/ });
    expect(pressed).toHaveAttribute("aria-pressed", "true");
    fireEvent.click(pressed);
    await waitFor(() => expect(new URLSearchParams(search()).has("account_id")).toBe(false));
  });

  it("falls back to labeled page counts when the summary is unavailable", async () => {
    const { client: api } = client(
      () => listEnvelope([row("r1", "role-a"), row("r2", "role-b")], { truncated: false }),
      () => {
        throw new Error("HTTP 404");
      },
    );
    renderPage(api);
    await screen.findByRole("button", { name: "role-a" });
    expect(await screen.findByText(/Fleet summary unavailable \(HTTP 404\)/)).toBeInTheDocument();
    expect(screen.getAllByText("on this page").length).toBe(4);
    expect(screen.queryByText("fleet total in scope")).not.toBeInTheDocument();
  });

  it("opens and dismisses the resource inspector", async () => {
    const { client: api } = client(() =>
      listEnvelope(
        [
          row("r1", "role-a", {
            terraform_state_address: "module.checkout.aws_iam_role.a",
            attributes: { path: "/service/" },
          }),
        ],
        { truncated: false },
      ),
    );
    renderPage(api);
    fireEvent.click(await screen.findByRole("button", { name: "role-a" }));
    const dialog = screen.getByRole("dialog", { name: "role-a" });
    expect(dialog).toHaveFocus();
    expect(within(dialog).getByText("module.checkout.aws_iam_role.a")).toBeInTheDocument();
    expect(within(dialog).getByText("/service/")).toBeInTheDocument();
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("switches tabs with the keyboard and keeps filters in the URL", async () => {
    const { client: api } = client(() => listEnvelope([row("r1", "role-a")], { truncated: false }));
    renderPage(api, "/cloud?provider=aws");
    const resources = screen.getByRole("tab", { name: "Resources" });
    fireEvent.keyDown(resources, { key: "ArrowRight" });
    await waitFor(() => expect(new URLSearchParams(search()).get("tab")).toBe("inventory"));
    expect(new URLSearchParams(search()).get("provider")).toBe("aws");
    const inventory = screen.getByRole("tab", { name: "Canonical Inventory" });
    expect(inventory).toHaveAttribute("aria-selected", "true");
    expect(inventory).toHaveFocus();
    expect(await screen.findByText("Canonical inventory")).toBeInTheDocument();

    fireEvent.keyDown(inventory, { key: "End" });
    await waitFor(() => expect(new URLSearchParams(search()).get("tab")).toBe("topology"));
    expect(await screen.findByText("Network topology")).toBeInTheDocument();
    fireEvent.keyDown(screen.getByRole("tab", { name: "Topology" }), { key: "ArrowRight" });
    await waitFor(() => expect(new URLSearchParams(search()).has("tab")).toBe(false));
    fireEvent.keyDown(screen.getByRole("tab", { name: "Resources" }), { key: "ArrowLeft" });
    await waitFor(() => expect(new URLSearchParams(search()).get("tab")).toBe("topology"));
    fireEvent.keyDown(screen.getByRole("tab", { name: "Topology" }), { key: "Home" });
    await waitFor(() => expect(new URLSearchParams(search()).has("tab")).toBe(false));
  });

  it("renders an error state when the endpoint fails", async () => {
    const { client: api } = client(() => {
      throw new Error("HTTP 503");
    });
    renderPage(api);
    expect(await screen.findByText(/Failed to load: HTTP 503/)).toBeInTheDocument();
  });

  it("renders a non-blank connect state without a client", async () => {
    render(
      <MemoryRouter initialEntries={["/cloud"]}>
        <CloudPage />
      </MemoryRouter>,
    );
    expect(
      await screen.findByText("Connect to an Eshu API to browse cloud resources."),
    ).toBeInTheDocument();
  });

  it("resolves human repository selection in the owning repository picker", async () => {
    const { client: api } = client(() => listEnvelope([row("r1", "role-a")], { truncated: false }));
    render(
      <MemoryRouter initialEntries={["/cloud"]}>
        <CloudPage
          client={api}
          repositories={[
            {
              groupKey: "payments",
              groupKind: "product",
              groupReason: "fixture",
              groupSource: "repo_slug_namespace",
              groupTruth: "derived",
              id: "repository:r_pay123",
              isDependency: false,
              name: "payments-api",
              remoteUrl: "",
              repoSlug: "acme/payments-api",
            },
          ]}
        />
        <LocationProbe />
      </MemoryRouter>,
    );

    await screen.findByRole("button", { name: "role-a" });
    const repoPicker = screen.getByRole("combobox", { name: "owning repository filter" });
    fireEvent.focus(repoPicker);
    fireEvent.mouseDown(await screen.findByRole("option", { name: /payments-api/i }));
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    await waitFor(() =>
      expect(new URLSearchParams(search()).get("owning_repo_id")).toBe("repository:r_pay123"),
    );
  });
});
