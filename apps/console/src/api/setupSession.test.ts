// setupSession.test.ts — TDD tests for the first-run setup wizard API helpers
// (#4965, #12776, #12778). Verifies strict exclusive SetupProof wire bodies
// (generated credential vs setup_token), optional new_username + 409 conflict,
// defer_seal=true on step 3, and step 4 permanent seal.
import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import { EshuApiHttpError } from "./client";
import {
  claimSetup,
  completeSetup,
  completeSetupMFA,
  createSetupAdmin,
  getSetupState,
} from "./setupSession";
import type { SetupProof } from "./setupSession";

const generatedProof: SetupProof = {
  mode: "generated",
  username: "admin",
  password: "generated-pw",
};

const tokenProof: SetupProof = {
  mode: "setup_token",
  setupToken: "tok-0123456789abcdef0123456789abcdef",
};

function makeClient(overrides: Partial<EshuApiClient> = {}): EshuApiClient {
  return {
    getJson: vi.fn(),
    postJson: vi.fn(),
    ...overrides,
  } as unknown as EshuApiClient;
}

describe("getSetupState", () => {
  it("returns needs_setup, bootstrap_mode, and claim_mode", async () => {
    const client = makeClient({
      getJson: vi.fn(async () => ({
        needs_setup: true,
        bootstrap_mode: "generated",
        claim_mode: "setup_token",
      })) as unknown as EshuApiClient["getJson"],
    });
    const state = await getSetupState(client);
    expect(state).toEqual({
      needs_setup: true,
      bootstrap_mode: "generated",
      claim_mode: "setup_token",
    });
    expect(client.getJson).toHaveBeenCalledWith("/api/v0/auth/setup-state");
  });
});

describe("claimSetup", () => {
  it("posts username/password exclusively for generated mode", async () => {
    const client = makeClient({
      postJson: vi.fn(async () => ({ status: "claimed" })) as unknown as EshuApiClient["postJson"],
    });
    const result = await claimSetup(client, generatedProof);
    expect(result).toEqual({ status: "claimed" });
    expect(client.postJson).toHaveBeenCalledWith("/api/v0/auth/setup/claim", {
      username: "admin",
      password: "generated-pw",
    });
  });

  it("posts setup_token exclusively for setup_token mode", async () => {
    const client = makeClient({
      postJson: vi.fn(async () => ({ status: "claimed" })) as unknown as EshuApiClient["postJson"],
    });
    const result = await claimSetup(client, tokenProof);
    expect(result).toEqual({ status: "claimed" });
    expect(client.postJson).toHaveBeenCalledWith("/api/v0/auth/setup/claim", {
      setup_token: tokenProof.setupToken,
    });
  });

  it("maps 401 to invalid, 409 to conflict, 410 to gone, and rethrows 5xx", async () => {
    for (const [code, expected] of [
      [401, "invalid"],
      [409, "conflict"],
      [410, "gone"],
    ] as const) {
      const client = makeClient({
        postJson: vi.fn(async () => {
          throw new EshuApiHttpError(code);
        }),
      });
      expect(await claimSetup(client, generatedProof)).toEqual({ status: expected });
    }

    const errClient = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(500);
      }),
    });
    await expect(claimSetup(errClient, generatedProof)).rejects.toBeInstanceOf(EshuApiHttpError);
  });
});

