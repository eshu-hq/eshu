import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { emptyRuntimeClient, envelope, renderDriftPage } from "./cloudDriftTestSupport";
import type { EshuApiClient } from "../../api/client";

function location(): string {
  return screen.getByTestId("drift-location").textContent ?? "";
}

function pagedClient(): EshuApiClient & { readonly post: ReturnType<typeof vi.fn> } {
  return {
    get: vi.fn(),
    post: vi.fn(async (path: string, body: { readonly offset?: number }) => {
      if (path !== "/api/v0/cloud/runtime-drift/findings") {
        return envelope({ candidates: [], drift_findings: [], findings: [] });
      }
      const second = body.offset === 50;
      return envelope({
        drift_findings: [
          {
            cloud_resource_uid: second
              ? "cloud-resource:gcs:page-two"
              : "cloud-resource:gcs:page-one",
            fact_id: second ? "fact:2" : "fact:1",
            provider: "gcp",
          },
          ...(second ? [] : [{ fact_id: "fact:no-uid", provider: "gcp" }]),
        ],
        limit: 50,
        next_offset: second ? null : 50,
        offset: body.offset ?? 0,
        total_findings_count: 51,
        truncated: !second,
      });
    }),
  } as unknown as EshuApiClient & { readonly post: ReturnType<typeof vi.fn> };
}

