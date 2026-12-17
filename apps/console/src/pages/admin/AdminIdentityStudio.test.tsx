// pages/admin/AdminIdentityStudio.test.tsx
// Regression tests for the redesigned Admin Identity & Access experience:
// zero-date formatting, Bento security posture strip, 1-click Enable for draft
// providers, Quick-Add Okta/GitHub templates, split-pane guided drawer with
// live Sign-In preview, no redundant double-save on enable, Sign-in policy
// live preview + "Never updated", role datalist pickers, and CSS import wiring.
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, it, expect, vi } from "vitest";

import { AdminAssignmentsPanel } from "./AdminAssignmentsPanel";
import { fmt, fmtRelative, isZeroTimestamp, shortId, BUILTIN_ROLES } from "./adminFormat";
import { AdminIdPGroupMappingsPanel } from "./AdminIdPGroupMappingsPanel";
import { AdminPostureStrip } from "./AdminPostureStrip";
import { AdminProvidersPanel } from "./AdminProvidersPanel";
import { ProviderConfigDrawer } from "./ProviderConfigDrawer";
import { SignInPolicyPanel } from "./SignInPolicyPanel";
import type { EshuApiClient } from "../../api/client";

describe("adminFormat helpers", () => {
  it("treats Go zero timestamps as em-dash instead of year 1 AD", () => {
    expect(isZeroTimestamp("0001-01-01T00:00:00Z")).toBe(true);
    expect(fmt("0001-01-01T00:00:00Z")).toBe("—");
    expect(fmtRelative("0001-01-01T00:00:00Z")).toBe("—");
    expect(fmt(undefined)).toBe("—");
  });

  it("formats recent relative timestamps and truncates long opaque IDs", () => {
    const now = Date.parse("2026-12-17T12:00:00Z");
    expect(fmtRelative("2026-12-17T11:59:45Z", now)).toBe("just now");
    expect(fmtRelative("2026-12-17T11:45:00Z", now)).toBe("15m ago");
    expect(fmtRelative("2026-12-17T09:00:00Z", now)).toBe("3h ago");
    expect(fmtRelative("2026-12-15T12:00:00Z", now)).toBe("2d ago");
    expect(shortId("pc_334b702b51fd2ec16a002dda36ca6526")).toBe("pc_334b7…a6526");
    expect(shortId("pc_1")).toBe("pc_1");
  });
});

describe("AdminPostureStrip", () => {
  it("renders live sign-in mode, provider counts, MFA policy, and session window", async () => {
    const client = {
      getJson: vi.fn(async (path: string) => {
        if (path.includes("provider-configs")) {
          return {
            provider_configs: [
              { provider_config_id: "pc_1", provider_kind: "external_oidc", status: "active" },
              { provider_config_id: "pc_2", provider_kind: "external_github", status: "draft" },
            ],
            truncated: false,
          };
        }
        return {
          require_sso: false,
          allow_local_user_creation: true,
          require_mfa_for_all_users: true,
          idle_timeout_seconds: 1800,
          absolute_timeout_seconds: 43200,
        };
      }),
    } as unknown as EshuApiClient;

    render(<AdminPostureStrip client={client} />);
    expect(await screen.findByText("Hybrid")).toBeInTheDocument();
    expect(screen.getByText("1 active")).toBeInTheDocument();
    expect(screen.getByText("1 draft ready to test or enable")).toBeInTheDocument();
    expect(screen.getByText("All users")).toBeInTheDocument();
    expect(screen.getByText("30m / 12h")).toBeInTheDocument();
  });
});

