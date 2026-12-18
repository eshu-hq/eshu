// pages/ProfilePage.test.tsx
// Verifies ProfilePage:
//   - renders loading state initially
//   - renders identity / context / sessions / tokens from mocked data
//   - renders unavailable state on error for each section
//   - NEVER renders session_hash, token_hash, csrf, or credential handles
import { render, screen, waitFor, within, fireEvent } from "@testing-library/react";
import { describe, it, expect, vi } from "vitest";

import { ProfilePage } from "./ProfilePage";
import type { EshuApiClient } from "../api/client";

// ---------------------------------------------------------------------------
// Test fixtures
// ---------------------------------------------------------------------------

const NOW = "2026-06-24T10:00:00Z";

const profileFixture = {
  external_provider_config_id: "oidc-config-xyz",
  active_tenant_id: "tenant_a",
  active_workspace_id: "workspace_a",
  role_ids: ["developer"],
  allowed_permission_features: ["ask_search"],
  permission_catalog_enforced: true,
  mfa: { has_active_mfa: true, factor_kind: "totp" },
  memberships: [{ tenant_id: "tenant_a", workspace_id: "workspace_a" }],
};

const sessionsFixture = {
  sessions: [
    {
      issued_at: NOW,
      last_seen_at: NOW,
      idle_expires_at: NOW,
      absolute_expires_at: NOW,
      tenant_id: "tenant_a",
      workspace_id: "workspace_a",
      current: true,
    },
  ],
};

const tokensFixture = {
  tokens: [
    {
      token_id: "tok-001",
      token_class: "personal",
      issued_at: NOW,
      expires_at: NOW,
    },
  ],
};

function makeClient(overrides: {
  profile?: unknown;
  sessions?: unknown;
  tokens?: unknown;
  throwAll?: boolean;
}): EshuApiClient {
  return {
    getJson: async (path: string) => {
      if (overrides.throwAll) throw new Error("HTTP 503");
      if (path === "/api/v0/auth/profile") {
        if (overrides.profile === undefined) return profileFixture;
        throw new Error("forced error");
      }
      if (path === "/api/v0/auth/sessions") {
        if (overrides.sessions === undefined) return sessionsFixture;
        throw new Error("forced error");
      }
      if (path === "/api/v0/auth/local/api-tokens") {
        if (overrides.tokens === undefined) return tokensFixture;
        throw new Error("forced error");
      }
      return {};
    },
  } as unknown as EshuApiClient;
}

