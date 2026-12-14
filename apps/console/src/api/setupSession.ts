// setupSession.ts — pure helpers for the first-run setup wizard (#4965, #12776, #12778).
// Mirrors authSession.ts's conventions: no DOM side-effects, discriminated
// result unions instead of throwing on expected auth outcomes, exact backend
// field names documented per call. Backend routes and shapes:
// go/internal/query/setup_handler.go, setup_mfa_handler.go, setup_requests.go,
// setup_types.go (SetupAdmissionContractVersion = "v1").
import type { BrowserSessionResponse, EshuApiClient } from "./client";
import { EshuApiHttpError } from "./client";

// SetupClaimMode mirrors go/internal/query/setup_handler.go SetupClaimMode* constants.
export type SetupClaimMode = "setup_token" | "generated_credential" | "sealed" | "";

// SetupStateResponse mirrors go/internal/query/setup_types.go SetupStateResponse.
export interface SetupStateResponse {
  readonly needs_setup: boolean;
  readonly bootstrap_mode: string;
  readonly claim_mode?: string;
}

// getSetupState fetches the public, pre-auth GET /api/v0/auth/setup-state.
// Callers should treat a fetch failure as "assume no setup needed" (fail
// toward the existing login surface, never toward an unexpected wizard).
export async function getSetupState(client: EshuApiClient): Promise<SetupStateResponse> {
  return client.getJson<SetupStateResponse>("/api/v0/auth/setup-state");
}

// SetupProof carries either the generated one-time bootstrap credential OR the
// operator-supplied ESHU_SETUP_TOKEN[_FILE] value. Every mutating setup step
// (steps 1–3) sends ONLY the fields for the active mode per strict JSON decoding.
export type SetupProof =
  | { readonly mode: "generated"; readonly username: string; readonly password: string }
  | { readonly mode: "setup_token"; readonly setupToken: string };

function setupProofBody(proof: SetupProof): Record<string, string> {
  if (proof.mode === "setup_token") {
    return { setup_token: proof.setupToken };
  }
  return {
    username: proof.username,
    password: proof.password,
  };
}

// ClaimSetupResult is a discriminated union of every claim outcome.
//   200 → { status: "claimed" }
//   401 → invalid/expired credential or setup token
//   409 → bootstrap credentials already consumed by step 3
//   410 → setup is no longer available (permanently sealed)
export type ClaimSetupResult =
  | { readonly status: "claimed" }
  | { readonly status: "invalid" }
  | { readonly status: "conflict" }
  | { readonly status: "gone" };

// claimSetup verifies the bootstrap credential or setup token without mutating
// any state (wizard step 1).
export async function claimSetup(
  client: EshuApiClient,
  proof: SetupProof,
): Promise<ClaimSetupResult> {
  try {
    await client.postJson("/api/v0/auth/setup/claim", setupProofBody(proof));
    return { status: "claimed" };
  } catch (e) {
    return { status: mapSetupHttpError(e) };
  }
}

// CreateSetupAdminOptions reproves the bootstrap credential or setup token,
// optionally renames the super-user login username, and sets the new password.
export interface CreateSetupAdminOptions {
  readonly proof: SetupProof;
  readonly newUsername?: string;
  readonly newPassword: string;
}

export type CreateSetupAdminResult =
  | {
      readonly status: "admin_created";
      readonly tenantId: string;
      readonly workspaceId: string;
      readonly username?: string;
    }
  | { readonly status: "username_conflict" }
  | { readonly status: "validation_error"; readonly message: string }
  | { readonly status: "invalid" }
  | { readonly status: "conflict" }
  | { readonly status: "gone" };

interface SetupAdminRawResponse {
  readonly status: string;
  readonly tenant_id: string;
  readonly workspace_id: string;
  readonly username?: string;
}

// createSetupAdmin replaces the bootstrap password (and optionally renames the
// super-user username) in wizard step 2. Field names: setup_requests.go
// setupAdminRequest (username/password OR setup_token, new_username, new_password).
export async function createSetupAdmin(
  client: EshuApiClient,
  opts: CreateSetupAdminOptions,
): Promise<CreateSetupAdminResult> {
  const body: Record<string, string> = {
    ...setupProofBody(opts.proof),
    new_password: opts.newPassword,
  };
  const newUsername = opts.newUsername?.trim() ?? "";
  if (newUsername.length > 0) {
    body["new_username"] = newUsername;
  }
  try {
    const raw = await client.postJson<SetupAdminRawResponse>("/api/v0/auth/setup/admin", body);
    return {
      status: "admin_created",
      tenantId: raw.tenant_id,
      workspaceId: raw.workspace_id,
      ...(raw.username ? { username: raw.username } : {}),
    };
  } catch (e) {
    if (e instanceof EshuApiHttpError) {
      if (e.status === 400) {
        return {
          status: "validation_error",
          message: e.error?.message ?? "Invalid super-user username or password.",
        };
      }
      if (e.status === 409) {
        if (e.error?.message.toLowerCase().includes("finalized")) {
          return { status: "conflict" };
        }
        return { status: "username_conflict" };
      }
    }
    return { status: mapSetupHttpError(e) };
  }
}

