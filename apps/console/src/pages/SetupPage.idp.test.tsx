// SetupPage.idp.test.tsx — TDD tests for step 4 of the first-run setup wizard
// (SetupIdPStep: pre-existing providers, GitHub OAuth + owner group mapping,
// Okta OIDC & SAML + owner group mapping, and skip to local seal, #12778).
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { SetupPage } from "./SetupPage";
import type { BrowserSessionResponse, EshuApiClient } from "../api/client";

const mockAuth = {
  mode: "browser_session" as const,
  tenant_id: "default",
  workspace_id: "default",
  all_scopes: true,
};

async function reachStep4(
  client: EshuApiClient,
  onSuccess = vi.fn<(s: BrowserSessionResponse) => void>(),
): Promise<void> {
  render(
    <MemoryRouter>
      <SetupPage
        client={client}
        onSuccess={onSuccess}
        claimMode="setup_token"
        baseUrl="https://eshu.example.test"
      />
    </MemoryRouter>,
  );

  fireEvent.change(screen.getByLabelText(/setup token/i), {
    target: { value: "tok-0123456789abcdef0123456789abcdef" },
  });
  fireEvent.click(screen.getByRole("button", { name: /continue/i }));
  await waitFor(() => expect(screen.getByLabelText(/^new password/i)).toBeInTheDocument());

  fireEvent.change(screen.getByLabelText(/^new password/i), {
    target: { value: "strong-setup-password-123" },
  });
  fireEvent.change(screen.getByLabelText(/confirm password/i), {
    target: { value: "strong-setup-password-123" },
  });
  fireEvent.click(screen.getByRole("button", { name: /continue/i }));
  await waitFor(() => expect(screen.getByText("code-one")).toBeInTheDocument());

  fireEvent.click(screen.getByRole("checkbox", { name: /saved/i }));
  fireEvent.click(screen.getByRole("button", { name: /^continue$/i }));
  await screen.findByText(/choose sign-in method/i);
}

function makeStep4Client(
  extraPost: (path: string, body: unknown) => Promise<unknown>,
  existingProviders: readonly unknown[] = [],
): EshuApiClient {
  return {
    getJson: vi.fn(async () => ({ provider_configs: existingProviders, truncated: false })),
    postJson: vi.fn(async (path: string, body: unknown) => {
      if (path === "/api/v0/auth/setup/claim") return { status: "claimed" };
      if (path === "/api/v0/auth/setup/admin") {
        return { status: "admin_created", tenant_id: "default", workspace_id: "default" };
      }
      if (path === "/api/v0/auth/setup/mfa") {
        return {
          status: "mfa_enrolled",
          recovery_codes: ["code-one", "code-two"],
          auth: mockAuth,
          csrf_token: "csrf-tok",
        };
      }
      if (path === "/api/v0/auth/setup/complete") {
        return { status: "completed", setup_completed_at: "2026-12-13T20:05:00Z" };
      }
      return extraPost(path, body);
    }),
  } as unknown as EshuApiClient;
}

