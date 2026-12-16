// LoginPage.test.tsx — TDD tests for the production login surface.
// Uses @testing-library/react + MemoryRouter. Mocks EshuApiClient injected as prop.
//
// MFA flow: the backend returns HTTP 202 with body {status:"mfa_required"} —
// this is a 2xx so postJson resolves (does not throw). loginLocal maps it to
// LocalLoginResult{status:"mfa_required"}, and LoginPage reveals the recovery-
// code field and re-submits with recovery_code on the next form submit.
//
// OIDC/SAML buttons are hidden in Slice A pending provider discovery (#3682).
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { LoginPage } from "./LoginPage";
import type { EshuApiClient, BrowserSessionResponse } from "../api/client";
import { EshuApiHttpError } from "../api/client";

// mockSession matches the shape loginLocal wraps in {status:"ok", session:...}.
// postJson must return a raw LocalIdentitySessionResponse with status field.
const mockSessionRaw = {
  status: "authenticated",
  auth: {
    mode: "browser_session",
    tenant_id: "tenant_a",
    workspace_id: "ws_a",
    all_scopes: true,
  },
  csrf_token: "csrf-tok",
};

const mockSession: BrowserSessionResponse = {
  auth: {
    mode: "browser_session",
    tenant_id: "tenant_a",
    workspace_id: "ws_a",
    all_scopes: true,
  },
};

function makeClient(overrides: Partial<EshuApiClient> = {}): EshuApiClient {
  return {
    postJson: vi.fn(async () => mockSessionRaw),
    logoutBrowserSession: vi.fn(async () => undefined),
    getBrowserSession: vi.fn(async () => mockSession),
    // getJson is called once on mount by listAuthPosture, which fetches the
    // tenant's derived AuthPosture (issue #5165): providers +
    // local_login_offered + self_service_tokens_offered in one response.
    getJson: vi.fn(async () => ({
      providers: [],
      local_login_offered: true,
      self_service_tokens_offered: true,
    })),
    ...overrides,
  } as unknown as EshuApiClient;
}

// makeClientWithProvidersAndPolicy lets a test independently control the
// provider list and the require_sso-derived local_login_offered flag, both
// carried in the single GET /api/v0/auth/providers posture response.
function makeClientWithProvidersAndPolicy(
  providers: readonly unknown[],
  requireSSO: boolean,
): EshuApiClient {
  return makeClient({
    getJson: vi.fn(async () => ({
      providers,
      local_login_offered: !requireSSO,
      self_service_tokens_offered: true,
    })),
  } as unknown as Partial<EshuApiClient>);
}

function renderLogin(client: EshuApiClient, onSuccess = vi.fn()): void {
  render(
    <MemoryRouter>
      <LoginPage client={client} onSuccess={onSuccess} />
    </MemoryRouter>,
  );
}

