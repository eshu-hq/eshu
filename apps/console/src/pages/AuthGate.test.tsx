// AuthGate.test.tsx — TDD tests for the login-vs-setup-wizard routing gate
// (#4965, #12778).
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { AuthGate } from "./AuthGate";
import type { BrowserSessionResponse, EshuApiClient } from "../api/client";
import { EshuApiHttpError } from "../api/client";

function makeClient(
  getJsonImpl: (path: string) => Promise<unknown>,
  overrides: Partial<EshuApiClient> = {},
): EshuApiClient {
  return {
    getJson: vi.fn(getJsonImpl),
    postJson: vi.fn(async () => ({})),
    getBrowserSession: vi.fn(async () => {
      throw new EshuApiHttpError(401);
    }),
    ...overrides,
  } as unknown as EshuApiClient;
}

describe("AuthGate", () => {
  it("renders SetupPage when needs_setup is true and forwards claim_mode=setup_token", async () => {
    const client = makeClient(async () => ({
      needs_setup: true,
      bootstrap_mode: "generated",
      claim_mode: "setup_token",
    }));
    render(
      <MemoryRouter>
        <AuthGate client={client} onSuccess={vi.fn()} />
      </MemoryRouter>,
    );
    await waitFor(() => expect(screen.getByLabelText(/setup token/i)).toBeInTheDocument());
  });

  it("renders SetupPage when needs_setup is true", async () => {
    const client = makeClient(async () => ({ needs_setup: true, bootstrap_mode: "generated" }));
    render(
      <MemoryRouter>
        <AuthGate client={client} onSuccess={vi.fn()} />
      </MemoryRouter>,
    );
    await waitFor(() => expect(screen.getByText(/claim this instance/i)).toBeInTheDocument());
  });

  it("renders LoginPage when needs_setup is false", async () => {
    const client = makeClient(async (path) => {
      if (path === "/api/v0/auth/setup-state")
        return { needs_setup: false, bootstrap_mode: "generated" };
      return { providers: [] };
    });
    render(
      <MemoryRouter>
        <AuthGate client={client} onSuccess={vi.fn()} />
      </MemoryRouter>,
    );
    await waitFor(() =>
      expect(screen.getByText("Sign in", { selector: "h1" })).toBeInTheDocument(),
    );
  });

  it("falls back to LoginPage when the setup-state check fails", async () => {
    const client = makeClient(async () => {
      throw new Error("network error");
    });
    render(
      <MemoryRouter>
        <AuthGate client={client} onSuccess={vi.fn()} />
      </MemoryRouter>,
    );
    await waitFor(() =>
      expect(screen.getByText("Sign in", { selector: "h1" })).toBeInTheDocument(),
    );
  });

  it("recovers from 409 finalized claim by switching to LoginPage and resuming step 4 after owner sign-in", async () => {
    const onSuccess = vi.fn<(session: BrowserSessionResponse) => void>();
    const ownerSession: BrowserSessionResponse = {
      auth: { mode: "browser_session", tenant_id: "default", all_scopes: true },
      csrf_token: "fresh-csrf",
    };
    const postJson = vi.fn(async (path: string) => {
      if (path === "/api/v0/auth/setup/claim") {
        throw new EshuApiHttpError(409, { code: "http_409", message: "setup already finalized" });
      }
      if (path === "/api/v0/auth/local/login") {
        return { status: "ok", ...ownerSession };
      }
      if (path === "/api/v0/auth/setup/complete") {
        return { status: "completed", setup_completed_at: "2026-12-13T20:15:00Z" };
      }
      throw new Error(`unexpected path ${path}`);
    });
    const client = makeClient(
      async (path) => {
        if (path === "/api/v0/auth/setup-state") {
          return { needs_setup: true, bootstrap_mode: "generated", claim_mode: "setup_token" };
        }
        if (path === "/api/v0/auth/providers") {
          return { providers: [], local_login_offered: true, self_service_tokens_offered: true };
        }
        return { provider_configs: [], truncated: false };
      },
      { postJson: postJson as unknown as EshuApiClient["postJson"] },
    );

    render(
      <MemoryRouter>
        <AuthGate client={client} onSuccess={onSuccess} />
      </MemoryRouter>,
    );

    fireEvent.change(await screen.findByLabelText(/setup token/i), {
      target: { value: "tok-0123456789abcdef0123456789abcdef" },
    });
    fireEvent.click(screen.getByRole("button", { name: /continue/i }));

    // Claim 409 with no active session routes to LoginPage with recovery notice.
    expect(await screen.findByText(/setup credentials were already claimed/i)).toBeInTheDocument();
    expect(client.getBrowserSession).toHaveBeenCalledTimes(1);

    // Operator signs in as owner -> resumes step 4 instead of calling onSuccess early.
    fireEvent.change(screen.getByLabelText(/^login$/i), { target: { value: "admin" } });
    fireEvent.change(screen.getByLabelText(/^password$/i), {
      target: { value: "strong-pass-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /^sign in$/i }));

    expect(await screen.findByText(/choose sign-in method/i)).toBeInTheDocument();
    expect(onSuccess).not.toHaveBeenCalled();

    // Finishing step 4 calls /setup/complete and then enters the console.
    fireEvent.click(screen.getByRole("button", { name: /finish setup/i }));
    await waitFor(() => expect(onSuccess).toHaveBeenCalledTimes(1));
    expect(postJson).toHaveBeenCalledWith("/api/v0/auth/setup/complete", {});
    expect(onSuccess.mock.calls[0][0].csrf_token).toBe("fresh-csrf");
  });

  it("offers Sign in to finish setup on 401 from /setup/complete and returns to step 4 after sign-in", async () => {
    const onSuccess = vi.fn<(session: BrowserSessionResponse) => void>();
    const staleSession: BrowserSessionResponse = {
      auth: { mode: "browser_session", tenant_id: "default", all_scopes: true },
      csrf_token: "stale-csrf",
    };
    const freshSession: BrowserSessionResponse = {
      auth: { mode: "browser_session", tenant_id: "default", all_scopes: true },
      csrf_token: "fresh-csrf",
    };
    let completeCalls = 0;
    const postJson = vi.fn(async (path: string) => {
      if (path === "/api/v0/auth/setup/complete") {
        completeCalls++;
        if (completeCalls === 1) throw new EshuApiHttpError(401);
        return { status: "completed", setup_completed_at: "2026-12-13T20:20:00Z" };
      }
      if (path === "/api/v0/auth/local/login") {
        return { status: "ok", ...freshSession };
      }
      throw new Error(`unexpected path ${path}`);
    });
    const client = makeClient(
      async (path) => {
        if (path === "/api/v0/auth/providers") {
          return { providers: [], local_login_offered: true, self_service_tokens_offered: true };
        }
        return { provider_configs: [], truncated: false };
      },
      { postJson: postJson as unknown as EshuApiClient["postJson"] },
    );

    render(
      <MemoryRouter>
        <AuthGate client={client} onSuccess={onSuccess} pendingSetupSession={staleSession} />
      </MemoryRouter>,
    );

    expect(await screen.findByText(/choose sign-in method/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /finish setup/i }));

    const signInBtn = await screen.findByRole("button", { name: /sign in to finish setup/i });
    fireEvent.click(signInBtn);

    expect(await screen.findByText("Sign in", { selector: "h1" })).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/^login$/i), { target: { value: "admin" } });
    fireEvent.change(screen.getByLabelText(/^password$/i), {
      target: { value: "strong-pass-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /^sign in$/i }));

    expect(await screen.findByText(/choose sign-in method/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /finish setup/i }));
    await waitFor(() => expect(onSuccess).toHaveBeenCalledTimes(1));
    expect(onSuccess.mock.calls[0][0].csrf_token).toBe("fresh-csrf");
  });

  it("preserves the mounted setup wizard and form input when a parent re-renders with a new client for the same baseUrl", async () => {
    const mk = () =>
      makeClient(async () => ({
        needs_setup: true,
        bootstrap_mode: "generated",
        claim_mode: "generated_credential",
      }));

    function ParentHarness(): React.JSX.Element {
      const [tick, setTick] = useState(0);
      return (
        <>
          <button type="button" onClick={() => setTick((n) => n + 1)}>
            Rerender parent {tick}
          </button>
          <AuthGate client={mk()} baseUrl="/eshu-api/" onSuccess={vi.fn()} />
        </>
      );
    }

    render(
      <MemoryRouter>
        <ParentHarness />
      </MemoryRouter>,
    );

    const inputBefore = (await screen.findByLabelText(/username/i)) as HTMLInputElement;
    fireEvent.change(inputBefore, { target: { value: "operator-1" } });
    expect(inputBefore.value).toBe("operator-1");

    fireEvent.click(screen.getByRole("button", { name: /rerender parent 0/i }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /rerender parent 1/i })).toBeInTheDocument(),
    );

    const inputAfter = screen.getByLabelText(/username/i) as HTMLInputElement;
    expect(inputAfter).toBe(inputBefore);
    expect(inputAfter.value).toBe("operator-1");
  });
});
