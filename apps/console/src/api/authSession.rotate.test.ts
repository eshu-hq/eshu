// authSession.rotate.test.ts — TDD tests for rotateLocalPassword (#12778).
import { describe, expect, it, vi } from "vitest";

import { rotateLocalPassword } from "./authSession";
import type { RotateLocalPasswordResult } from "./authSession";
import type { EshuApiClient } from "./client";
import { EshuApiHttpError } from "./client";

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

function makeClient(overrides: Partial<EshuApiClient> = {}): EshuApiClient {
  return {
    postJson: vi.fn(async () => mockSessionRaw),
    ...overrides,
  } as unknown as EshuApiClient;
}

describe("rotateLocalPassword", () => {
  it("POSTs login_id, current_password, new_password to /api/v0/auth/local/password/rotate and returns ok", async () => {
    const client = makeClient();
    const result = await rotateLocalPassword(client, {
      login: "admin",
      currentPassword: "old-password",
      newPassword: "new-strong-password-123",
    });
    expect(client.postJson).toHaveBeenCalledWith("/api/v0/auth/local/password/rotate", {
      login_id: "admin",
      current_password: "old-password",
      new_password: "new-strong-password-123",
    });
    expect(result.status).toBe("ok");
  });

  it("classifies 6-digit mfaCode as totp_code and non-6-digit as recovery_code", async () => {
    const client = makeClient();
    await rotateLocalPassword(client, {
      login: "admin",
      currentPassword: "old",
      newPassword: "new-strong-password-123",
      mfaCode: "654321",
    });
    expect(client.postJson).toHaveBeenLastCalledWith("/api/v0/auth/local/password/rotate", {
      login_id: "admin",
      current_password: "old",
      new_password: "new-strong-password-123",
      totp_code: "654321",
    });

    await rotateLocalPassword(client, {
      login: "admin",
      currentPassword: "old",
      newPassword: "new-strong-password-123",
      mfaCode: "RECOV-01",
    });
    expect(client.postJson).toHaveBeenLastCalledWith("/api/v0/auth/local/password/rotate", {
      login_id: "admin",
      current_password: "old",
      new_password: "new-strong-password-123",
      recovery_code: "RECOV-01",
    });
  });

  it("maps 202 mfa_required, 400 invalid_password, 401, 403, 423, and rethrows 5xx", async () => {
    const mfaClient = makeClient({
      postJson: vi.fn(async () => ({
        status: "mfa_required",
      })) as unknown as EshuApiClient["postJson"],
    });
    expect(
      await rotateLocalPassword(mfaClient, { login: "a", currentPassword: "b", newPassword: "c" }),
    ).toEqual<RotateLocalPasswordResult>({ status: "mfa_required" });

    const badPwClient = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(400, { code: "invalid_argument", message: "password too weak" });
      }),
    });
    expect(
      await rotateLocalPassword(badPwClient, {
        login: "a",
        currentPassword: "b",
        newPassword: "c",
      }),
    ).toEqual<RotateLocalPasswordResult>({
      status: "invalid_password",
      message: "password too weak",
    });

    for (const [code, expected] of [
      [401, "invalid"],
      [403, "disabled"],
      [423, "locked"],
    ] as const) {
      const errClient = makeClient({
        postJson: vi.fn(async () => {
          throw new EshuApiHttpError(code);
        }),
      });
      expect(
        await rotateLocalPassword(errClient, {
          login: "a",
          currentPassword: "b",
          newPassword: "c",
        }),
      ).toEqual({ status: expected });
    }

    const srvClient = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(500);
      }),
    });
    await expect(
      rotateLocalPassword(srvClient, { login: "a", currentPassword: "b", newPassword: "c" }),
    ).rejects.toThrow(EshuApiHttpError);
  });
});
