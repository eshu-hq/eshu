// pages/admin/AdminPanels.test.tsx
// Per-panel tests for the admin console (issue #3703). Each panel:
//   - renders rows from mocked loader data
//   - renders "unavailable" on a load error (never fabricated rows)
//   - drives mutations to the right endpoint and refetches the affected list
//   - never renders a secret/hash/invite-code/external-group name
import { render, screen, waitFor, within, fireEvent } from "@testing-library/react";
import { describe, it, expect, vi, afterEach } from "vitest";

import { AdminAssignmentsPanel } from "./AdminAssignmentsPanel";
import { AdminAuditPanel } from "./AdminAuditPanel";
import { AdminIdPGroupMappingsPanel } from "./AdminIdPGroupMappingsPanel";
import { AdminInvitationsPanel } from "./AdminInvitationsPanel";
import { AdminRolesPanel } from "./AdminRolesPanel";
import { AdminTokensPanel } from "./AdminTokensPanel";
import type { EshuApiClient } from "../../api/client";
import { EshuApiHttpError } from "../../api/client";

const NOW = "2026-06-24T10:00:00Z";

// No native confirm() stub: every panel here gates mutations through the
// in-app useConfirm dialog, which the tests drive by role.
afterEach(() => {
  vi.restoreAllMocks();
});

// ---------------------------------------------------------------------------
// Stale-client / unmount guard — load resolved after client swap must not commit
// ---------------------------------------------------------------------------

