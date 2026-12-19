// pages/AdminPage.test.tsx
// Verifies the tabbed capability-aware AdminPage workbench composes each
// section lazily, degrades cleanly to "unavailable" when loaders fail, and
// gates tabs by granted permission families (#4969).
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, it, expect, vi } from "vitest";

import { AdminPage } from "./AdminPage";
import type { BrowserSessionAuth, EshuApiClient } from "../api/client";

function makeAuth(overrides: Partial<BrowserSessionAuth> = {}): BrowserSessionAuth {
  return {
    mode: "browser_session",
    all_scopes: false,
    permission_catalog_enforced: true,
    ...overrides,
  };
}

describe("AdminPage", () => {
  it("renders the page heading, all admin tabs, and mounts each section lazily on selection", async () => {
    const getJson = vi.fn(async (_path: string) => ({}));
    const client = { getJson } as unknown as EshuApiClient;
    render(<AdminPage client={client} />);

    expect(screen.getByRole("heading", { level: 2, name: "Admin" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Identity & Access" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByRole("tab", { name: "Users & Roles" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "API tokens" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Audit" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Evidence bundle" })).toBeInTheDocument();

    // Default tab loads Identity & Access without eagerly mounting or fetching Audit/Tokens.
    expect(await screen.findByRole("tab", { name: "Providers" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Group → role mappings" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Sign-in policy" })).toBeInTheDocument();
    expect(screen.queryByText("Role assignments")).not.toBeInTheDocument();
    const initialPaths = getJson.mock.calls.map((call) => String(call[0]));
    expect(initialPaths.some((p) => p.includes("/audit"))).toBe(false);
    expect(initialPaths.some((p) => p.includes("/tokens"))).toBe(false);

    fireEvent.click(screen.getByRole("tab", { name: "Users & Roles" }));
    expect(await screen.findByText("Invitations")).toBeInTheDocument();
    expect(screen.getByText("Role assignments")).toBeInTheDocument();
    expect(screen.getByText("Roles & grants")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "API tokens" }));
    expect(await screen.findByText("No API tokens found.")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Audit" }));
    expect(await screen.findByText("No audit events found.")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Evidence bundle" }));
    expect(await screen.findByText(/GET \/api\/v0\/evidence\/bundle/)).toBeInTheDocument();
  });

  it("preserves mounted panel state (such as a newly created token) across tab switches", async () => {
    const getJson = vi.fn(async (path: string) => {
      if (path.includes("/tokens")) return { tokens: [] };
      return {};
    });
    const postJson = vi.fn(async () => ({
      token_id: "tok_sp_1",
      raw_token: "eshu_tok_once_secret_value",
      name: "ci-bot",
      principal_kind: "service",
    }));
    const client = { getJson, postJson } as unknown as EshuApiClient;
    render(<AdminPage client={client} />);

    fireEvent.click(screen.getByRole("tab", { name: "API tokens" }));
    expect(await screen.findByText("No API tokens found.")).toBeInTheDocument();

    // Open the service-principal token form and type a draft service principal ID, then switch away and back.
    fireEvent.click(screen.getByRole("button", { name: "Create service principal token" }));
    const spInput = screen.getByLabelText("Service principal ID") as HTMLInputElement;
    fireEvent.change(spInput, { target: { value: "sp_deploy_bot" } });
    expect(spInput.value).toBe("sp_deploy_bot");

    fireEvent.click(screen.getByRole("tab", { name: "Audit" }));
    expect(await screen.findByText("No audit events found.")).toBeInTheDocument();
    expect(screen.getByRole("tabpanel", { name: "Audit" })).toBeVisible();
    expect(screen.getByLabelText("Service principal ID")).not.toBeVisible();

    fireEvent.click(screen.getByRole("tab", { name: "API tokens" }));
    const restoredInput = screen.getByLabelText("Service principal ID") as HTMLInputElement;
    expect(restoredInput).toBeVisible();
    expect(restoredInput.value).toBe("sp_deploy_bot");
    expect(screen.getByText("No audit events found.")).not.toBeVisible();
  });

  it("preserves default Identity & Access tab state (open provider drawer) across the first switch away and back", async () => {
    const getJson = vi.fn(async (path: string) => {
      if (path.includes("/providers")) return { providers: [] };
      return {};
    });
    const client = { getJson } as unknown as EshuApiClient;
    render(<AdminPage client={client} />);

    // Open Add provider on the initial default tab without clicking Identity & Access first.
    fireEvent.click(await screen.findByRole("button", { name: "Add provider" }));
    await screen.findByRole("dialog", { name: "Add provider" });
    const issuerInput = screen.getByLabelText("Issuer") as HTMLInputElement;
    fireEvent.change(issuerInput, { target: { value: "https://idp.example.test" } });
    expect(issuerInput.value).toBe("https://idp.example.test");

    fireEvent.click(screen.getByRole("tab", { name: "Audit" }));
    expect(await screen.findByText("No audit events found.")).toBeInTheDocument();
    expect(screen.getByRole("tabpanel", { name: "Audit" })).toBeVisible();
    expect(screen.getByLabelText("Issuer")).not.toBeVisible();

    fireEvent.click(screen.getByRole("tab", { name: "Identity & Access" }));
    const restoredIssuer = screen.getByLabelText("Issuer") as HTMLInputElement;
    expect(restoredIssuer).toBeVisible();
    expect(restoredIssuer.value).toBe("https://idp.example.test");
    expect(screen.getByText("No audit events found.")).not.toBeVisible();
  });

  it("supports ArrowLeft, ArrowRight, and Home/End keyboard navigation across top-level tabs", async () => {
    const client = { getJson: vi.fn(async () => ({})) } as unknown as EshuApiClient;
    render(<AdminPage client={client} />);

    const firstTab = screen.getByRole("tab", { name: "Identity & Access" });
    const secondTab = screen.getByRole("tab", { name: "Users & Roles" });
    const lastTab = screen.getByRole("tab", { name: "Evidence bundle" });

    firstTab.focus();
    fireEvent.keyDown(firstTab, { key: "ArrowRight" });
    expect(secondTab).toHaveAttribute("aria-selected", "true");
    expect(document.activeElement).toBe(secondTab);

    fireEvent.keyDown(secondTab, { key: "ArrowLeft" });
    expect(firstTab).toHaveAttribute("aria-selected", "true");
    expect(document.activeElement).toBe(firstTab);

    fireEvent.keyDown(firstTab, { key: "ArrowLeft" });
    expect(lastTab).toHaveAttribute("aria-selected", "true");
    expect(document.activeElement).toBe(lastTab);

    fireEvent.keyDown(lastTab, { key: "Home" });
    expect(firstTab).toHaveAttribute("aria-selected", "true");
    expect(document.activeElement).toBe(firstTab);

    fireEvent.keyDown(firstTab, { key: "End" });
    expect(lastTab).toHaveAttribute("aria-selected", "true");
    expect(document.activeElement).toBe(lastTab);
  });

  it("gates sub-panels inside Users & Roles for a roles_grants-only grant", async () => {
    const client = { getJson: async () => ({}) } as unknown as EshuApiClient;
    render(
      <AdminPage
        client={client}
        auth={makeAuth({ allowed_permission_features: ["roles_grants"] })}
      />,
    );
    expect(await screen.findByText("Roles & grants")).toBeInTheDocument();
    expect(screen.getByText("Role assignments")).toBeInTheDocument();
    expect(screen.queryByText("Invitations")).not.toBeInTheDocument();
    expect(screen.queryByRole("tablist")).not.toBeInTheDocument();
  });

  it("degrades active panels to 'unavailable' when loaders fail (no fabrication)", async () => {
    const client = {
      getJson: async () => {
        throw new Error("503");
      },
    } as unknown as EshuApiClient;
    render(<AdminPage client={client} />);
    await waitFor(() =>
      expect(screen.getAllByText(/unavailable from this source/).length).toBeGreaterThan(0),
    );
  });

  it("renders unavailable when no client is provided", async () => {
    render(<AdminPage client={undefined} />);
    await waitFor(() =>
      expect(screen.getAllByText(/unavailable from this source/).length).toBeGreaterThan(0),
    );
  });

  it("renders only the Tokens panel without a redundant tab bar for a `tokens`-only grant (#4969 partial grant)", async () => {
    const client = {
      getJson: async () => ({}),
    } as unknown as EshuApiClient;
    render(
      <AdminPage client={client} auth={makeAuth({ allowed_permission_features: ["tokens"] })} />,
    );
    await waitFor(() => expect(screen.getByText("API tokens")).toBeInTheDocument());
    expect(screen.queryByRole("tablist")).not.toBeInTheDocument();
    expect(screen.queryByText("Invitations")).not.toBeInTheDocument();
    expect(screen.queryByText("Identity & Access")).not.toBeInTheDocument();
    expect(screen.queryByText("Audit")).not.toBeInTheDocument();
    expect(screen.queryByText("Evidence bundle")).not.toBeInTheDocument();
  });

  it("renders every admin tab for a full admin session (all_scopes)", async () => {
    const client = {
      getJson: async () => ({}),
    } as unknown as EshuApiClient;
    render(<AdminPage client={client} auth={makeAuth({ all_scopes: true })} />);
    expect(screen.getByRole("tab", { name: "Identity & Access" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Users & Roles" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "API tokens" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Audit" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Evidence bundle" })).toBeInTheDocument();
  });

  it("renders no tabs or panels when the catalog is enforced and no admin family is granted", () => {
    const client = {
      getJson: async () => ({}),
    } as unknown as EshuApiClient;
    render(<AdminPage client={client} auth={makeAuth({ allowed_permission_features: [] })} />);
    expect(screen.queryByRole("tablist")).not.toBeInTheDocument();
    expect(screen.queryByText("Invitations")).not.toBeInTheDocument();
    expect(screen.queryByText("API tokens")).not.toBeInTheDocument();
    expect(screen.queryByText("Audit")).not.toBeInTheDocument();
    expect(screen.queryByText("Evidence bundle")).not.toBeInTheDocument();
  });
});