function happyClient(): EshuApiClient {
  return makeClient({});
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe("ProfilePage", () => {
  it("shows loading state initially", () => {
    const client = {
      getJson: () => new Promise(() => {}),
    } as unknown as EshuApiClient;
    render(<ProfilePage client={client} />);
    expect(screen.getByText("Loading profile…")).toBeInTheDocument();
  });

  it("renders identity provider from profile", async () => {
    const { container } = render(<ProfilePage client={happyClient()} />);
    await waitFor(() => expect(screen.getByText("oidc-config-xyz")).toBeInTheDocument());
    // The page gates wait for the loading marker to leave with the data.
    expect(container.querySelector("[data-page-loading]")).toBeNull();
  });

  it("renders 'Local' when external_provider_config_id is absent", async () => {
    const client = {
      getJson: async (path: string) => {
        if (path === "/api/v0/auth/profile")
          return {
            active_tenant_id: "t",
            active_workspace_id: "w",
            permission_catalog_enforced: false,
            mfa: { has_active_mfa: false },
            memberships: [],
          };
        if (path === "/api/v0/auth/sessions") return { sessions: [] };
        return { tokens: [] };
      },
    } as unknown as EshuApiClient;
    render(<ProfilePage client={client} />);
    await waitFor(() => expect(screen.getByText("Local")).toBeInTheDocument());
  });

  it("renders active tenant and workspace", async () => {
    const { container } = render(<ProfilePage client={happyClient()} />);
    // tenant_a/workspace_a legitimately appear in the active-context list AND in
    // the memberships/sessions tables, so scope the assertion to the active
    // context definition list to avoid ambiguous multi-match.
    await waitFor(() =>
      expect(container.querySelector('[aria-label="Active context details"]')).not.toBeNull(),
    );
    const activeContext = container.querySelector(
      '[aria-label="Active context details"]',
    ) as HTMLElement;
    expect(within(activeContext).getByText("tenant_a")).toBeInTheDocument();
    expect(within(activeContext).getByText("workspace_a")).toBeInTheDocument();
  });

  it("renders sessions table with current marker", async () => {
    render(<ProfilePage client={happyClient()} />);
    await waitFor(() =>
      expect(screen.getByRole("table", { name: "Browser sessions" })).toBeInTheDocument(),
    );
    expect(screen.getByText("current")).toBeInTheDocument();
  });

  it("renders tokens table with a Label column showing the real display_label (#3708)", async () => {
    const client = {
      getJson: async (path: string) => {
        if (path === "/api/v0/auth/profile") return profileFixture;
        if (path === "/api/v0/auth/sessions") return sessionsFixture;
        return {
          tokens: [
            {
              token_id: "tok-001",
              token_class: "personal",
              display_label: "owner laptop",
              issued_at: NOW,
              expires_at: NOW,
            },
          ],
        };
      },
    } as unknown as EshuApiClient;
    render(<ProfilePage client={client} />);
    const table = await screen.findByRole("table", { name: "API tokens" });
    expect(within(table).getByText("tok-001")).toBeInTheDocument();
    expect(within(table).getByRole("columnheader", { name: "Label" })).toBeInTheDocument();
    expect(within(table).getByText("owner laptop")).toBeInTheDocument();
  });

  it("renders a dash in the Label column when a token has no display_label", async () => {
    render(<ProfilePage client={happyClient()} />);
    const table = await screen.findByRole("table", { name: "API tokens" });
    // tokensFixture's tok-001 carries no display_label.
    const row = within(table).getByText("tok-001").closest("tr") as HTMLElement;
    expect(within(row).getByText("—")).toBeInTheDocument();
  });

  it("labels an expired (not revoked) token 'expired', not 'active'", async () => {
    const client = {
      getJson: async (path: string) => {
        if (path === "/api/v0/auth/profile") return profileFixture;
        if (path === "/api/v0/auth/sessions") return { sessions: [] };
        return {
          tokens: [
            {
              token_id: "tok-expired",
              token_class: "personal",
              issued_at: "2020-01-01T00:00:00Z",
              expires_at: "2020-02-01T00:00:00Z",
            },
          ],
        };
      },
    } as unknown as EshuApiClient;
    render(<ProfilePage client={client} />);
    const table = await screen.findByRole("table", { name: "API tokens" });
    expect(within(table).getByText("expired")).toBeInTheDocument();
    expect(within(table).queryByText("active")).not.toBeInTheDocument();
  });

  it("renders unavailable state for all sections when all endpoints fail", async () => {
    const client = makeClient({ throwAll: true });
    render(<ProfilePage client={client} />);
    await waitFor(() =>
      expect(screen.getAllByText(/unavailable from this source/).length).toBeGreaterThan(0),
    );
  });

  it("renders sessions unavailable when sessions endpoint fails", async () => {
    const client = makeClient({ sessions: "throw" });
    render(<ProfilePage client={client} />);
    await waitFor(() =>
      expect(screen.getByText("Sessions unavailable from this source.")).toBeInTheDocument(),
    );
  });

  it("renders tokens unavailable when tokens endpoint fails", async () => {
    const client = makeClient({ tokens: "throw" });
    render(<ProfilePage client={client} />);
    await waitFor(() =>
      expect(screen.getByText("Tokens unavailable from this source.")).toBeInTheDocument(),
    );
  });

  it("never renders session_hash, token_hash, csrf, or credential handles", async () => {
    render(<ProfilePage client={happyClient()} />);
    await waitFor(() => expect(screen.queryByText("Loading profile…")).not.toBeInTheDocument());
    const body = document.body.innerHTML;
    const forbidden = [
      "session_hash",
      "csrf_token",
      "csrf_token_hash",
      "token_hash",
      "credential_handle",
      "password_hash",
      "recovery_code_hash",
      "mfa_hash",
    ];
    for (const f of forbidden) {
      expect(body).not.toContain(f);
    }
  });

  it("renders MFA enabled badge when mfa.has_active_mfa is true", async () => {
    render(<ProfilePage client={happyClient()} />);
    await waitFor(() => expect(screen.getByText("enabled")).toBeInTheDocument());
  });

  it("renders effective permissions (roles + granted families) when the catalog is enforced (#4969)", async () => {
    render(<ProfilePage client={happyClient()} />);
    await waitFor(() =>
      expect(screen.getByRole("heading", { name: "Effective permissions" })).toBeInTheDocument(),
    );
    const section = screen
      .getByRole("heading", { name: "Effective permissions" })
      .closest("section") as HTMLElement;
    // profileFixture: role_ids ["developer"], allowed_permission_features ["ask_search"].
    expect(within(section).getByText("developer")).toBeInTheDocument();
    expect(within(section).getByText("ask_search")).toBeInTheDocument();
  });

  it("shows the not-enforced note in effective permissions when the catalog is off (#4969)", async () => {
    const client = {
      getJson: async (path: string) => {
        if (path === "/api/v0/auth/profile")
          return {
            role_ids: ["developer"],
            allowed_permission_features: [],
            permission_catalog_enforced: false,
            mfa: { has_active_mfa: false },
            memberships: [],
          };
        if (path === "/api/v0/auth/sessions") return { sessions: [] };
        return { tokens: [] };
      },
    } as unknown as EshuApiClient;
    render(<ProfilePage client={client} />);
    await waitFor(() =>
      expect(screen.getByRole("heading", { name: "Effective permissions" })).toBeInTheDocument(),
    );
    expect(screen.getByText(/Catalog not enforced/)).toBeInTheDocument();
  });

  it("renders MFA none badge when mfa.has_active_mfa is false", async () => {
    const client = {
      getJson: async (path: string) => {
        if (path === "/api/v0/auth/profile")
          return {
            permission_catalog_enforced: false,
            mfa: { has_active_mfa: false },
            memberships: [],
          };
        if (path === "/api/v0/auth/sessions") return { sessions: [] };
        return { tokens: [] };
      },
    } as unknown as EshuApiClient;
    render(<ProfilePage client={client} />);
    await waitFor(() => expect(screen.getByText("none")).toBeInTheDocument());
  });

  it("never renders stale sessions or profile rows from a previous client after a client swap", async () => {
    const clientA = {
      getJson: async (path: string) => {
        if (path === "/api/v0/auth/profile") return profileFixture;
        if (path === "/api/v0/auth/sessions") {
          return {
            sessions: [
              {
                issued_at: "2026-06-24T10:00:00Z",
                last_seen_at: "2026-06-24T10:05:00Z",
                idle_expires_at: "2026-06-24T11:00:00Z",
                absolute_expires_at: "2026-06-25T10:00:00Z",
                workspace_id: "ws-source-a-only",
                current: true,
              },
            ],
          };
        }
        return tokensFixture;
      },
    } as unknown as EshuApiClient;

    const pending = new Promise<never>(() => {});
    const clientB = {
      getJson: async (path: string) => {
        if (path === "/api/v0/auth/sessions") return pending;
        if (path === "/api/v0/auth/profile") {
          return {
            external_provider_config_id: "idp-source-b",
            active_tenant_id: "ten-b",
            active_workspace_id: "ws-b",
            role_ids: ["viewer"],
            permission_catalog_enforced: false,
            mfa: { has_active_mfa: false },
            memberships: [],
          };
        }
        return { tokens: [] };
      },
    } as unknown as EshuApiClient;

    const { rerender } = render(<ProfilePage client={clientA} />);
    expect(await screen.findByText("ws-source-a-only")).toBeInTheDocument();

    rerender(<ProfilePage client={clientB} />);
    expect(screen.queryByText("ws-source-a-only")).not.toBeInTheDocument();
    expect(await screen.findByText("Loading profile…")).toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// TOTP (authenticator app) enrollment (issue #4986)
// ---------------------------------------------------------------------------

describe("ProfilePage TOTP enrollment", () => {
  function totpClient(overrides: { begin?: unknown; confirmError?: Error }): EshuApiClient {
    return {
      getJson: async (path: string) => {
        if (path === "/api/v0/auth/profile") return profileFixture;
        if (path === "/api/v0/auth/sessions") return sessionsFixture;
        return tokensFixture;
      },
      postJson: async () =>
        overrides.begin ?? {
          factor_id: "factor-totp-1",
          otpauth_uri: "otpauth://totp/Eshu:account?secret=JBSWY3DPEHPK3PXP",
          secret: "JBSWY3DPEHPK3PXP",
          issuer: "Eshu",
          digits: 6,
          period_seconds: 30,
        },
      postNoContent: async () => {
        if (overrides.confirmError) throw overrides.confirmError;
      },
    } as unknown as EshuApiClient;
  }

  it("starts enrollment and shows the provisioning URI and manual key", async () => {
    const client = totpClient({});
    render(<ProfilePage client={client} />);
    const startButton = await screen.findByRole("button", { name: "Set up authenticator app" });
    fireEvent.click(startButton);
    await waitFor(() =>
      expect(screen.getByLabelText("Provisioning URI")).toHaveValue(
        "otpauth://totp/Eshu:account?secret=JBSWY3DPEHPK3PXP",
      ),
    );
    expect(screen.getByLabelText("Manual entry key")).toHaveValue("JBSWY3DPEHPK3PXP");
  });

  it("activates on a valid code and shows the success message", async () => {
    const client = totpClient({});
    render(<ProfilePage client={client} />);
    const startButton = await screen.findByRole("button", { name: "Set up authenticator app" });
    fireEvent.click(startButton);
    const codeInput = await screen.findByLabelText("Enter the 6-digit code from your app");
    fireEvent.change(codeInput, { target: { value: "123456" } });
    const activateButton = await screen.findByRole("button", { name: "Activate" });
    fireEvent.click(activateButton);
    await waitFor(() => expect(screen.getByText("Authenticator app enabled.")).toBeInTheDocument());
  });

  it("shows a retry message on an invalid code without leaving the enrollment flow", async () => {
    const { EshuApiHttpError } = await import("../api/client");
    const client = totpClient({ confirmError: new EshuApiHttpError(400) });
    render(<ProfilePage client={client} />);
    const startButton = await screen.findByRole("button", { name: "Set up authenticator app" });
    fireEvent.click(startButton);
    const codeInput = await screen.findByLabelText("Enter the 6-digit code from your app");
    fireEvent.change(codeInput, { target: { value: "000000" } });
    const activateButton = await screen.findByRole("button", { name: "Activate" });
    fireEvent.click(activateButton);
    await waitFor(() => expect(screen.getByText(/did not match/)).toBeInTheDocument());
    expect(screen.getByLabelText("Provisioning URI")).toBeInTheDocument();
  });

  // issue #5072: the confirming phase must render a scannable QR of the
  // otpauth:// URI ABOVE the existing text fallback, without removing or
  // altering that fallback (a11y: text alternative + non-visual fallback
  // both reachable — screen reader users and users without a camera still
  // have the URI/key inputs).
  it("renders a scannable QR alongside the provisioning URI and manual key fallbacks (#5072)", async () => {
    const client = totpClient({});
    render(<ProfilePage client={client} />);
    const startButton = await screen.findByRole("button", { name: "Set up authenticator app" });
    fireEvent.click(startButton);

    const qr = await screen.findByRole("img", { name: /QR code/i });
    expect(qr.tagName.toLowerCase()).toBe("svg");
    const path = qr.querySelector("path");
    expect(path).not.toBeNull();
    expect(path?.getAttribute("d")?.length).toBeGreaterThan(0);

    expect(screen.getByLabelText("Provisioning URI")).toHaveValue(
      "otpauth://totp/Eshu:account?secret=JBSWY3DPEHPK3PXP",
    );
    expect(screen.getByLabelText("Manual entry key")).toHaveValue("JBSWY3DPEHPK3PXP");
  });

  // issue #5072: if the otpauth URI cannot be encoded as a QR (too large for
  // a version-40 symbol at ECC-M — unreachable for a normal URI, but a
  // pathological account label could overflow), the panel must degrade to
  // the text URI + manual key fallback instead of crashing. Proves the QR
  // render is a graceful enhancement, never a hard dependency.
  it("falls back to the URI and manual key when the QR cannot be encoded (#5072)", async () => {
    const oversizedUri = `otpauth://totp/Eshu:account?secret=${"A".repeat(4000)}`;
    const client = totpClient({
      begin: {
        factor_id: "factor-totp-1",
        otpauth_uri: oversizedUri,
        secret: "JBSWY3DPEHPK3PXP",
        issuer: "Eshu",
        digits: 6,
        period_seconds: 30,
      },
    });
    render(<ProfilePage client={client} />);
    const startButton = await screen.findByRole("button", { name: "Set up authenticator app" });
    fireEvent.click(startButton);

    await waitFor(() =>
      expect(screen.getByLabelText("Provisioning URI")).toHaveValue(oversizedUri),
    );
    expect(screen.getByLabelText("Manual entry key")).toHaveValue("JBSWY3DPEHPK3PXP");
    expect(screen.queryByRole("img", { name: /QR code/i })).toBeNull();
  });

  it("hides Change password for SSO accounts and shows it for local accounts", async () => {
    const { unmount } = render(<ProfilePage client={happyClient()} />);
    await waitFor(() => expect(screen.getByText("oidc-config-xyz")).toBeInTheDocument());
    expect(screen.queryByRole("button", { name: "Change password" })).toBeNull();
    unmount();

    const localClient = {
      getJson: async (path: string) => {
        if (path === "/api/v0/auth/profile") {
          return {
            active_tenant_id: "t",
            active_workspace_id: "w",
            permission_catalog_enforced: false,
            mfa: { has_active_mfa: true, factor_kind: "recovery_code" },
            memberships: [],
          };
        }
        if (path === "/api/v0/auth/sessions") return sessionsFixture;
        return { tokens: [] };
      },
    } as unknown as EshuApiClient;
    render(<ProfilePage client={localClient} />);
    expect(await screen.findByRole("button", { name: "Change password" })).toBeInTheDocument();
  });

  it("rotates a local user's password via POST /api/v0/auth/local/password/rotate with MFA", async () => {
    const postJson = vi.fn(async () => ({
      auth: { mode: "browser_session", all_scopes: true },
    }));
    const getJson = vi.fn(async (path: string) => {
      if (path === "/api/v0/auth/profile") {
        return {
          active_tenant_id: "t",
          active_workspace_id: "w",
          permission_catalog_enforced: false,
          mfa: { has_active_mfa: true, factor_kind: "totp" },
          memberships: [],
        };
      }
      if (path === "/api/v0/auth/sessions") return sessionsFixture;
      return { tokens: [] };
    });
    const client = { getJson, postJson } as unknown as EshuApiClient;
    render(<ProfilePage client={client} />);

    fireEvent.click(await screen.findByRole("button", { name: "Change password" }));
    const form = screen.getByRole("form", { name: "Change password" });

    // Validation catches short password before POSTing.
    fireEvent.change(within(form).getByLabelText(/Username/i), { target: { value: "admin" } });
    fireEvent.change(within(form).getByLabelText("Current password"), {
      target: { value: "bootstrap-pass" },
    });
    fireEvent.change(within(form).getByLabelText("New password"), { target: { value: "short" } });
    fireEvent.change(within(form).getByLabelText("Confirm new password"), {
      target: { value: "short" },
    });
    fireEvent.click(within(form).getByRole("button", { name: "Update password" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/at least 12 characters/i);
    expect(postJson).not.toHaveBeenCalled();

    // Valid inputs + 6-digit TOTP code -> posts to /api/v0/auth/local/password/rotate.
    fireEvent.change(within(form).getByLabelText("New password"), {
      target: { value: "permanent-admin-pass-2026!" },
    });
    fireEvent.change(within(form).getByLabelText("Confirm new password"), {
      target: { value: "permanent-admin-pass-2026!" },
    });
    fireEvent.change(within(form).getByLabelText(/Authenticator code or recovery code/i), {
      target: { value: "123456" },
    });
    fireEvent.click(within(form).getByRole("button", { name: "Update password" }));

    await waitFor(() =>
      expect(postJson).toHaveBeenCalledWith("/api/v0/auth/local/password/rotate", {
        login_id: "admin",
        current_password: "bootstrap-pass",
        new_password: "permanent-admin-pass-2026!",
        totp_code: "123456",
      }),
    );
    expect(await screen.findByRole("status")).toHaveTextContent(/Password updated/i);
    // Submitted password must never appear in the rendered DOM.
    expect(document.body.textContent).not.toContain("permanent-admin-pass-2026!");
    expect(screen.queryByRole("form", { name: "Change password" })).toBeNull();
  });

  it("reveals the MFA field when rotate returns mfa_required", async () => {
    const postJson = vi.fn(async () => ({ status: "mfa_required" }));
    const getJson = vi.fn(async (path: string) => {
      if (path === "/api/v0/auth/profile") {
        return {
          active_tenant_id: "t",
          active_workspace_id: "w",
          permission_catalog_enforced: false,
          mfa: { has_active_mfa: false },
          memberships: [],
        };
      }
      if (path === "/api/v0/auth/sessions") return sessionsFixture;
      return { tokens: [] };
    });
    const client = { getJson, postJson } as unknown as EshuApiClient;
    render(<ProfilePage client={client} />);

    fireEvent.click(await screen.findByRole("button", { name: "Change password" }));
    const form = screen.getByRole("form", { name: "Change password" });
    expect(within(form).queryByLabelText(/Authenticator code or recovery code/i)).toBeNull();

    fireEvent.change(within(form).getByLabelText(/Username/i), { target: { value: "admin" } });
    fireEvent.change(within(form).getByLabelText("Current password"), {
      target: { value: "old-pass" },
    });
    fireEvent.change(within(form).getByLabelText("New password"), {
      target: { value: "permanent-admin-pass-2026!" },
    });
    fireEvent.change(within(form).getByLabelText("Confirm new password"), {
      target: { value: "permanent-admin-pass-2026!" },
    });
    fireEvent.click(within(form).getByRole("button", { name: "Update password" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/authenticator app code/i);
    expect(within(form).getByLabelText(/Authenticator code or recovery code/i)).toBeInTheDocument();
  });
});
