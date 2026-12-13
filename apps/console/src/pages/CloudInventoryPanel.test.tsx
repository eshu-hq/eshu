import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { CloudInventoryPanel } from "./CloudInventoryPanel";
import type { EshuApiClient } from "../api/client";

const truth = {
  capability: "cloud_inventory.readback.list",
  freshness: { state: "fresh" },
  level: "exact",
  profile: "production",
};

function inventoryRow(uid: string, overrides: Record<string, unknown> = {}) {
  return {
    cloud_resource_uid: uid,
    provider: "aws",
    resource_type: "AWS::S3::Bucket",
    management_origin: "declared",
    scope_id: "cloud-scope:aws:123456789012",
    generation_id: "aws-gen-1",
    source_state: "exact",
    evidence: { declared: true, applied: true, observed: false },
    ...overrides,
  };
}

function renderPanel(get: (path: string) => unknown, props: Record<string, string> = {}) {
  const client = { get: vi.fn(get) } as unknown as EshuApiClient;
  render(
    <MemoryRouter>
      <CloudInventoryPanel
        accountId={props.accountId ?? ""}
        client={client}
        provider={props.provider ?? ""}
        managementOrigin={props.managementOrigin}
      />
    </MemoryRouter>,
  );
  return client.get as unknown as ReturnType<typeof vi.fn>;
}