describe("LoginPage", () => {
  it("renders the login form with login and password fields", () => {
    renderLogin(makeClient());
    expect(screen.getByLabelText(/login/i)).toBeInTheDocument();
    expect(screen.getByLabelText("Password")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /sign in/i })).toBeInTheDocument();
  });

  it("does NOT render an API key input", () => {
    renderLogin(makeClient());
    expect(screen.queryByPlaceholderText(/api credential/i)).not.toBeInTheDocument();
    expect(screen.queryByPlaceholderText(/api key/i)).not.toBeInTheDocument();
    const passwordInput = screen.getByLabelText("Password");
    expect((passwordInput as HTMLInputElement).type).toBe("password");
  });

  it("does NOT render SSO buttons when provider discovery returns empty (#3682 zero-provider case)", async () => {
    renderLogin(makeClient());
    expect(screen.queryByText(/continue with oidc/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/continue with saml/i)).not.toBeInTheDocument();
  });

  it("calls postJson with login_id and password on submit", async () => {
    const client = makeClient();
    const onSuccess = vi.fn();
    renderLogin(client, onSuccess);

    fireEvent.change(screen.getByLabelText(/login/i), {
      target: { value: "admin@example.com" },
    });
    fireEvent.change(screen.getByLabelText("Password"), {
      target: { value: "hunter2" },
    });
    fireEvent.click(screen.getByRole("button", { name: /sign in/i }));

    await waitFor(() =>
      expect(client.postJson).toHaveBeenCalledWith("/api/v0/auth/local/login", {
        login_id: "admin@example.com",
        password: "hunter2",
      }),
    );
    // onSuccess receives the session extracted from LocalLoginResult{status:"ok"}
    expect(onSuccess).toHaveBeenCalledTimes(1);
  });

  it("shows an error message on wrong credentials (401 → status:invalid)", async () => {
    const client = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(401);
      }),
    });
    renderLogin(client);

    fireEvent.change(screen.getByLabelText(/login/i), { target: { value: "u" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "wrong" } });
    fireEvent.click(screen.getByRole("button", { name: /sign in/i }));

    const alert = await screen.findByRole("alert");
    expect(alert).toBeInTheDocument();
    expect(alert.textContent).toMatch(/incorrect login or password/i);
  });

  it("shows 'Account disabled' error on 403 response", async () => {
    const client = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(403);
      }),
    });
    renderLogin(client);

    fireEvent.change(screen.getByLabelText(/login/i), { target: { value: "u" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "p" } });
    fireEvent.click(screen.getByRole("button", { name: /sign in/i }));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/account disabled/i);
  });

  it("shows 'Account locked' error on 423 response", async () => {
    const client = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(423);
      }),
    });
    renderLogin(client);

    fireEvent.change(screen.getByLabelText(/login/i), { target: { value: "u" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "p" } });
    fireEvent.click(screen.getByRole("button", { name: /sign in/i }));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/locked/i);
  });

  it("shows MFA field after 202 mfa_required response (not a thrown error)", async () => {
    // Backend returns HTTP 202 with {status:"mfa_required"} — resolves, not throws.
    const client = makeClient({
      // Cast to the generic postJson signature: this mock resolves the raw 202
      // body, but EshuApiClient["postJson"] is generic <TData>.
      postJson: vi.fn(async () => ({
        status: "mfa_required",
      })) as unknown as EshuApiClient["postJson"],
    });
    renderLogin(client);

    fireEvent.change(screen.getByLabelText(/login/i), { target: { value: "u" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "p" } });
    fireEvent.click(screen.getByRole("button", { name: /sign in/i }));

    // Recovery-code field must appear (mfa phase).
    expect(await screen.findByLabelText(/recovery code/i)).toBeInTheDocument();
  });

  it("submits with recovery_code when MFA field is filled", async () => {
    // First call: 202 mfa_required (resolves). Second call: 200 authenticated.
    const postJson = vi
      .fn()
      .mockResolvedValueOnce({ status: "mfa_required" })
      .mockResolvedValueOnce(mockSessionRaw);
    const client = makeClient({ postJson });
    const onSuccess = vi.fn();
    renderLogin(client, onSuccess);

    fireEvent.change(screen.getByLabelText(/login/i), { target: { value: "u@x.com" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "pass" } });
    fireEvent.click(screen.getByRole("button", { name: /sign in/i }));

    const mfaInput = await screen.findByLabelText(/recovery code/i);
    fireEvent.change(mfaInput, { target: { value: "CODE99" } });
    fireEvent.click(screen.getByRole("button", { name: /sign in/i }));

    await waitFor(() =>
      expect(postJson).toHaveBeenLastCalledWith("/api/v0/auth/local/login", {
        login_id: "u@x.com",
        password: "pass",
        recovery_code: "CODE99",
      }),
    );
    expect(onSuccess).toHaveBeenCalledTimes(1);
  });

  // #4964: the backend's default ESHU_AUTH_COOKIE_SECURE=auto only relaxes
  // the Secure cookie attribute for a plain-HTTP loopback origin. Any other
  // plain-HTTP origin keeps Secure=true, so the browser drops the session
  // cookie there. The login page must show an actionable banner rather than
  // silently failing to keep the user signed in.
  it("shows an insecure-origin banner over plain HTTP on a non-loopback host", () => {
    render(
      <MemoryRouter>
        <LoginPage
          client={makeClient()}
          onSuccess={vi.fn()}
          location={{ protocol: "http:", hostname: "console.internal.example.com" }}
        />
      </MemoryRouter>,
    );
    const banner = screen.getByRole("alert");
    expect(banner.textContent).toMatch(/session will not stay signed in/i);
    expect(banner.textContent).toMatch(/localhost/i);
    expect(banner.textContent).toMatch(/https/i);
  });

  it("does NOT show the insecure-origin banner over plain HTTP on localhost", () => {
    render(
      <MemoryRouter>
        <LoginPage
          client={makeClient()}
          onSuccess={vi.fn()}
          location={{ protocol: "http:", hostname: "localhost" }}
        />
      </MemoryRouter>,
    );
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("does NOT show the insecure-origin banner over https", () => {
    render(
      <MemoryRouter>
        <LoginPage
          client={makeClient()}
          onSuccess={vi.fn()}
          location={{ protocol: "https:", hostname: "console.internal.example.com" }}
        />
      </MemoryRouter>,
    );
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("disables the submit button while a login request is in flight", async () => {
    let resolve!: (v: unknown) => void;
    const client = makeClient({
      postJson: vi.fn(
        () =>
          new Promise((r) => {
            resolve = r;
          }),
      ) as unknown as EshuApiClient["postJson"],
    });
    renderLogin(client);

    fireEvent.change(screen.getByLabelText(/login/i), { target: { value: "u" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "p" } });
    fireEvent.click(screen.getByRole("button", { name: /^sign in$/i }));

    const submittingBtn = await screen.findByRole("button", { name: /signing in/i });
    expect(submittingBtn).toBeDisabled();
    resolve(mockSessionRaw);
  });

  // #4968: require_sso is a console-only UI HINT — the server (POST
  // /api/v0/auth/local/login) applies the identical admin-only rule whether
  // or not ?local=1 is present. These tests only prove the UI hint renders
  // correctly; server enforcement is proven in go/internal/query
  // (identity_sign_in_policy_gate_test.go).
  describe("require_sso sign-in policy (#4968)", () => {
    afterEach(() => {
      window.history.pushState({}, "", "/");
    });

    it("hides the local password form and shows an SSO-only note when require_sso is true", async () => {
      // tenant_id is required for both GET /providers and GET /sign-in-policy
      // to return anything but their pre-auth empty/false default.
      window.history.pushState({}, "", "/login?tenant_id=tenant_a");
      const client = makeClientWithProvidersAndPolicy(
        [{ provider_config_id: "pc_1", display_label: "Okta", provider_kind: "oidc" }],
        true,
      );
      renderLogin(client);

      await screen.findByRole("button", { name: /continue with okta/i });
      await waitFor(() => expect(screen.queryByLabelText(/^login$/i)).not.toBeInTheDocument());
      expect(screen.queryByLabelText(/password/i)).not.toBeInTheDocument();
      expect(screen.getByText(/requires single sign-on/i)).toBeInTheDocument();
      // No divider when the local form is not rendered — nothing to divide.
      expect(screen.queryByText("or continue with")).not.toBeInTheDocument();
    });

    it("shows the local password form under ?local=1 even when require_sso is true", async () => {
      window.history.pushState({}, "", "/login?tenant_id=tenant_a&local=1");
      const client = makeClientWithProvidersAndPolicy(
        [{ provider_config_id: "pc_1", display_label: "Okta", provider_kind: "oidc" }],
        true,
      );
      renderLogin(client);

      await screen.findByRole("button", { name: /continue with okta/i });
      expect(screen.getByLabelText(/^login$/i)).toBeInTheDocument();
      expect(screen.getByLabelText("Password")).toBeInTheDocument();
      // The divider reappears once both the local form and SSO buttons render.
      expect(screen.getByText("or continue with")).toBeInTheDocument();
    });

    it("still shows the local password form when require_sso is false", async () => {
      const client = makeClientWithProvidersAndPolicy([], false);
      renderLogin(client);
      expect(screen.getByLabelText(/^login$/i)).toBeInTheDocument();
      expect(screen.getByLabelText("Password")).toBeInTheDocument();
      expect(screen.queryByText(/requires single sign-on/i)).not.toBeInTheDocument();
    });

    // Issue #5165 (F-4): the console must derive the provider list and the
    // require_sso hint from ONE posture fetch, not two separate requests to
    // /api/v0/auth/providers and /api/v0/auth/sign-in-policy.
    it("fetches the provider list and require_sso hint from a single GET /api/v0/auth/providers call", async () => {
      window.history.pushState({}, "", "/login?tenant_id=tenant_a");
      const client = makeClientWithProvidersAndPolicy(
        [{ provider_config_id: "pc_1", display_label: "Okta", provider_kind: "oidc" }],
        true,
      );
      renderLogin(client);

      await screen.findByRole("button", { name: /continue with okta/i });
      expect(client.getJson).toHaveBeenCalledTimes(1);
      expect(client.getJson).toHaveBeenCalledWith(
        expect.stringContaining("/api/v0/auth/providers?tenant_id=tenant_a"),
      );
    });
  });

  // Regression: a real browser-auth E2E run captured GET /api/v0/auth/oidc/
  // login returning 400 (ErrOIDCLoginInvalidRequest) after clicking the SSO
  // button, because handleSSOClick built the redirect URL without tenant_id —
  // go/internal/oidclogin/service.go's provider() requires a non-empty
  // tenantID to resolve a DB-backed provider at all. This proves the page's
  // own tenant_id query param (the same one the mount-time provider-discovery
  // fetch already reads) is forwarded into the constructed OIDC redirect URL.
  describe("SSO redirect URL construction", () => {
    afterEach(() => {
      window.history.pushState({}, "", "/");
    });

    it("forwards the page's tenant_id into the OIDC login redirect URL", async () => {
      window.history.pushState({}, "", "/login?tenant_id=tenant_a");
      const client = makeClientWithProvidersAndPolicy(
        [{ provider_config_id: "pc_1", display_label: "Okta", provider_kind: "oidc" }],
        false,
      );
      const redirectFn = vi.fn();
      render(
        <MemoryRouter>
          <LoginPage client={client} onSuccess={vi.fn()} redirectFn={redirectFn} />
        </MemoryRouter>,
      );

      const ssoButton = await screen.findByRole("button", { name: /continue with okta/i });
      fireEvent.click(ssoButton);

      expect(redirectFn).toHaveBeenCalledTimes(1);
      const [url] = redirectFn.mock.calls[0] as [string];
      expect(new URL(url, "http://localhost").searchParams.get("tenant_id")).toBe("tenant_a");
      expect(new URL(url, "http://localhost").searchParams.get("provider_config_id")).toBe("pc_1");
    });

    // Issue #5166 (F-5): a "github" provider_kind must hit
    // /api/v0/auth/github/login, not /api/v0/auth/oidc/login — proving
    // handleSSOClick's kind dispatch actually branches by provider_kind
    // rather than defaulting every non-SAML kind to the OIDC redirect
    // helper. The button text composes display_label "GitHub" into
    // "Continue with GitHub" (auth_providers.go's displayLabelForKind doc
    // comment).
    it("routes a github provider_kind to the GitHub login redirect, forwarding tenant_id", async () => {
      window.history.pushState({}, "", "/login?tenant_id=tenant_a");
      const client = makeClientWithProvidersAndPolicy(
        [{ provider_config_id: "gh_1", display_label: "GitHub", provider_kind: "github" }],
        false,
      );
      const redirectFn = vi.fn();
      render(
        <MemoryRouter>
          <LoginPage client={client} onSuccess={vi.fn()} redirectFn={redirectFn} />
        </MemoryRouter>,
      );

      const ssoButton = await screen.findByRole("button", { name: /continue with github/i });
      fireEvent.click(ssoButton);

      expect(redirectFn).toHaveBeenCalledTimes(1);
      const [url] = redirectFn.mock.calls[0] as [string];
      expect(url).toContain("/api/v0/auth/github/login");
      expect(url).not.toContain("/api/v0/auth/oidc/login");
      expect(new URL(url, "http://localhost").searchParams.get("tenant_id")).toBe("tenant_a");
      expect(new URL(url, "http://localhost").searchParams.get("provider_config_id")).toBe("gh_1");
    });

    it("keeps SSO-only posture active when a parent re-renders with a new client for the same baseUrl", async () => {
      window.history.pushState({}, "", "/login");
      const firstClient = makeClientWithProvidersAndPolicy(
        [{ provider_config_id: "pc_1", display_label: "Okta", provider_kind: "oidc" }],
        true,
      );
      let resolveSecond!: (value: unknown) => void;
      const secondClient = {
        getJson: vi.fn(() => new Promise((resolve) => (resolveSecond = resolve))),
      } as unknown as EshuApiClient;

      const { rerender } = render(
        <MemoryRouter>
          <LoginPage client={firstClient} baseUrl="/eshu-api/" onSuccess={vi.fn()} />
        </MemoryRouter>,
      );

      expect(
        await screen.findByRole("button", { name: /continue with okta/i }),
      ).toBeInTheDocument();
      expect(screen.queryByLabelText(/^login$/i)).not.toBeInTheDocument();

      rerender(
        <MemoryRouter>
          <LoginPage client={secondClient} baseUrl="/eshu-api/" onSuccess={vi.fn()} />
        </MemoryRouter>,
      );

      // While the refreshed posture is still pending for the same baseUrl,
      // requireSSO must not drop back to false and expose the local form.
      expect(screen.queryByLabelText(/^login$/i)).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: /continue with okta/i })).toBeInTheDocument();
      resolveSecond({
        providers: [{ provider_config_id: "pc_1", display_label: "Okta", provider_kind: "oidc" }],
        local_login_offered: false,
      });
    });
  });
});