describe("AdminProvidersPanel redesign", () => {
  it("renders friendly GitHub label, org chip, em-dash for zero date, and 1-click Enable for draft rows", async () => {
    const postJson = vi.fn(async () => ({
      provider_config_id: "pc_334b702b51fd2ec16a002dda36ca6526",
      revision_id: "rev_1",
      status: "active",
      changed: true,
    }));
    const client = {
      getJson: vi.fn(async (path: string) => {
        if (path.includes("idp-group-mappings")) return { group_mappings: [] };
        return {
          provider_configs: [
            {
              provider_config_id: "pc_334b702b51fd2ec16a002dda36ca6526",
              provider_kind: "external_github",
              status: "draft",
              brand_preset: "github",
              configuration: { client_id: "Ov23li", allowed_orgs: ["acme-org"] },
              has_secret: true,
              shadowed_by_environment: false,
              managed_by: "database",
              updated_at: "0001-01-01T00:00:00Z",
            },
          ],
          truncated: false,
        };
      }),
      postJson,
    } as unknown as EshuApiClient;

    render(<AdminProvidersPanel client={client} baseUrl="https://eshu.example.test" />);

    const row = (await screen.findByText("org: acme-org")).closest("tr") as HTMLElement;
    expect(within(row).getByText("pc_334b7…a6526")).toBeInTheDocument();
    expect(row.textContent).not.toContain("12/31/1");

    fireEvent.click(within(row).getByRole("button", { name: "Enable" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));

    await waitFor(() =>
      expect(postJson).toHaveBeenCalledWith(
        "/api/v0/auth/admin/provider-configs/pc_334b702b51fd2ec16a002dda36ca6526/enable",
        {},
      ),
    );
    expect(
      await screen.findByText("Provider pc_334b702b51fd2ec16a002dda36ca6526 enabled."),
    ).toBeInTheDocument();
  });

  it("launches Okta OIDC and Okta SAML quick-add templates pre-configured with Okta branding and guidance", async () => {
    const client = {
      getJson: vi.fn(async (path: string) => {
        if (path.includes("idp-group-mappings")) return { group_mappings: [] };
        return { provider_configs: [], truncated: false };
      }),
      postJson: vi.fn(async () => ({})),
    } as unknown as EshuApiClient;

    render(<AdminProvidersPanel client={client} baseUrl="https://eshu.example.test" />);
    await screen.findByText("No identity providers configured.");

    fireEvent.click(screen.getByRole("button", { name: /Okta · OIDC/i }));
    const oidcDialog = await screen.findByRole("dialog", { name: "Add provider" });
    expect((within(oidcDialog).getByLabelText("Brand preset") as HTMLSelectElement).value).toBe(
      "okta",
    );
    expect(
      within(oidcDialog).getByText(/Paste Redirect URI into Okta OIDC App/),
    ).toBeInTheDocument();
    fireEvent.click(within(oidcDialog).getByRole("button", { name: "Close" }));

    fireEvent.click(screen.getByRole("button", { name: /Okta · SAML 2\.0/i }));
    const samlDialog = await screen.findByRole("dialog", { name: "Add provider" });
    expect((within(samlDialog).getByLabelText("Brand preset") as HTMLSelectElement).value).toBe(
      "okta",
    );
    expect(
      within(samlDialog).getByText(/Paste ACS URL & Audience URI into Okta SAML 2\.0 App/),
    ).toBeInTheDocument();
  });
});

describe("ProviderConfigDrawer studio & preview", () => {
  it("updates live Sign-In preview on label edit, shows missing-field hint, and enables directly after passing test without redundant second save", async () => {
    const calls: string[] = [];
    const client = {
      postJson: vi.fn(async (path: string) => {
        calls.push(path);
        if (path.endsWith("/test-connection")) {
          return { provider_config_id: "pc_new", ok: true, detail: "reachable" };
        }
        if (path.endsWith("/enable")) {
          return {
            provider_config_id: "pc_new",
            revision_id: "rev_1",
            status: "active",
            changed: true,
          };
        }
        return {
          provider_config_id: "pc_new",
          revision_id: "rev_1",
          status: "draft",
          changed: true,
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <ProviderConfigDrawer
        client={client}
        baseUrl="https://eshu.example.test"
        initialKind="github"
        initialBrandPreset="github"
        onClose={vi.fn()}
        onSaved={vi.fn()}
      />,
    );

    expect(screen.getByText(/Required to test or save:/)).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Display label"), { target: { value: "Corp GitHub" } });
    const preview = screen.getByLabelText("Live sign-in preview");
    expect(within(preview).getByText("Continue with Corp GitHub")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("GitHub client ID"), { target: { value: "gh-1" } });
    fireEvent.change(screen.getByLabelText("GitHub client secret"), { target: { value: "sec-1" } });
    fireEvent.change(screen.getByLabelText("Allowed organizations"), {
      target: { value: "acme-org" },
    });

    fireEvent.click(screen.getByRole("button", { name: "Run test sign-in" }));
    await screen.findByText(/Test sign-in passed/);

    const writesBeforeSave = calls.filter(
      (p) => !p.endsWith("/test-connection") && !p.endsWith("/enable"),
    ).length;
    expect(writesBeforeSave).toBe(1);

    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(/Saved and enabled/)).toBeInTheDocument();

    const writesAfterSave = calls.filter(
      (p) => !p.endsWith("/test-connection") && !p.endsWith("/enable"),
    ).length;
    expect(writesAfterSave).toBe(1);
    expect(calls.some((p) => p.endsWith("/enable"))).toBe(true);
  });

  it("clears testResult when switching provider kind so Save persists the newly selected kind as draft instead of enabling the prior kind", async () => {
    const calls: string[] = [];
    const client = {
      postJson: vi.fn(async (path: string) => {
        calls.push(path);
        if (path.endsWith("/test-connection")) {
          return { provider_config_id: "pc_switch", ok: true, detail: "reachable" };
        }
        if (path.endsWith("/enable")) {
          throw new Error("enable must not run after switching provider kind");
        }
        return {
          provider_config_id: "pc_switch",
          revision_id: "rev_1",
          status: "draft",
          changed: true,
        };
      }),
    } as unknown as EshuApiClient;

    render(
      <ProviderConfigDrawer
        client={client}
        baseUrl="https://eshu.example.test"
        onClose={vi.fn()}
        onSaved={vi.fn()}
      />,
    );

    // 1. Fill valid OIDC form.
    fireEvent.change(screen.getByLabelText("Issuer"), {
      target: { value: "https://idp.example.test" },
    });
    fireEvent.change(screen.getByLabelText("Client ID"), { target: { value: "oidc-1" } });
    fireEvent.change(screen.getByLabelText("Client secret"), { target: { value: "oidc-sec" } });

    // 2. Switch to GitHub, fill it, and run passing test sign-in.
    fireEvent.click(screen.getByRole("radio", { name: "GitHub" }));
    fireEvent.change(screen.getByLabelText("GitHub client ID"), { target: { value: "gh-1" } });
    fireEvent.change(screen.getByLabelText("GitHub client secret"), {
      target: { value: "gh-sec" },
    });
    fireEvent.change(screen.getByLabelText("Allowed organizations"), {
      target: { value: "acme-org" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Run test sign-in" }));
    await screen.findByText(/Test sign-in passed/);

    // 3. Switch back to OIDC without editing any field.
    fireEvent.click(screen.getByRole("radio", { name: "OIDC" }));
    expect(screen.queryByText(/Test sign-in passed/)).toBeNull();

    // 4. Save must persist OIDC as draft and MUST NOT call /enable.
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(/Saved as draft/)).toBeInTheDocument();
    expect(calls.some((p) => p.endsWith("/enable"))).toBe(false);
    const writeCalls = calls.filter((p) => !p.endsWith("/test-connection"));
    expect(writeCalls.length).toBe(2);
  });
});

describe("SignInPolicyPanel, role datalists, and stylesheet imports", () => {
  it("renders Never updated for zero timestamp and shows SSO only live preview when require_sso is true", async () => {
    const client = {
      getJson: vi.fn(async () => ({
        require_sso: true,
        allow_local_user_creation: false,
        require_mfa_for_all_users: true,
        idle_timeout_seconds: 0,
        absolute_timeout_seconds: 0,
        updated_at: "0001-01-01T00:00:00Z",
      })),
    } as unknown as EshuApiClient;

    render(<SignInPolicyPanel client={client} />);
    expect(await screen.findByText("Never updated")).toBeInTheDocument();
    expect(screen.queryByText(/12\/31\/1/)).toBeNull();
    const preview = screen.getByLabelText("Live sign-in preview");
    expect(within(preview).getByText("SSO only")).toBeInTheDocument();
  });

  it("wires built-in role datalist options into Role assignments and Group mappings", async () => {
    const client = {
      getJson: vi.fn(async () => ({ assignments: [], group_mappings: [], truncated: false })),
    } as unknown as EshuApiClient;

    const { unmount } = render(<AdminAssignmentsPanel client={client} />);
    const roleInput = await screen.findByLabelText("Role ID");
    expect(roleInput).toHaveAttribute("list", "admin-assignment-role-options");
    expect(document.querySelectorAll("#admin-assignment-role-options option").length).toBe(
      BUILTIN_ROLES.length,
    );
    unmount();

    render(<AdminIdPGroupMappingsPanel client={client} />);
    const mapRoleInput = await screen.findByLabelText("Role ID");
    expect(mapRoleInput).toHaveAttribute("list", "admin-mapping-role-options");
    expect(document.querySelectorAll("#admin-mapping-role-options option").length).toBe(
      BUILTIN_ROLES.length,
    );
  });

  it("imports adminIdentityStudio.css directly in every redesigned admin surface", () => {
    for (const file of [
      "AdminIdentityAccessPanel.tsx",
      "AdminProvidersPanel.tsx",
      "ProviderConfigDrawer.tsx",
      "SignInPolicyPanel.tsx",
    ]) {
      expect(readFileSync(resolve(__dirname, file), "utf8")).toMatch(
        /^import\s+["']\.\/adminIdentityStudio\.css["'];/m,
      );
    }
    expect(readFileSync(resolve(__dirname, "ProviderLoginPreview.tsx"), "utf8")).toMatch(
      /^import\s+["']\.\/adminLoginPreview\.css["'];/m,
    );
  });

  it("delegates adminFormat zero-date/ID helpers to studioFormat and keeps provider-cell flex no-wrap CSS", () => {
    const adminFormatSrc = readFileSync(resolve(__dirname, "adminFormat.ts"), "utf8");
    expect(adminFormatSrc).toMatch(/from\s+["']\.\.\/\.\.\/components\/studio\/studioFormat["']/);
    expect(isZeroTimestamp("0001-01-01T00:00:00Z")).toBe(true);
    expect(fmt("0001-01-01T00:00:00Z")).toBe("—");
    expect(fmtRelative("0001-01-01T00:00:00Z")).toBe("—");
    expect(shortId("pc_334b702b51fd2ec16a002dda36ca6526")).toBe("pc_334b7…a6526");
    const css = readFileSync(resolve(__dirname, "adminIdentityStudio.css"), "utf8");
    expect(css).toMatch(
      /\.admin-provider-table\s+\.provider-label-cell\s*\{[^}]*display:\s*flex;[^}]*flex-wrap:\s*nowrap;/,
    );
    expect(css).toMatch(/\.admin-catalog-brand\s*\{[^}]*white-space:\s*nowrap;/);
    expect(css).toMatch(/\.admin-catalog-brand\s+strong\s*\{[^}]*text-overflow:\s*ellipsis;/);
  });
});
