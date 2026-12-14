// LoginPage.rotate.test.tsx — TDD tests for LoginPage must_change_password
// inline rotation flow (#12778).
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it, vi } from "vitest";

import { LoginPage } from "./LoginPage";
import type { BrowserSessionResponse, EshuApiClient } from "../api/client";

const mockSessionRaw = {
  status: "authenticated",
  auth: {
    mode: "browser_session",
    tenant_id: "default",
    workspace_id: "default",
    all_scopes: true,
  },
  csrf_token: "csrf-tok",
};

function makeClient(postJson: EshuApiClient["postJson"]): EshuApiClient {
  return {
    postJson,
    getJson: vi.fn(async () => ({
      providers: [],
      local_login_offered: true,
      self_service_tokens_offered: true,
    })),
    logoutBrowserSession: vi.fn(async () => undefined),
    getBrowserSession: vi.fn(async () => mockSessionRaw),
  } as unknown as EshuApiClient;
}

describe("LoginPage — must_change_password inline rotation (#12778)", () => {
  it("validates length/confirmation and calls POST /api/v0/auth/local/password/rotate to complete sign-in", async () => {
    const postJson = vi
      .fn()
      .mockResolvedValueOnce({ status: "must_change_password" })
      .mockResolvedValueOnce(mockSessionRaw) as unknown as EshuApiClient["postJson"];
    const onSuccess = vi.fn<(s: BrowserSessionResponse) => void>();

    render(
      <MemoryRouter>
        <LoginPage client={makeClient(postJson)} onSuccess={onSuccess} />
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText(/login/i), { target: { value: "admin" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "temp-bootstrap-pw" } });
    fireEvent.click(screen.getByRole("button", { name: /^sign in$/i }));

    const newPw = await screen.findByLabelText(/^new password$/i);
    const confirmPw = screen.getByLabelText(/confirm new password/i);

    // Too short (< 12 chars) is blocked client-side before calling rotate.
    fireEvent.change(newPw, { target: { value: "short" } });
    fireEvent.change(confirmPw, { target: { value: "short" } });
    fireEvent.click(screen.getByRole("button", { name: /update password/i }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/at least 12 characters/i);
    expect(postJson).toHaveBeenCalledTimes(1);

    // Mismatch is blocked client-side.
    fireEvent.change(newPw, { target: { value: "strong-new-password-1" } });
    fireEvent.change(confirmPw, { target: { value: "strong-new-password-2" } });
    fireEvent.click(screen.getByRole("button", { name: /update password/i }));
    expect(await screen.findByRole("alert")).toHaveTextContent(/do not match/i);
    expect(postJson).toHaveBeenCalledTimes(1);

    // Valid rotation completes login and invokes onSuccess(session).
    fireEvent.change(confirmPw, { target: { value: "strong-new-password-1" } });
    fireEvent.click(screen.getByRole("button", { name: /update password/i }));

    await waitFor(() =>
      expect(postJson).toHaveBeenLastCalledWith("/api/v0/auth/local/password/rotate", {
        login_id: "admin",
        current_password: "temp-bootstrap-pw",
        new_password: "strong-new-password-1",
      }),
    );
    expect(onSuccess).toHaveBeenCalledTimes(1);
    expect(onSuccess.mock.calls[0][0].auth.tenant_id).toBe("default");
  });

  it("reveals the MFA input if rotate returns 202 mfa_required and retries with totp_code", async () => {
    const postJson = vi
      .fn()
      .mockResolvedValueOnce({ status: "must_change_password" })
      .mockResolvedValueOnce({ status: "mfa_required" })
      .mockResolvedValueOnce(mockSessionRaw) as unknown as EshuApiClient["postJson"];
    const onSuccess = vi.fn();

    render(
      <MemoryRouter>
        <LoginPage client={makeClient(postJson)} onSuccess={onSuccess} />
      </MemoryRouter>,
    );

    fireEvent.change(screen.getByLabelText(/login/i), { target: { value: "admin" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "temp-pw" } });
    fireEvent.click(screen.getByRole("button", { name: /^sign in$/i }));

    fireEvent.change(await screen.findByLabelText(/^new password$/i), {
      target: { value: "rotated-password-123" },
    });
    fireEvent.change(screen.getByLabelText(/confirm new password/i), {
      target: { value: "rotated-password-123" },
    });
    fireEvent.click(screen.getByRole("button", { name: /update password/i }));

    const mfaInput = await screen.findByLabelText(/authenticator code or recovery code/i);
    fireEvent.change(mfaInput, { target: { value: "123456" } });
    fireEvent.click(screen.getByRole("button", { name: /update password/i }));

    await waitFor(() =>
      expect(postJson).toHaveBeenLastCalledWith("/api/v0/auth/local/password/rotate", {
        login_id: "admin",
        current_password: "temp-pw",
        new_password: "rotated-password-123",
        totp_code: "123456",
      }),
    );
    expect(onSuccess).toHaveBeenCalledTimes(1);
  });
});
