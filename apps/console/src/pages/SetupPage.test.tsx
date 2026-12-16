// SetupPage.test.tsx — TDD tests for the 4-step first-run setup wizard UI
// (#4965, #12776, #12778): claim modes (setup_token vs generated credential),
// editable super-user username + 409 conflict, step 3 defer_seal=true + real
// TOTP QR enrollment + recovery codes gate, and step 4 local seal.
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { StrictMode } from "react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { SetupPage } from "./SetupPage";
import type { BrowserSessionResponse, EshuApiClient } from "../api/client";
import { EshuApiHttpError } from "../api/client";

const mockAuth = {
  mode: "browser_session" as const,
  tenant_id: "default",
  workspace_id: "default",
  all_scopes: true,
};

function makeClient(
  postJsonImpl: (path: string, body: unknown) => Promise<unknown>,
  overrides: Partial<EshuApiClient> = {},
): EshuApiClient {
  return {
    getJson: vi.fn(async () => ({ provider_configs: [], truncated: false })),
    postJson: vi.fn(postJsonImpl),
    postNoContent: vi.fn(async () => undefined),
    getBrowserSession: vi.fn(async () => {
      throw new EshuApiHttpError(401);
    }),
    ...overrides,
  } as unknown as EshuApiClient;
}

function renderSetup(
  client: EshuApiClient,
  opts: {
    onSuccess?: (session: BrowserSessionResponse) => void;
    claimMode?: string;
    baseUrl?: string;
    initialStep?: "claim" | "idp";
    initialSession?: BrowserSessionResponse | null;
    onSwitchToLogin?: (reason?: string) => void;
  } = {},
): void {
  render(
    <MemoryRouter>
      <SetupPage
        client={client}
        onSuccess={opts.onSuccess ?? vi.fn()}
        claimMode={opts.claimMode}
        baseUrl={opts.baseUrl ?? "https://eshu.example.test"}
        initialStep={opts.initialStep}
        initialSession={opts.initialSession}
        onSwitchToLogin={opts.onSwitchToLogin}
      />
    </MemoryRouter>,
  );
}