describe("stale-load guard", () => {
  it("AdminInvitationsPanel: load resolved after client change does not commit stale rows", async () => {
    // First client resolves slowly; second client resolves immediately with different data.
    let resolveFirst!: (v: unknown) => void;
    const slowGetJson = vi.fn(
      () =>
        new Promise((res) => {
          resolveFirst = res;
        }),
    );
    const fastGetJson = vi.fn(async () => ({
      invitations: [{ invite_id: "inv-new", role_id: "admin", status: "pending" }],
    }));

    const client1 = { getJson: slowGetJson } as unknown as EshuApiClient;
    const client2 = { getJson: fastGetJson } as unknown as EshuApiClient;

    const { rerender } = render(<AdminInvitationsPanel client={client1} />);
    // Swap to client2 before client1 resolves.
    rerender(<AdminInvitationsPanel client={client2} />);
    // Let client2 settle.
    expect(await screen.findByText("inv-new")).toBeInTheDocument();

    // Now resolve the stale client1 load with old data.
    resolveFirst({ invitations: [{ invite_id: "inv-old", role_id: "viewer", status: "pending" }] });

    // Stale data must never appear.
    await waitFor(() => expect(screen.queryByText("inv-old")).not.toBeInTheDocument());
    expect(screen.getByText("inv-new")).toBeInTheDocument();
  });

  it("AdminTokensPanel: load resolved after unmount does not commit rows", async () => {
    let resolveLoad!: (v: unknown) => void;
    const slowGetJson = vi.fn(
      () =>
        new Promise((res) => {
          resolveLoad = res;
        }),
    );
    const client = { getJson: slowGetJson } as unknown as EshuApiClient;
    const { unmount } = render(<AdminTokensPanel client={client} />);
    unmount();
    // Resolve after unmount — must not throw or commit state.
    resolveLoad({
      tokens: [{ token_id: "t-stale", token_class: "personal", status: "active", issued_at: NOW }],
    });
    // No assertion needed beyond not throwing; but also confirm no stale DOM.
    expect(document.body.innerHTML).not.toContain("t-stale");
  });

  it("AdminAssignmentsPanel: load resolved after client change does not commit stale rows", async () => {
    let resolveFirst!: (v: unknown) => void;
    const slowGetJson = vi.fn(
      () =>
        new Promise((res) => {
          resolveFirst = res;
        }),
    );
    const fastGetJson = vi.fn(async () => ({
      role_assignments: [{ user_id: "u-new", role_id: "admin", status: "active" }],
    }));

    const client1 = { getJson: slowGetJson } as unknown as EshuApiClient;
    const client2 = { getJson: fastGetJson } as unknown as EshuApiClient;

    const { rerender } = render(<AdminAssignmentsPanel client={client1} />);
    rerender(<AdminAssignmentsPanel client={client2} />);
    expect(await screen.findByText("u-new")).toBeInTheDocument();

    resolveFirst({ role_assignments: [{ user_id: "u-old", role_id: "viewer", status: "active" }] });
    await waitFor(() => expect(screen.queryByText("u-old")).not.toBeInTheDocument());
    expect(screen.getByText("u-new")).toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// Invitations
// ---------------------------------------------------------------------------

describe("AdminInvitationsPanel", () => {
  it("renders invitations from mocked data", async () => {
    const client = {
      getJson: async () => ({
        invitations: [
          { invite_id: "inv-1", role_id: "developer", status: "pending", expires_at: NOW },
        ],
      }),
    } as unknown as EshuApiClient;
    render(<AdminInvitationsPanel client={client} />);
    expect(await screen.findByText("inv-1")).toBeInTheDocument();
    expect(screen.getByText("developer")).toBeInTheDocument();
  });

  it("renders unavailable on load error", async () => {
    const client = {
      getJson: async () => {
        throw new Error("503");
      },
    } as unknown as EshuApiClient;
    render(<AdminInvitationsPanel client={client} />);
    expect(
      await screen.findByText("Invitations unavailable from this source."),
    ).toBeInTheDocument();
  });

  it("revoke posts to the revoke endpoint and refetches", async () => {
    const postJson = vi.fn(async () => ({ invite_id: "inv-1", status: "revoked", revoked: true }));
    let call = 0;
    const getJson = vi.fn(async () => {
      call += 1;
      return {
        invitations:
          call === 1
            ? [{ invite_id: "inv-1", role_id: "developer", status: "pending" }]
            : [{ invite_id: "inv-1", role_id: "developer", status: "revoked" }],
      };
    });
    const client = { getJson, postJson } as unknown as EshuApiClient;
    render(<AdminInvitationsPanel client={client} />);
    const btn = await screen.findByRole("button", { name: "Revoke" });
    fireEvent.click(btn);
    // The in-app confirmation dialog gates the mutation; accept it to proceed.
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));
    await waitFor(() =>
      expect(postJson).toHaveBeenCalledWith("/api/v0/auth/local/invitations/inv-1/revoke", {}),
    );
    // refetch ran (getJson called twice: initial + after mutation).
    await waitFor(() => expect(getJson).toHaveBeenCalledTimes(2));
    expect(await screen.findByText("Invitation inv-1 revoked.")).toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// Role assignments
// ---------------------------------------------------------------------------

describe("AdminAssignmentsPanel", () => {
  it("renders assignments and grants via the form to the right endpoint", async () => {
    const postJson = vi.fn(async () => ({ status: "active", changed: true }));
    const getJson = vi.fn(async () => ({
      role_assignments: [{ user_id: "u-1", role_id: "viewer", status: "active" }],
    }));
    const client = { getJson, postJson } as unknown as EshuApiClient;
    render(<AdminAssignmentsPanel client={client} />);
    expect(await screen.findByText("u-1")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("User ID"), { target: { value: "u-2" } });
    fireEvent.change(screen.getByLabelText("Role ID"), { target: { value: "admin" } });
    fireEvent.click(screen.getByRole("button", { name: "Grant" }));
    // The in-app confirmation dialog gates the mutation; accept it to proceed.
    const grantDialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(grantDialog).getByRole("button", { name: "Confirm" }));
    await waitFor(() =>
      expect(postJson).toHaveBeenCalledWith("/api/v0/auth/admin/role-assignments", {
        user_id: "u-2",
        role_id: "admin",
      }),
    );
    await waitFor(() => expect(getJson).toHaveBeenCalledTimes(2));
  });

  it("revoke posts to role-assignments/revoke", async () => {
    const postJson = vi.fn(async () => ({ status: "revoked", changed: true }));
    const getJson = vi.fn(async () => ({
      role_assignments: [{ user_id: "u-1", role_id: "viewer", status: "active" }],
    }));
    const client = { getJson, postJson } as unknown as EshuApiClient;
    render(<AdminAssignmentsPanel client={client} />);
    const btn = await screen.findByRole("button", { name: "Revoke" });
    fireEvent.click(btn);
    // The in-app confirmation dialog gates the mutation; accept it to proceed.
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));
    await waitFor(() =>
      expect(postJson).toHaveBeenCalledWith("/api/v0/auth/admin/role-assignments/revoke", {
        user_id: "u-1",
        role_id: "viewer",
      }),
    );
  });

  it("renders unavailable on load error", async () => {
    const client = {
      getJson: async () => {
        throw new Error("503");
      },
    } as unknown as EshuApiClient;
    render(<AdminAssignmentsPanel client={client} />);
    expect(
      await screen.findByText("Role assignments unavailable from this source."),
    ).toBeInTheDocument();
  });

  it("labels bootstrap owner rows as Bootstrap admin and resets password via admin endpoint", async () => {
    const postNoContent = vi.fn(async () => undefined);
    const getJson = vi.fn(async () => ({
      role_assignments: [
        {
          user_id: "id_77e0bce5d5b22bbd0ab717d18b0e01ae",
          role_id: "owner",
          assignment_source: "bootstrap",
          status: "active",
          effective_at: NOW,
        },
      ],
    }));
    const client = { getJson, postNoContent } as unknown as EshuApiClient;
    render(<AdminAssignmentsPanel client={client} />);

    expect(await screen.findByText("Bootstrap admin")).toBeInTheDocument();
    expect(screen.getByText("id_77e0bce5d5b22bbd0ab717d18b0e01ae")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Reset password" }));
    const resetForm = screen.getByRole("form", { name: "Reset user password" });

    // Validation catches short passwords and mismatched confirmations before POSTing.
    fireEvent.change(within(resetForm).getByLabelText("New password"), {
      target: { value: "short" },
    });
    fireEvent.change(within(resetForm).getByLabelText("Confirm new password"), {
      target: { value: "short" },
    });
    fireEvent.click(within(resetForm).getByRole("button", { name: "Save password" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/at least 12 characters/i);
    expect(postNoContent).not.toHaveBeenCalled();

    fireEvent.change(within(resetForm).getByLabelText("New password"), {
      target: { value: "rotated-admin-pass-2026!" },
    });
    fireEvent.change(within(resetForm).getByLabelText("Confirm new password"), {
      target: { value: "different-pass-2026!" },
    });
    fireEvent.click(within(resetForm).getByRole("button", { name: "Save password" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/do not match/i);
    expect(postNoContent).not.toHaveBeenCalled();

    // Valid matching password -> confirm dialog -> POST /api/v0/auth/local/users/{id}/password.
    fireEvent.change(within(resetForm).getByLabelText("Confirm new password"), {
      target: { value: "rotated-admin-pass-2026!" },
    });
    fireEvent.click(within(resetForm).getByRole("button", { name: "Save password" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(dialog).toHaveTextContent("Bootstrap admin");
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));

    await waitFor(() =>
      expect(postNoContent).toHaveBeenCalledWith(
        "/api/v0/auth/local/users/id_77e0bce5d5b22bbd0ab717d18b0e01ae/password",
        { password: "rotated-admin-pass-2026!" },
      ),
    );
    expect(await screen.findByRole("status")).toHaveTextContent(
      /Password updated for Bootstrap admin/,
    );
    // Submitted password must never appear in rendered DOM after completion.
    expect(document.body.textContent).not.toContain("rotated-admin-pass-2026!");
    expect(screen.queryByRole("form", { name: "Reset user password" })).toBeNull();
  });

  it("surfaces 403 permission error on admin password reset and disables actions on revoked rows", async () => {
    const postNoContent = vi.fn(async () => {
      throw new EshuApiHttpError(403);
    });
    const getJson = vi.fn(async () => ({
      role_assignments: [
        {
          user_id: "id_active",
          role_id: "owner",
          assignment_source: "bootstrap",
          status: "active",
        },
        { user_id: "id_revoked", role_id: "developer", status: "revoked" },
      ],
    }));
    const client = { getJson, postNoContent } as unknown as EshuApiClient;
    render(<AdminAssignmentsPanel client={client} />);

    const resetButtons = await screen.findAllByRole("button", { name: "Reset password" });
    expect(resetButtons[0]).toBeEnabled();
    expect(resetButtons[1]).toBeDisabled();

    fireEvent.click(resetButtons[0]);
    const resetForm = screen.getByRole("form", { name: "Reset user password" });
    fireEvent.change(within(resetForm).getByLabelText("New password"), {
      target: { value: "valid-admin-pass-2026!" },
    });
    fireEvent.change(within(resetForm).getByLabelText("Confirm new password"), {
      target: { value: "valid-admin-pass-2026!" },
    });
    fireEvent.click(within(resetForm).getByRole("button", { name: "Save password" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/identity admin permissions/i);
  });
});

// ---------------------------------------------------------------------------
// Roles & grants (read-only)
// ---------------------------------------------------------------------------

describe("AdminRolesPanel", () => {
  it("renders roles and grants but no secret hashes", async () => {
    const client = {
      getJson: async () => ({
        roles: [
          {
            role_id: "admin",
            status: "active",
            built_in: true,
            grants: [
              { action: "read", feature: "ask_search", data_class: "public", scope_class: "all" },
            ],
          },
        ],
      }),
    } as unknown as EshuApiClient;
    render(<AdminRolesPanel client={client} />);
    expect(await screen.findByText("admin")).toBeInTheDocument();
    expect(screen.getByText("built-in")).toBeInTheDocument();
    expect(document.body.innerHTML).not.toContain("role_key_hash");
    expect(document.body.innerHTML).not.toContain("policy_revision_hash");
  });

  it("renders unavailable on load error", async () => {
    const client = {
      getJson: async () => {
        throw new Error("503");
      },
    } as unknown as EshuApiClient;
    render(<AdminRolesPanel client={client} />);
    expect(await screen.findByText("Roles unavailable from this source.")).toBeInTheDocument();
  });
});

// ---------------------------------------------------------------------------
// IdP providers — see AdminProvidersPanel.test.tsx (#4967, full CRUD panel
// against the #4966 provider-configs API).
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// IdP group mappings
// ---------------------------------------------------------------------------

describe("AdminIdPGroupMappingsPanel", () => {
  it("renders mapping_ref but never the external group name", async () => {
    const client = {
      getJson: async () => ({
        group_mappings: [
          {
            mapping_ref: "m-ref-1",
            provider_config_id: "p-1",
            role_id: "viewer",
            status: "active",
          },
        ],
      }),
    } as unknown as EshuApiClient;
    render(<AdminIdPGroupMappingsPanel client={client} />);
    expect(await screen.findByText("m-ref-1")).toBeInTheDocument();
    const body = document.body.innerHTML;
    for (const f of ["external_group", "external_group_hash", "group_name"]) {
      expect(body).not.toContain(f);
    }
  });

  it("create posts to the mappings endpoint and clears the external group input", async () => {
    const postJson = vi.fn(async () => ({ mapping_ref: "m-2", status: "active", created: true }));
    const getJson = vi.fn(async () => ({ group_mappings: [] }));
    const client = { getJson, postJson } as unknown as EshuApiClient;
    render(<AdminIdPGroupMappingsPanel client={client} />);
    await screen.findByText("No group mappings found.");

    fireEvent.change(screen.getByLabelText("Provider config ID"), { target: { value: "p-1" } });
    const groupInput = screen.getByLabelText("External group") as HTMLInputElement;
    fireEvent.change(groupInput, { target: { value: "engineers" } });
    fireEvent.change(screen.getByLabelText("Role ID"), { target: { value: "developer" } });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));

    // The in-app confirmation dialog (not native window.confirm) gates the
    // mutation; accept it to proceed.
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));

    await waitFor(() =>
      expect(postJson).toHaveBeenCalledWith("/api/v0/auth/admin/idp-group-mappings", {
        provider_config_id: "p-1",
        external_group: "engineers",
        role_id: "developer",
      }),
    );
    await waitFor(() => expect(getJson).toHaveBeenCalledTimes(2));
    // The raw external group input is cleared after submit (never retained).
    await waitFor(() => expect(groupInput.value).toBe(""));
  });

  it("delete calls DELETE with the mapping_ref and refetches", async () => {
    const del = vi.fn(async () => undefined);
    const getJson = vi.fn(async () => ({
      group_mappings: [
        { mapping_ref: "m-ref-1", provider_config_id: "p-1", role_id: "v", status: "active" },
      ],
    }));
    const client = { getJson, delete: del } as unknown as EshuApiClient;
    render(<AdminIdPGroupMappingsPanel client={client} />);
    const btn = await screen.findByRole("button", { name: "Delete" });
    fireEvent.click(btn);
    // Accept the destructive-styled in-app confirmation (its confirm button is
    // labelled "Delete"; scope to the dialog to avoid the row button).
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
    await waitFor(() =>
      expect(del).toHaveBeenCalledWith("/api/v0/auth/admin/idp-group-mappings/m-ref-1"),
    );
    await waitFor(() => expect(getJson).toHaveBeenCalledTimes(2));
  });
});

// ---------------------------------------------------------------------------
// API tokens
// ---------------------------------------------------------------------------

describe("AdminTokensPanel", () => {
  it("renders tokens without token hashes", async () => {
    const client = {
      getJson: async () => ({
        tokens: [
          {
            token_id: "t-1",
            token_class: "personal",
            user_id: "u-1",
            status: "active",
            issued_at: NOW,
          },
        ],
      }),
    } as unknown as EshuApiClient;
    render(<AdminTokensPanel client={client} />);
    expect(await screen.findByText("t-1")).toBeInTheDocument();
    const body = document.body.innerHTML;
    for (const f of ["token_hash", "display_label_hash", "label_hash"]) {
      expect(body).not.toContain(f);
    }
  });

  it("revoke posts (no content) to the token revoke endpoint and refetches", async () => {
    const postNoContent = vi.fn(async () => undefined);
    let call = 0;
    const getJson = vi.fn(async () => {
      call += 1;
      return {
        tokens: [
          {
            token_id: "t-1",
            token_class: "personal",
            status: call === 1 ? "active" : "revoked",
            issued_at: NOW,
            ...(call === 1 ? {} : { revoked_at: NOW }),
          },
        ],
      };
    });
    const client = { getJson, postNoContent } as unknown as EshuApiClient;
    render(<AdminTokensPanel client={client} />);
    const btn = await screen.findByRole("button", { name: "Revoke" });
    fireEvent.click(btn);
    // The in-app confirmation dialog gates the mutation; accept it to proceed.
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.click(within(dialog).getByRole("button", { name: "Confirm" }));
    await waitFor(() =>
      expect(postNoContent).toHaveBeenCalledWith("/api/v0/auth/local/api-tokens/t-1/revoke", {}),
    );
    await waitFor(() => expect(getJson).toHaveBeenCalledTimes(2));
  });

  it("renders unavailable on load error", async () => {
    const client = {
      getJson: async () => {
        throw new Error("503");
      },
    } as unknown as EshuApiClient;
    render(<AdminTokensPanel client={client} />);
    expect(await screen.findByText("API tokens unavailable from this source.")).toBeInTheDocument();
  });

  it("shows the display_label column when a token was created with one (#3708)", async () => {
    const client = {
      getJson: async () => ({
        tokens: [
          {
            token_id: "t-1",
            token_class: "personal",
            user_id: "u-1",
            status: "active",
            display_label: "owner laptop",
            issued_at: NOW,
          },
        ],
      }),
    } as unknown as EshuApiClient;
    render(<AdminTokensPanel client={client} />);
    expect(await screen.findByText("owner laptop")).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "Label" })).toBeInTheDocument();
  });

  // Create service_principal token (issue #5164): label required, reveal-once,
  // refresh on Done.
  describe("create service_principal token", () => {
    function emptyListClient(overrides: {
      postJson?: ReturnType<typeof vi.fn>;
      getJson?: ReturnType<typeof vi.fn>;
    }): EshuApiClient {
      return {
        getJson: overrides.getJson ?? vi.fn(async () => ({ tokens: [] })),
        postJson: overrides.postJson,
      } as unknown as EshuApiClient;
    }

    it("requires both a service principal ID and a label before Create is enabled", async () => {
      const client = emptyListClient({});
      render(<AdminTokensPanel client={client} />);
      const startButton = await screen.findByRole("button", {
        name: "Create service principal token",
      });
      fireEvent.click(startButton);
      const createButton = await screen.findByRole("button", { name: "Create" });
      expect(createButton).toBeDisabled();

      fireEvent.change(screen.getByLabelText("Service principal ID"), {
        target: { value: "svc_ci" },
      });
      expect(createButton).toBeDisabled();

      fireEvent.change(screen.getByLabelText("Label"), { target: { value: "CI pipeline" } });
      expect(createButton).toBeEnabled();
    });

    it("creates a token, reveals the raw value exactly once, and refetches the list on Done", async () => {
      const postJson = vi.fn(async () => ({
        token_id: "t-new",
        api_token: "raw-service-token",
        issued_at: NOW,
      }));
      const getJson = vi.fn(async () => ({ tokens: [] }));
      const client = emptyListClient({ postJson, getJson });
      render(<AdminTokensPanel client={client} />);

      fireEvent.click(
        await screen.findByRole("button", { name: "Create service principal token" }),
      );
      fireEvent.change(screen.getByLabelText("Service principal ID"), {
        target: { value: "svc_ci" },
      });
      fireEvent.change(screen.getByLabelText("Label"), { target: { value: "CI pipeline" } });
      fireEvent.click(screen.getByRole("button", { name: "Create" }));

      await waitFor(() =>
        expect(postJson).toHaveBeenCalledWith("/api/v0/auth/local/api-tokens", {
          token_class: "service_principal",
          service_principal_id: "svc_ci",
          display_label: "CI pipeline",
        }),
      );

      // Reveal-once: the raw token is shown, and Done stays disabled until the
      // "I've saved this" acknowledgement is checked.
      const revealed = await screen.findByLabelText("API token");
      expect(revealed).toHaveValue("raw-service-token");
      const doneButton = screen.getByRole("button", { name: "Done" });
      expect(doneButton).toBeDisabled();

      fireEvent.click(
        screen.getByRole("checkbox", {
          name: /I've saved this token and understand it won't be shown again/,
        }),
      );
      expect(doneButton).toBeEnabled();

      const listCallsBeforeDismiss = getJson.mock.calls.length;
      fireEvent.click(doneButton);
      await waitFor(() =>
        expect(getJson.mock.calls.length).toBeGreaterThan(listCallsBeforeDismiss),
      );
      // The raw token must not linger once dismissed — reveal-once means once.
      expect(screen.queryByLabelText("API token")).not.toBeInTheDocument();
    });

    it("surfaces a clear message on a 403 instead of crashing", async () => {
      const postJson = vi.fn(async () => {
        throw new EshuApiHttpError(403);
      });
      const client = emptyListClient({ postJson, getJson: vi.fn(async () => ({ tokens: [] })) });
      render(<AdminTokensPanel client={client} />);

      fireEvent.click(
        await screen.findByRole("button", { name: "Create service principal token" }),
      );
      fireEvent.change(screen.getByLabelText("Service principal ID"), {
        target: { value: "svc_ci" },
      });
      fireEvent.change(screen.getByLabelText("Label"), { target: { value: "CI pipeline" } });
      fireEvent.click(screen.getByRole("button", { name: "Create" }));

      expect(
        await screen.findByText("You don't have permission to create API tokens."),
      ).toBeInTheDocument();
    });
  });
});

// ---------------------------------------------------------------------------
// Audit — 403 operator-scope note vs unavailable vs data
// ---------------------------------------------------------------------------

describe("AdminAuditPanel", () => {
  it("renders the operator-scope note when audit returns 403", async () => {
    const client = {
      getJson: async () => {
        throw new EshuApiHttpError(403);
      },
    } as unknown as EshuApiClient;
    render(<AdminAuditPanel client={client} />);
    expect(
      await screen.findByText("Global operator audit — not available for tenant admins."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/#3717/)).not.toBeInTheDocument();
    // It must NOT show a generic error.
    expect(screen.queryByText("Audit unavailable from this source.")).not.toBeInTheDocument();
  });

  it("renders unavailable when audit fails with a non-403 error", async () => {
    const client = {
      getJson: async () => {
        throw new EshuApiHttpError(503);
      },
    } as unknown as EshuApiClient;
    render(<AdminAuditPanel client={client} />);
    expect(await screen.findByText("Audit unavailable from this source.")).toBeInTheDocument();
  });

  it("renders audit events and summary when authorized", async () => {
    const client = {
      getJson: async (path: string) => {
        if (path.endsWith("/audit/summary")) {
          return { total: 5, allowed: 4, denied: 1, unavailable: 0, last_occurred_at: NOW };
        }
        return {
          events: [{ event_type: "authz", decision: "allow", reason_code: "ok", occurred_at: NOW }],
        };
      },
    } as unknown as EshuApiClient;
    render(<AdminAuditPanel client={client} />);
    const table = await screen.findByRole("table", { name: "Audit events" });
    expect(within(table).getByText("authz")).toBeInTheDocument();
    expect(screen.getByLabelText("Audit summary")).toBeInTheDocument();
  });
});