export interface CompleteSetupMFAOptions {
  readonly proof: SetupProof;
  readonly deferSeal?: boolean;
}

// CompleteSetupMFAResult carries the one-time plaintext recovery codes and a
// BrowserSessionResponse-shaped session so step 3 establishes the authenticated
// owner session (used for TOTP enrollment and step 4 provider setup / seal).
export type CompleteSetupMFAResult =
  | {
      readonly status: "completed" | "mfa_enrolled";
      readonly recoveryCodes: readonly string[];
      readonly session: BrowserSessionResponse;
    }
  | { readonly status: "invalid" }
  | { readonly status: "conflict" }
  | { readonly status: "gone" };

interface SetupCompleteRawResponse {
  readonly status: string;
  readonly recovery_codes: readonly string[];
  readonly auth: BrowserSessionResponse["auth"];
  readonly csrf_token?: string;
  readonly idle_expires_at?: string;
  readonly absolute_expires_at?: string;
}

// completeSetupMFA enrolls recovery codes and issues the authenticated owner
// session (wizard step 3). Passing deferSeal: true consumes the bootstrap
// credential while leaving POST /api/v0/auth/setup/complete open for step 4.
export async function completeSetupMFA(
  client: EshuApiClient,
  opts: CompleteSetupMFAOptions,
): Promise<CompleteSetupMFAResult> {
  const body: Record<string, unknown> = {
    ...setupProofBody(opts.proof),
  };
  if (opts.deferSeal) {
    body["defer_seal"] = true;
  }
  try {
    const raw = await client.postJson<SetupCompleteRawResponse>("/api/v0/auth/setup/mfa", body);
    const session: BrowserSessionResponse = {
      auth: raw.auth,
      ...(raw.csrf_token ? { csrf_token: raw.csrf_token } : {}),
      ...(raw.idle_expires_at ? { idle_expires_at: raw.idle_expires_at } : {}),
      ...(raw.absolute_expires_at ? { absolute_expires_at: raw.absolute_expires_at } : {}),
    };
    return {
      status: raw.status === "mfa_enrolled" ? "mfa_enrolled" : "completed",
      recoveryCodes: raw.recovery_codes,
      session,
    };
  } catch (e) {
    return { status: mapSetupHttpError(e) };
  }
}

export type CompleteSetupResult =
  | { readonly status: "sealed"; readonly setupCompletedAt: string }
  | { readonly status: "unauthorized" }
  | { readonly status: "forbidden" }
  | { readonly status: "conflict" }
  | { readonly status: "gone" };

interface SetupSealRawResponse {
  readonly status: string;
  readonly setup_completed_at: string;
}

// completeSetup calls POST /api/v0/auth/setup/complete with an authenticated
// owner session (wizard step 4) to permanently record setup_completed_at and
// seal every /api/v0/auth/setup/* route shut (#12776).
export async function completeSetup(client: EshuApiClient): Promise<CompleteSetupResult> {
  try {
    const raw = await client.postJson<SetupSealRawResponse>("/api/v0/auth/setup/complete", {});
    return {
      status: "sealed",
      setupCompletedAt: raw.setup_completed_at,
    };
  } catch (e) {
    if (e instanceof EshuApiHttpError) {
      if (e.status === 401) return { status: "unauthorized" };
      if (e.status === 403) return { status: "forbidden" };
      if (e.status === 409) return { status: "conflict" };
      if (e.status === 410) return { status: "gone" };
    }
    throw e;
  }
}

// mapSetupHttpError maps expected setup-route HTTP outcomes to their
// discriminated status strings and rethrows everything else (5xx, network,
// timeout) — never swallowed, matching authSession.ts's loginLocal.
function mapSetupHttpError(e: unknown): "invalid" | "conflict" | "gone" {
  if (e instanceof EshuApiHttpError) {
    if (e.status === 401) return "invalid";
    if (e.status === 409) return "conflict";
    if (e.status === 410) return "gone";
  }
  throw e;
}