describe("SetupPage — step 4 (optional IdP onboarding, #12778)", () => {
  it("displays already-configured declarative/env providers as ready", async () => {
    const client = makeStep4Client(
      async () => ({}),
      [
        {
          provider_config_id: "pc_env_okta",
          provider_kind: "external_oidc",
          display_label: "Corp Okta",
          brand_preset: "okta",
          status: "active",
          configuration: { issuer: "https://idp.example.test" },
          has_secret: true,
          shadowed_by_environment: true,
          managed_by: "environment",
        },
      ],
    );
    await reachStep4(client);
    expect(await screen.findByText("Corp Okta")).toBeInTheDocument();
    expect(screen.getByText(/active · env-managed/i)).toBeInTheDocument();
  });

  it("connects GitHub OAuth, tests, enables, creates initial owner mapping, and seals setup", async () => {
    const postCalls: Array<{ path: string; body: unknown }> = [];
    const onSuccess = vi.fn();
    const client = makeStep4Client(async (path, body) => {
      postCalls.push({ path, body });
      if (path === "/api/v0/auth/admin/provider-configs") {
        return {
          provider_config_id: "pc_gh_1",
          revision_id: "rev_1",
          status: "draft",
          changed: true,
        };
      }
      if (path === "/api/v0/auth/admin/provider-configs/pc_gh_1/test-connection") {
        return { provider_config_id: "pc_gh_1", ok: true, detail: "github reachable" };
      }
      if (path === "/api/v0/auth/admin/provider-configs/pc_gh_1/enable") {
        return {
          provider_config_id: "pc_gh_1",
          revision_id: "rev_1",
          status: "active",
          changed: true,
        };
      }
      if (path === "/api/v0/auth/admin/idp-group-mappings") {
        return { mapping_ref: "map_1" };
      }
      throw new Error(`unexpected path ${path}`);
    });

    await reachStep4(client, onSuccess);
    fireEvent.click(screen.getByRole("radio", { name: /connect github oauth/i }));

    expect((screen.getByLabelText("Display label") as HTMLInputElement).value).toBe("GitHub");
    expect((screen.getByLabelText("GitHub callback URL") as HTMLInputElement).value).toBe(
      "https://eshu.example.test/api/v0/auth/github/callback",
    );

    fireEvent.change(screen.getByLabelText("GitHub client ID"), { target: { value: "gh-id" } });
    fireEvent.change(screen.getByLabelText("GitHub client secret"), {
      target: { value: "gh-sec" },
    });
    fireEvent.change(screen.getByLabelText("Allowed organizations"), {
      target: { value: "demo-org" },
    });
    fireEvent.change(screen.getByLabelText(/initial owner team or org/i), {
      target: { value: "demo-org/admins" },
    });

    fireEvent.click(screen.getByRole("button", { name: /test connection/i }));
    expect(await screen.findByText(/connection test passed/i)).toBeInTheDocument();
    expect(postCalls[0].path).toBe("/api/v0/auth/admin/provider-configs");
    expect(postCalls[0].body).toMatchObject({
      provider_kind: "github",
      display_label: "GitHub",
      brand_preset: "github",
      client_id: "gh-id",
      client_secret: "gh-sec",
      allowed_orgs: ["demo-org"],
    });

    fireEvent.click(screen.getByRole("button", { name: /enable & finish setup/i }));
    await waitFor(() => expect(onSuccess).toHaveBeenCalledTimes(1));
    expect(postCalls).toContainEqual({
      path: "/api/v0/auth/admin/idp-group-mappings",
      body: {
        provider_config_id: "pc_gh_1",
        external_group: "demo-org/admins",
        role_id: "owner",
      },
    });
    expect(client.postJson).toHaveBeenCalledWith("/api/v0/auth/setup/complete", {});
  });

  it("connects Okta (OIDC & SAML toggle), tests, enables, and allows skipping back to local seal", async () => {
    const postCalls: Array<{ path: string; body: unknown }> = [];
    const onSuccess = vi.fn();
    const client = makeStep4Client(async (path, body) => {
      postCalls.push({ path, body });
      if (path === "/api/v0/auth/admin/provider-configs") {
        return {
          provider_config_id: "pc_okta_1",
          revision_id: "rev_1",
          status: "draft",
          changed: true,
        };
      }
      if (path === "/api/v0/auth/admin/provider-configs/pc_okta_1/test-connection") {
        return { provider_config_id: "pc_okta_1", ok: true, detail: "oidc discovery ok" };
      }
      if (path === "/api/v0/auth/admin/provider-configs/pc_okta_1/enable") {
        return {
          provider_config_id: "pc_okta_1",
          revision_id: "rev_1",
          status: "active",
          changed: true,
        };
      }
      if (path === "/api/v0/auth/admin/idp-group-mappings") {
        return { mapping_ref: "map_okta" };
      }
      throw new Error(`unexpected path ${path}`);
    });

    await reachStep4(client, onSuccess);
    fireEvent.click(screen.getByRole("radio", { name: /connect okta/i }));

    expect((screen.getByLabelText("Display label") as HTMLInputElement).value).toBe("Okta");
    // Toggle to SAML to verify SAML fields & SP URLs render, then switch back to OIDC.
    fireEvent.click(screen.getByRole("radio", { name: "SAML" }));
    expect(screen.getByLabelText("Okta SAML ACS URL")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("radio", { name: "OIDC" }));

    fireEvent.change(screen.getByLabelText("Okta issuer URL"), {
      target: { value: "https://example.okta.com/oauth2/default" },
    });
    fireEvent.change(screen.getByLabelText("Okta client ID"), { target: { value: "okta-id" } });
    fireEvent.change(screen.getByLabelText("Okta client secret"), {
      target: { value: "okta-sec" },
    });
    fireEvent.change(screen.getByLabelText(/initial owner okta group/i), {
      target: { value: "eshu-owners" },
    });

    fireEvent.click(screen.getByRole("button", { name: /test connection/i }));
    expect(await screen.findByText(/connection test passed/i)).toBeInTheDocument();
    expect(postCalls[0].body).toMatchObject({
      provider_kind: "oidc",
      display_label: "Okta",
      brand_preset: "okta",
      issuer: "https://example.okta.com/oauth2/default",
    });

    // Skip button stays available before enabling.
    expect(screen.getByRole("button", { name: /skip — finish with local users/i })).toBeEnabled();

    fireEvent.click(screen.getByRole("button", { name: /enable & finish setup/i }));
    await waitFor(() => expect(onSuccess).toHaveBeenCalledTimes(1));
    expect(postCalls).toContainEqual({
      path: "/api/v0/auth/admin/idp-group-mappings",
      body: {
        provider_config_id: "pc_okta_1",
        external_group: "eshu-owners",
        role_id: "owner",
      },
    });
  });
});