describe("SetupPage — step 1 (claim)", () => {
  it("renders the generated credential form when claimMode is generated_credential", () => {
    renderSetup(
      makeClient(async () => ({})),
      { claimMode: "generated_credential" },
    );
    expect(screen.getByLabelText(/username/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/one-time password/i)).toBeInTheDocument();
    expect(screen.queryByRole("radio", { name: /setup token/i })).not.toBeInTheDocument();
  });

  it("renders the setup token form directly when claimMode is setup_token and sends setup_token", async () => {
    const postJson = vi.fn(async (path: string) => {
      if (path === "/api/v0/auth/setup/claim") return { status: "claimed" };
      throw new Error(`unexpected path ${path}`);
    });
    renderSetup(makeClient(postJson), { claimMode: "setup_token" });

    const tokenInput = screen.getByLabelText(/setup token/i);
    fireEvent.change(tokenInput, {
      target: { value: "setup-token-0123456789abcdef0123456789" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => expect(screen.getByLabelText(/super-user username/i)).toBeInTheDocument());
    expect(postJson).toHaveBeenCalledWith("/api/v0/auth/setup/claim", {
      setup_token: "setup-token-0123456789abcdef0123456789",
    });
    expect((screen.getByLabelText(/super-user username/i) as HTMLInputElement).value).toBe("admin");
  });

  it("shows a mode switcher when claimMode is omitted", () => {
    renderSetup(makeClient(async () => ({})));
    expect(screen.getByRole("radio", { name: /bootstrap credential/i })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("radio", { name: /setup token/i }));
    expect(screen.getByLabelText(/setup token/i)).toBeInTheDocument();
  });

  it("shows the CLI recovery pointer on a wrong generated credential and stays on step 1", async () => {
    const client = makeClient(async () => {
      throw new EshuApiHttpError(401);
    });
    renderSetup(client, { claimMode: "generated_credential" });

    fireEvent.change(screen.getByLabelText(/username/i), { target: { value: "admin" } });
    fireEvent.change(screen.getByLabelText(/one-time password/i), { target: { value: "wrong" } });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent(/initial-credential/i));
    expect(screen.getByLabelText(/username/i)).toBeInTheDocument();
  });
});

describe("SetupPage — step 2 (create super-user)", () => {
  async function advanceToStep2(client: EshuApiClient): Promise<void> {
    renderSetup(client, { claimMode: "generated_credential" });
    fireEvent.change(screen.getByLabelText(/username/i), { target: { value: "admin" } });
    fireEvent.change(screen.getByLabelText(/one-time password/i), {
      target: { value: "generated-pw" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));
    await waitFor(() => expect(screen.getByLabelText(/^new password/i)).toBeInTheDocument());
  }

  it("allows editing the super-user username and surfaces 409 username_conflict clearly", async () => {
    const postJson = vi.fn(async (path: string) => {
      if (path === "/api/v0/auth/setup/claim") return { status: "claimed" };
      if (path === "/api/v0/auth/setup/admin") {
        throw new EshuApiHttpError(409, {
          code: "http_409",
          message: "new_username is already in use",
        });
      }
      throw new Error(`unexpected path ${path}`);
    });
    await advanceToStep2(makeClient(postJson));

    const userInput = screen.getByLabelText(/super-user username/i) as HTMLInputElement;
    expect(userInput).not.toHaveAttribute("readonly");
    fireEvent.change(userInput, { target: { value: "platform-owner" } });
    fireEvent.change(screen.getByLabelText(/^new password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.change(screen.getByLabelText(/confirm password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent(/already in use/i));
    expect(postJson).toHaveBeenLastCalledWith("/api/v0/auth/setup/admin", {
      username: "admin",
      password: "generated-pw",
      new_username: "platform-owner",
      new_password: "a-strong-password-123",
    });
    expect(screen.getByLabelText(/super-user username/i)).toBeInTheDocument();
  });

  it("rejects passwords shorter than 12 chars and mismatched confirmations before calling API", async () => {
    const postJson = vi.fn(async (path: string) =>
      path === "/api/v0/auth/setup/claim" ? { status: "claimed" } : {},
    );
    await advanceToStep2(makeClient(postJson));
    postJson.mockClear();

    fireEvent.change(screen.getByLabelText(/^new password/i), { target: { value: "short" } });
    fireEvent.change(screen.getByLabelText(/confirm password/i), { target: { value: "short" } });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent(/12 characters/i));
    expect(postJson).not.toHaveBeenCalled();

    fireEvent.change(screen.getByLabelText(/^new password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.change(screen.getByLabelText(/confirm password/i), {
      target: { value: "different-password-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent(/match/i));
    expect(postJson).not.toHaveBeenCalled();
  });
});

describe("SetupPage — step 3 (TOTP QR + recovery codes) and step 4 local seal", () => {
  it("calls setup/mfa with defer_seal:true, supports TOTP QR enrollment, and seals setup in step 4", async () => {
    const calls: Array<{ path: string; body: unknown }> = [];
    const onSuccess = vi.fn<(session: BrowserSessionResponse) => void>();
    const client = makeClient(async (path, body) => {
      calls.push({ path, body });
      if (path === "/api/v0/auth/setup/claim") return { status: "claimed" };
      if (path === "/api/v0/auth/setup/admin") {
        return {
          status: "admin_created",
          tenant_id: "default",
          workspace_id: "default",
          username: "root-admin",
        };
      }
      if (path === "/api/v0/auth/setup/mfa") {
        return {
          status: "mfa_enrolled",
          recovery_codes: ["code-one", "code-two"],
          auth: mockAuth,
          csrf_token: "csrf-tok",
        };
      }
      if (path === "/api/v0/auth/local/mfa/totp/begin") {
        return {
          factor_id: "totp_1",
          otpauth_uri: "otpauth://totp/Eshu:root-admin?secret=JBSWY3DPEHPK3PXP&issuer=Eshu",
          secret: "JBSWY3DPEHPK3PXP",
          issuer: "Eshu",
          digits: 6,
          period_seconds: 30,
        };
      }
      if (path === "/api/v0/auth/setup/complete") {
        return { status: "completed", setup_completed_at: "2026-12-13T20:00:00Z" };
      }
      throw new Error(`unexpected path ${path}`);
    });

    renderSetup(client, { onSuccess, claimMode: "generated_credential" });
    fireEvent.change(screen.getByLabelText(/username/i), { target: { value: "admin" } });
    fireEvent.change(screen.getByLabelText(/one-time password/i), {
      target: { value: "generated-pw" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));
    await waitFor(() => expect(screen.getByLabelText(/^new password/i)).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText(/super-user username/i), {
      target: { value: "root-admin" },
    });
    fireEvent.change(screen.getByLabelText(/^new password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.change(screen.getByLabelText(/confirm password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => expect(screen.getByText("code-one")).toBeInTheDocument());
    expect(calls.find((c) => c.path === "/api/v0/auth/setup/mfa")?.body).toEqual({
      username: "admin",
      password: "generated-pw",
      defer_seal: true,
    });

    // Interactive TOTP enrollment replaces the old coming-soon placeholder.
    expect(screen.queryByText(/coming soon/i)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /set up authenticator app/i }));
    expect(await screen.findByLabelText(/provisioning uri/i)).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/6-digit code/i), { target: { value: "123456" } });
    fireEvent.click(screen.getByRole("button", { name: /activate/i }));
    expect(await screen.findByText(/authenticator app enabled/i)).toBeInTheDocument();

    // Continue to step 4 is gated behind confirming recovery codes are saved.
    const continueBtn = screen.getByRole("button", { name: /^continue$/i });
    expect(continueBtn).toBeDisabled();
    fireEvent.click(screen.getByRole("checkbox", { name: /saved/i }));
    expect(continueBtn).toBeEnabled();
    fireEvent.click(continueBtn);

    // Step 4: Local users only -> Finish setup seals via /setup/complete then calls onSuccess.
    expect(await screen.findByText(/choose sign-in method/i)).toBeInTheDocument();
    expect(onSuccess).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: /finish setup/i }));
    await waitFor(() => expect(onSuccess).toHaveBeenCalledTimes(1));
    expect(calls.some((c) => c.path === "/api/v0/auth/setup/complete")).toBe(true);
    expect(onSuccess.mock.calls[0][0].auth.tenant_id).toBe("default");
  });

  it("hides TOTP enrollment while step 3 is loading or failed, offers Retry, and shows TOTP after Retry succeeds", async () => {
    let mfaAttempt = 0;
    let releaseFirst: (() => void) | null = null;
    const client = makeClient(async (path) => {
      if (path === "/api/v0/auth/setup/claim") return { status: "claimed" };
      if (path === "/api/v0/auth/setup/admin") {
        return { status: "admin_created", tenant_id: "default", workspace_id: "default" };
      }
      if (path === "/api/v0/auth/setup/mfa") {
        mfaAttempt++;
        if (mfaAttempt === 1) {
          await new Promise<void>((resolve) => {
            releaseFirst = resolve;
          });
          throw new Error("transient 500 timeout");
        }
        return {
          status: "mfa_enrolled",
          recovery_codes: ["retry-code-1", "retry-code-2"],
          auth: mockAuth,
          csrf_token: "csrf-retry",
        };
      }
      throw new Error(`unexpected path ${path}`);
    });

    renderSetup(client, { claimMode: "setup_token" });
    fireEvent.change(screen.getByLabelText(/setup token/i), {
      target: { value: "tok-0123456789abcdef0123456789abcdef" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));
    await waitFor(() => expect(screen.getByLabelText(/^new password/i)).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText(/^new password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.change(screen.getByLabelText(/confirm password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    // Loading state: TOTPEnrollmentControl must NOT be rendered yet.
    expect(await screen.findByText(/generating your one-time recovery codes/i)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /set up authenticator app/i })).toBeNull();

    // First attempt rejects -> error alert + Retry button shown, still no TOTP control.
    releaseFirst!();
    expect(await screen.findByRole("alert")).toHaveTextContent(/transient 500 timeout/i);
    expect(screen.queryByRole("button", { name: /set up authenticator app/i })).toBeNull();
    const retryBtn = screen.getByRole("button", { name: /^retry$/i });
    expect(retryBtn).toBeEnabled();

    // Clicking Retry re-triggers completeSetupMFA and renders codes + TOTP control.
    fireEvent.click(retryBtn);
    expect(await screen.findByText("retry-code-1")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /set up authenticator app/i })).toBeInTheDocument();
    expect(mfaAttempt).toBe(2);
  });

  it("resumes directly at step 4 with initialSession and seals on finish", async () => {
    const ownerSession: BrowserSessionResponse = { auth: mockAuth, csrf_token: "resumed-csrf" };
    const onSuccess = vi.fn<(session: BrowserSessionResponse) => void>();
    const client = makeClient(async (path) => {
      if (path === "/api/v0/auth/setup/complete") {
        return { status: "completed", setup_completed_at: "2026-12-13T20:25:00Z" };
      }
      throw new Error(`unexpected path ${path}`);
    });

    renderSetup(client, { onSuccess, initialStep: "idp", initialSession: ownerSession });
    expect(await screen.findByText(/choose sign-in method/i)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /^back$/i })).toBeDisabled();

    fireEvent.click(screen.getByRole("button", { name: /finish setup/i }));
    await waitFor(() => expect(onSuccess).toHaveBeenCalledWith(ownerSession));
  });

  it.each([409, 410])(
    "treats HTTP %i from /setup/complete as already sealed when operator holds step 3 session",
    async (status) => {
      const ownerSession: BrowserSessionResponse = { auth: mockAuth, csrf_token: "sealed-csrf" };
      const onSuccess = vi.fn<(session: BrowserSessionResponse) => void>();
      const client = makeClient(async (path) => {
        if (path === "/api/v0/auth/setup/complete") {
          throw new EshuApiHttpError(status);
        }
        throw new Error(`unexpected path ${path}`);
      });

      renderSetup(client, { onSuccess, initialStep: "idp", initialSession: ownerSession });
      expect(await screen.findByText(/choose sign-in method/i)).toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: /finish setup/i }));
      await waitFor(() => expect(onSuccess).toHaveBeenCalledWith(ownerSession));
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    },
  );

  it("jumps straight to step 4 on 409 conflict when an all_scopes session already exists", async () => {
    const ownerSession: BrowserSessionResponse = { auth: mockAuth, csrf_token: "existing-csrf" };
    const onSwitchToLogin = vi.fn();
    const client = makeClient(
      async (path) => {
        if (path === "/api/v0/auth/setup/claim") {
          throw new EshuApiHttpError(409, { code: "http_409", message: "setup already finalized" });
        }
        throw new Error(`unexpected path ${path}`);
      },
      { getBrowserSession: vi.fn(async () => ownerSession) },
    );

    renderSetup(client, { claimMode: "setup_token", onSwitchToLogin });
    fireEvent.change(screen.getByLabelText(/setup token/i), {
      target: { value: "tok-0123456789abcdef0123456789abcdef" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    expect(await screen.findByText(/choose sign-in method/i)).toBeInTheDocument();
    expect(onSwitchToLogin).not.toHaveBeenCalled();
  });

  it("routes step 3 409 conflict through login recovery when no owner session exists", async () => {
    const onSwitchToLogin = vi.fn();
    const client = makeClient(async (path) => {
      if (path === "/api/v0/auth/setup/claim") return { status: "claimed" };
      if (path === "/api/v0/auth/setup/admin") {
        return { status: "admin_created", tenant_id: "default", workspace_id: "default" };
      }
      if (path === "/api/v0/auth/setup/mfa") {
        throw new EshuApiHttpError(409, { code: "http_409", message: "setup already finalized" });
      }
      throw new Error(`unexpected path ${path}`);
    });

    renderSetup(client, { claimMode: "setup_token", onSwitchToLogin });
    fireEvent.change(screen.getByLabelText(/setup token/i), {
      target: { value: "tok-0123456789abcdef0123456789abcdef" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));
    await waitFor(() => expect(screen.getByLabelText(/^new password/i)).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText(/^new password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.change(screen.getByLabelText(/confirm password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    await waitFor(() => expect(onSwitchToLogin).toHaveBeenCalledTimes(1));
    expect(onSwitchToLogin.mock.calls[0][0]).toMatch(/already claimed/i);
  });

  it("completes MFA enrollment and displays one-time recovery codes under React StrictMode", async () => {
    const client = makeClient(async (path) => {
      if (path === "/api/v0/auth/setup/claim") return { status: "claimed" };
      if (path === "/api/v0/auth/setup/admin") {
        return { status: "admin_created", tenant_id: "default", workspace_id: "default" };
      }
      if (path === "/api/v0/auth/setup/mfa") {
        return {
          status: "mfa_enrolled",
          recovery_codes: ["ABCD-1234", "EFGH-5678"],
          auth: mockAuth,
          csrf_token: "strict-csrf",
        };
      }
      throw new Error(`unexpected path ${path}`);
    });

    render(
      <StrictMode>
        <MemoryRouter>
          <SetupPage
            client={client}
            onSuccess={vi.fn()}
            claimMode="setup_token"
            baseUrl="https://eshu.example.test"
          />
        </MemoryRouter>
      </StrictMode>,
    );

    fireEvent.change(screen.getByLabelText(/setup token/i), {
      target: { value: "tok-0123456789abcdef0123456789abcdef" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));
    await waitFor(() => expect(screen.getByLabelText(/^new password/i)).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText(/^new password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.change(screen.getByLabelText(/confirm password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    expect(await screen.findByText("ABCD-1234")).toBeInTheDocument();
    expect(screen.getByText("EFGH-5678")).toBeInTheDocument();
  });

  it("keeps MFA loading state active while /setup/mfa is still in flight after admin creation", async () => {
    let resolveMfa!: (value: unknown) => void;
    const client = makeClient((path) => {
      if (path === "/api/v0/auth/setup/claim") return Promise.resolve({ status: "claimed" });
      if (path === "/api/v0/auth/setup/admin") {
        return Promise.resolve({
          status: "admin_created",
          tenant_id: "default",
          workspace_id: "default",
        });
      }
      if (path === "/api/v0/auth/setup/mfa") {
        return new Promise((resolve) => {
          resolveMfa = resolve;
        });
      }
      return Promise.reject(new Error(`unexpected path ${path}`));
    });

    renderSetup(client, { claimMode: "setup_token" });
    fireEvent.change(screen.getByLabelText(/setup token/i), {
      target: { value: "tok-0123456789abcdef0123456789abcdef" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));
    await waitFor(() => expect(screen.getByLabelText(/^new password/i)).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText(/^new password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.change(screen.getByLabelText(/confirm password/i), {
      target: { value: "a-strong-password-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    const status = await screen.findByText(/generating your one-time recovery codes/i);
    expect(status.closest("[aria-busy='true']")).not.toBeNull();

    resolveMfa({
      status: "mfa_enrolled",
      recovery_codes: ["KEEP-9999"],
      auth: mockAuth,
      csrf_token: "mfa-csrf",
    });
    expect(await screen.findByText("KEEP-9999")).toBeInTheDocument();
  });
});