describe("createSetupAdmin", () => {
  it("posts setup_token, new_username, and new_password", async () => {
    const client = makeClient({
      postJson: vi.fn(async () => ({
        status: "admin_created",
        tenant_id: "default",
        workspace_id: "default",
        username: "ops-owner",
      })) as unknown as EshuApiClient["postJson"],
    });
    const result = await createSetupAdmin(client, {
      proof: tokenProof,
      newUsername: "ops-owner",
      newPassword: "operator-chosen-password",
    });
    expect(result).toEqual({
      status: "admin_created",
      tenantId: "default",
      workspaceId: "default",
      username: "ops-owner",
    });
    expect(client.postJson).toHaveBeenCalledWith("/api/v0/auth/setup/admin", {
      setup_token: tokenProof.setupToken,
      new_username: "ops-owner",
      new_password: "operator-chosen-password",
    });
  });

  it("omits new_username when blank", async () => {
    const client = makeClient({
      postJson: vi.fn(async () => ({
        status: "admin_created",
        tenant_id: "default",
        workspace_id: "default",
      })) as unknown as EshuApiClient["postJson"],
    });
    await createSetupAdmin(client, {
      proof: generatedProof,
      newPassword: "operator-chosen-password",
    });
    expect(client.postJson).toHaveBeenCalledWith("/api/v0/auth/setup/admin", {
      username: "admin",
      password: "generated-pw",
      new_password: "operator-chosen-password",
    });
  });

  it("maps 409 to username_conflict, 400 to validation_error, 401 to invalid, 410 to gone", async () => {
    const conflictClient = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(409, {
          code: "http_409",
          message: "new_username is already in use",
        });
      }),
    });
    expect(
      await createSetupAdmin(conflictClient, {
        proof: generatedProof,
        newUsername: "taken",
        newPassword: "operator-chosen-password",
      }),
    ).toEqual({ status: "username_conflict" });

    const validationClient = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(400, {
          code: "invalid_argument",
          message: "new_password must be at least 12 characters",
        });
      }),
    });
    expect(
      await createSetupAdmin(validationClient, { proof: generatedProof, newPassword: "short" }),
    ).toEqual({
      status: "validation_error",
      message: "new_password must be at least 12 characters",
    });

    const invalidClient = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(401);
      }),
    });
    expect(
      await createSetupAdmin(invalidClient, { proof: generatedProof, newPassword: "x" }),
    ).toEqual({ status: "invalid" });

    const goneClient = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(410);
      }),
    });
    expect(await createSetupAdmin(goneClient, { proof: generatedProof, newPassword: "x" })).toEqual(
      { status: "gone" },
    );
  });
});

describe("completeSetupMFA", () => {
  it("sends defer_seal:true and returns mfa_enrolled with recovery codes and session", async () => {
    const client = makeClient({
      postJson: vi.fn(async () => ({
        status: "mfa_enrolled",
        recovery_codes: ["code-a", "code-b"],
        auth: {
          mode: "browser_session",
          tenant_id: "default",
          workspace_id: "default",
          all_scopes: true,
        },
        csrf_token: "csrf-tok",
      })) as unknown as EshuApiClient["postJson"],
    });
    const result = await completeSetupMFA(client, {
      proof: tokenProof,
      deferSeal: true,
    });
    expect(client.postJson).toHaveBeenCalledWith("/api/v0/auth/setup/mfa", {
      setup_token: tokenProof.setupToken,
      defer_seal: true,
    });
    expect(result.status).toBe("mfa_enrolled");
    if (result.status === "mfa_enrolled") {
      expect(result.recoveryCodes).toEqual(["code-a", "code-b"]);
      expect(result.session.auth.tenant_id).toBe("default");
      expect(result.session.csrf_token).toBe("csrf-tok");
    }
  });

  it("maps 401 to invalid, 409 to conflict, and 410 to gone", async () => {
    for (const [code, expected] of [
      [401, "invalid"],
      [409, "conflict"],
      [410, "gone"],
    ] as const) {
      const client = makeClient({
        postJson: vi.fn(async () => {
          throw new EshuApiHttpError(code);
        }),
      });
      expect(await completeSetupMFA(client, { proof: generatedProof, deferSeal: true })).toEqual({
        status: expected,
      });
    }
  });
});

describe("completeSetup", () => {
  it("POSTs empty object to /api/v0/auth/setup/complete and returns sealed", async () => {
    const client = makeClient({
      postJson: vi.fn(async () => ({
        status: "completed",
        setup_completed_at: "2026-12-13T20:00:00Z",
      })) as unknown as EshuApiClient["postJson"],
    });
    const result = await completeSetup(client);
    expect(client.postJson).toHaveBeenCalledWith("/api/v0/auth/setup/complete", {});
    expect(result).toEqual({
      status: "sealed",
      setupCompletedAt: "2026-12-13T20:00:00Z",
    });
  });

  it("maps 401/403/409/410 and rethrows 5xx", async () => {
    for (const [code, expected] of [
      [401, "unauthorized"],
      [403, "forbidden"],
      [409, "conflict"],
      [410, "gone"],
    ] as const) {
      const client = makeClient({
        postJson: vi.fn(async () => {
          throw new EshuApiHttpError(code);
        }),
      });
      expect(await completeSetup(client)).toEqual({ status: expected });
    }

    const errClient = makeClient({
      postJson: vi.fn(async () => {
        throw new EshuApiHttpError(500);
      }),
    });
    await expect(completeSetup(errClient)).rejects.toBeInstanceOf(EshuApiHttpError);
  });
});