describe("CloudDriftPage workbench tabs", () => {
  it("keeps legacy URLs on the runtime tab and moves tabs with the keyboard", async () => {
    renderDriftPage("/cloud-drift?account_id=123456789012&provider=aws", emptyRuntimeClient());

    const runtime = screen.getByRole("tab", { name: "Runtime & unmanaged" });
    expect(runtime).toHaveAttribute("aria-selected", "true");
    expect(runtime).toHaveAttribute("aria-controls", "drift-panel-runtime");
    expect(runtime).toHaveAttribute("tabIndex", "0");
    const terraform = screen.getByRole("tab", { name: "Terraform config vs state" });
    expect(terraform).not.toHaveAttribute("aria-controls");
    expect(terraform).toHaveAttribute("tabIndex", "-1");
    expect(screen.getByRole("tabpanel")).toHaveAttribute("id", "drift-panel-runtime");
    expect(location()).toBe("/cloud-drift?account_id=123456789012&provider=aws");

    fireEvent.keyDown(runtime, { key: "ArrowRight" });
    await waitFor(() =>
      expect(location()).toBe("/cloud-drift?account_id=123456789012&provider=aws&tab=terraform"),
    );
    expect(await screen.findByLabelText("State snapshot scope ID")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Terraform config vs state" })).toHaveFocus();
    expect(screen.queryByLabelText("Account ID filter")).not.toBeInTheDocument();

    fireEvent.keyDown(screen.getByRole("tab", { name: "Terraform config vs state" }), {
      key: "End",
    });
    await waitFor(() => expect(location()).toContain("tab=packet"));
    fireEvent.keyDown(screen.getByRole("tab", { name: "Evidence packet" }), { key: "ArrowRight" });
    await waitFor(() =>
      expect(location()).toBe("/cloud-drift?account_id=123456789012&provider=aws"),
    );
    expect(screen.getByLabelText("Account ID filter")).toHaveValue("123456789012");
  });
});

describe("CloudDriftPage URL-owned runtime scope", () => {
  it("writes submitted filters to the URL and restores the draft on history back", async () => {
    const client = emptyRuntimeClient();
    renderDriftPage("/cloud-drift", client);

    fireEvent.change(screen.getByLabelText("Scope ID filter"), {
      target: { value: "aws:123456789012:us-east-1" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load drift findings" }));
    await waitFor(() =>
      expect(location()).toBe("/cloud-drift?scope_id=aws%3A123456789012%3Aus-east-1"),
    );
    await waitFor(() => expect(client.post).toHaveBeenCalled());

    // An unchanged re-submit retries without pushing a duplicate entry.
    const before = client.post.mock.calls.length;
    fireEvent.click(screen.getByRole("button", { name: "Load drift findings" }));
    await waitFor(() => expect(client.post.mock.calls.length).toBeGreaterThan(before));

    fireEvent.click(screen.getByRole("button", { name: "history back" }));
    await waitFor(() => expect(location()).toBe("/cloud-drift"));
    expect(screen.getByLabelText("Scope ID filter")).toHaveValue("");
    expect(
      screen.getByText("Enter a scope or account to load drift evidence."),
    ).toBeInTheDocument();
  });

  it("never re-requests the previous scope when a new scope is submitted", async () => {
    const client = emptyRuntimeClient();
    renderDriftPage("/cloud-drift?account_id=demo-account&provider=aws", client);
    await waitFor(() => expect(client.post).toHaveBeenCalledTimes(4));

    fireEvent.change(screen.getByLabelText("Account ID filter"), {
      target: { value: "123456789012" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load drift findings" }));
    await waitFor(() => expect(client.post).toHaveBeenCalledTimes(8));
    const accounts = client.post.mock.calls
      .slice(4)
      .map((call) => (call[1] as { readonly account_id?: string }).account_id);
    expect(accounts).toEqual(["123456789012", "123456789012", "123456789012", "123456789012"]);
  });

  it("loads demo defaults first and keeps Reset empty afterwards", async () => {
    const client = emptyRuntimeClient();
    renderDriftPage("/cloud-drift", client, {
      accountId: "demo-account",
      provider: "aws",
      region: "us-east-1",
      scopeId: "aws:demo-account",
      terraformScopeId: "state_snapshot:s3:demo-prod",
    });

    expect(screen.getByLabelText("Account ID filter")).toHaveValue("demo-account");
    await waitFor(() =>
      expect(client.post).toHaveBeenCalledWith(
        "/api/v0/cloud/runtime-drift/findings",
        expect.objectContaining({ account_id: "demo-account", scope_id: "aws:demo-account" }),
        expect.objectContaining({ signal: expect.any(AbortSignal) as unknown }),
      ),
    );
    const calls = client.post.mock.calls.length;

    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    expect(
      await screen.findByText("Enter a scope or account to load drift evidence."),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Account ID filter")).toHaveValue("");
    expect(client.post.mock.calls.length).toBe(calls);
    expect(location()).toBe("/cloud-drift");
  });

  it("offers GCP project and Azure subscription aliases as bounded scopes", async () => {
    const client = emptyRuntimeClient();
    renderDriftPage("/cloud-drift", client);

    expect(screen.queryByLabelText("Project ID filter")).not.toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Provider filter"), { target: { value: "gcp" } });
    fireEvent.change(screen.getByLabelText("Project ID filter"), {
      target: { value: "demo-project" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Load drift findings" }));

    await waitFor(() =>
      expect(client.post).toHaveBeenCalledWith(
        "/api/v0/cloud/runtime-drift/findings",
        { limit: 50, offset: 0, project_id: "demo-project", provider: "gcp" },
        expect.anything(),
      ),
    );
    expect(location()).toBe("/cloud-drift?provider=gcp&project_id=demo-project");
    // GCP scopes never call the AWS-only surfaces.
    expect(client.post.mock.calls.map((call) => call[0] as unknown)).toEqual([
      "/api/v0/cloud/runtime-drift/findings",
    ]);

    fireEvent.change(screen.getByLabelText("Provider filter"), { target: { value: "azure" } });
    expect(screen.getByLabelText("Subscription ID filter")).toBeInTheDocument();
  });
});

describe("CloudDriftPage provider-neutral paging and pivots", () => {
  it("pages forward and back and links canonical resources to Graph Explorer", async () => {
    const client = pagedClient();
    renderDriftPage("/cloud-drift?provider=gcp&project_id=demo-project", client);

    expect(await screen.findByText("cloud-resource:gcs:page-one")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Open cloud-resource:gcs:page-one in Graph Explorer" }),
    ).toHaveAttribute("href", "/explorer?q=cloud-resource%3Agcs%3Apage-one");
    expect(screen.getByText("No canonical id")).toBeInTheDocument();
    expect(screen.getAllByRole("columnheader", { name: "Actions" })).toHaveLength(2);
    expect(screen.getByRole("button", { name: "Previous" })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: "Next multi-cloud drift page" }));
    expect(await screen.findByText("cloud-resource:gcs:page-two")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next multi-cloud drift page" })).toBeDisabled();
    expect(screen.getByText("Multi-cloud drift").closest(".studio-bento-tile")).toHaveTextContent(
      "51",
    );
    expect(screen.getByText("Infrastructure · Drift & Governance")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Multi-cloud drift table" })).toHaveAttribute(
      "tabindex",
      "0",
    );

    fireEvent.click(screen.getByRole("button", { name: "Previous" }));
    expect(await screen.findByText("cloud-resource:gcs:page-one")).toBeInTheDocument();
    expect(screen.queryByText("cloud-resource:gcs:page-two")).not.toBeInTheDocument();
    const offsets = client.post.mock.calls
      .filter((call) => call[0] === "/api/v0/cloud/runtime-drift/findings")
      .map((call) => (call[1] as { readonly offset: number }).offset);
    expect(offsets).toEqual([0, 50]);
  });

  it("never renders stacked cells or empty headers directly on table cells", async () => {
    renderDriftPage("/cloud-drift?provider=gcp&project_id=demo-project", pagedClient());
    expect(await screen.findByText("cloud-resource:gcs:page-one")).toBeInTheDocument();

    expect(document.querySelectorAll("td.cell-stack")).toHaveLength(0);
    for (const header of document.querySelectorAll("th")) {
      expect(header.textContent?.trim()).not.toBe("");
    }
  });
});