describe("CloudInventoryPanel", () => {
  it("renders canonical source-state rollups from the inventory readback", async () => {
    const get = renderPanel(
      async () => ({
        data: {
          resources: [
            inventoryRow("aws:123456789012:AWS::S3::Bucket:assets"),
            inventoryRow("aws:123456789012:AWS::IAM::Role:runtime", {
              resource_type: "AWS::IAM::Role",
              management_origin: "observed",
              source_state: "derived",
              evidence: { declared: false, applied: false, observed: true },
            }),
          ],
          count: 2,
          limit: 50,
          truncated: false,
        },
        error: null,
        truth,
      }),
      { accountId: "123456789012", provider: "aws", managementOrigin: "observed" },
    );

    await waitFor(() => expect(screen.getByText("2 canonical identities")).toBeInTheDocument());
    expect(screen.getByText("Canonical inventory")).toBeInTheDocument();
    expect(screen.getByText("exact · 1")).toBeInTheDocument();
    expect(screen.getByText("derived · 1")).toBeInTheDocument();
    expect(screen.getByText("AWS::S3::Bucket")).toBeInTheDocument();
    expect(screen.getByText("observed")).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "aws:123456789012:AWS::IAM::Role:runtime" }),
    ).toHaveAttribute("href", "/explorer?q=aws%3A123456789012%3AAWS%3A%3AIAM%3A%3ARole%3Aruntime");
    const path = String(get.mock.calls[0]?.[0] ?? "");
    expect(path).toContain("/api/v0/cloud/inventory");
    expect(path).toContain("account_id=123456789012");
    expect(path).toContain("provider=aws");
    expect(path).toContain("management_origin=observed");
  });

  it("renders the full page instead of truncating to eight rows", async () => {
    const resources = Array.from({ length: 12 }, (_, i) => inventoryRow(`uid-${i}`));
    renderPanel(async () => ({
      data: { resources, count: 12, limit: 50, truncated: false },
      error: null,
      truth,
    }));
    await waitFor(() => expect(screen.getByText("12 canonical identities")).toBeInTheDocument());
    expect(screen.getAllByRole("link", { name: /^uid-/ })).toHaveLength(12);
  });

  it("pages with the server cursor", async () => {
    const get = renderPanel(async (path: string) =>
      path.includes("cursor=c2")
        ? {
            data: {
              resources: [inventoryRow("uid-page-2")],
              count: 1,
              limit: 50,
              truncated: false,
            },
            error: null,
            truth,
          }
        : {
            data: {
              resources: [inventoryRow("uid-page-1")],
              count: 1,
              limit: 50,
              truncated: true,
              next_cursor: "c2",
            },
            error: null,
            truth,
          },
    );
    await screen.findByRole("link", { name: "uid-page-1" });
    fireEvent.click(screen.getByRole("button", { name: /Next/ }));
    await screen.findByRole("link", { name: "uid-page-2" });
    expect(String(get.mock.calls[get.mock.calls.length - 1]?.[0])).toContain("cursor=c2");
    expect(screen.getByRole("button", { name: /Next/ })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: /Prev/ }));
    await screen.findByRole("link", { name: "uid-page-1" });
  });

  it("surfaces unsupported inventory readback instead of fabricating rows", async () => {
    renderPanel(async () => {
      throw new Error("unsupported capability");
    });
    await waitFor(() =>
      expect(screen.getByText(/Canonical inventory unavailable/)).toBeInTheDocument(),
    );
  });

  it("withholds account_id when provider is empty instead of sending a 400", async () => {
    const get = renderPanel(
      async () => ({
        data: { resources: [inventoryRow("uid-all")], count: 1, limit: 50, truncated: false },
        error: null,
        truth,
      }),
      { accountId: "123456789012", provider: "" },
    );
    await screen.findByRole("link", { name: "uid-all" });
    const path = String(get.mock.calls[0]?.[0] ?? "");
    expect(path).not.toContain("account_id=");
    expect(screen.getByText(/Account filter "123456789012" was withheld/)).toBeInTheDocument();
  });

  it("maps gcp, azure, and aws_cloud providers to the matching inventory alias", async () => {
    const gcpGet = renderPanel(
      async () => ({
        data: { resources: [], count: 0, limit: 50, truncated: false },
        error: null,
        truth,
      }),
      { accountId: "proj-1", provider: "gcp" },
    );
    await waitFor(() => expect(gcpGet).toHaveBeenCalled());
    expect(String(gcpGet.mock.calls[0]?.[0] ?? "")).toContain("provider=gcp");
    expect(String(gcpGet.mock.calls[0]?.[0] ?? "")).toContain("project_id=proj-1");
    expect(String(gcpGet.mock.calls[0]?.[0] ?? "")).not.toContain("account_id=");

    const azureGet = renderPanel(
      async () => ({
        data: { resources: [], count: 0, limit: 50, truncated: false },
        error: null,
        truth,
      }),
      { accountId: "sub-1", provider: "azure" },
    );
    await waitFor(() => expect(azureGet).toHaveBeenCalled());
    expect(String(azureGet.mock.calls[0]?.[0] ?? "")).toContain("provider=azure");
    expect(String(azureGet.mock.calls[0]?.[0] ?? "")).toContain("subscription_id=sub-1");

    const awsAliasGet = renderPanel(
      async () => ({
        data: { resources: [], count: 0, limit: 50, truncated: false },
        error: null,
        truth,
      }),
      { accountId: "123456789012", provider: "aws_cloud" },
    );
    await waitFor(() => expect(awsAliasGet).toHaveBeenCalled());
    expect(String(awsAliasGet.mock.calls[0]?.[0] ?? "")).toContain("provider=aws");
    expect(String(awsAliasGet.mock.calls[0]?.[0] ?? "")).toContain("account_id=123456789012");
  });

  it("withholds unsupported providers and displays a clear note", async () => {
    const get = renderPanel(
      async () => ({
        data: { resources: [], count: 0, limit: 50, truncated: false },
        error: null,
        truth,
      }),
      { accountId: "acct-9", provider: "customcloud" },
    );
    await waitFor(() => expect(get).toHaveBeenCalled());
    const path = String(get.mock.calls[0]?.[0] ?? "");
    expect(path).not.toContain("provider=");
    expect(path).not.toContain("account_id=");
    expect(screen.getByText(/Provider filter "customcloud" is not supported/)).toBeInTheDocument();
  });
});
