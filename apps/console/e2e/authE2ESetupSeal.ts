// authE2ESetupSeal.ts — setup-state, claim-mode, and permanent-seal helpers for
// the browser-auth E2E (#12776, epic #12773). GET /api/v0/auth/setup-state is
// public; once the wizard's step 4 calls POST /api/v0/auth/setup/complete the
// deployment records setup_completed_at and every pre-auth setup route answers
// 410 Gone — across `eshu admin reset-initial-credential`, and until an
// explicit `eshu admin reopen-setup --confirm` with ESHU_AUTH_SETUP_REOPEN=true.
import type { InitialCredential } from "./authE2ECredential.ts";

export type ClaimMode = "generated_credential" | "setup_token" | "sealed";

export interface SetupState {
  readonly needs_setup: boolean;
  readonly bootstrap_mode: string;
  readonly claim_mode: ClaimMode;
}

// SetupClaim is the proof the wizard's step 1 submits.
export type SetupClaim =
  | { readonly mode: "generated_credential"; readonly username: string; readonly password: string }
  | { readonly mode: "setup_token"; readonly setupToken: string };

const claimModes: readonly string[] = ["generated_credential", "setup_token", "sealed"];

// parseSetupState validates a setup-state body. It throws on any shape drift so
// a renamed field cannot silently turn a seal assertion into a vacuous pass.
export function parseSetupState(text: string): SetupState {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new Error("setup-state body is not valid JSON");
  }
  const record = parsed as Record<string, unknown> | null;
  if (
    record === null ||
    typeof record !== "object" ||
    typeof record.needs_setup !== "boolean" ||
    typeof record.bootstrap_mode !== "string" ||
    typeof record.claim_mode !== "string" ||
    !claimModes.includes(record.claim_mode)
  ) {
    throw new Error(`setup-state body has an unexpected shape: ${text.slice(0, 200)}`);
  }
  return {
    needs_setup: record.needs_setup,
    bootstrap_mode: record.bootstrap_mode,
    claim_mode: record.claim_mode as ClaimMode,
  };
}

export async function fetchSetupState(apiBase: string): Promise<SetupState> {
  const res = await fetch(`${apiBase}/api/v0/auth/setup-state`);
  if (res.status !== 200) {
    throw new Error(`GET /api/v0/auth/setup-state returned ${res.status}, expected 200`);
  }
  return parseSetupState(await res.text());
}

// assertSetupOpen proves the stack is waiting for first-run setup in the given
// claim mode (undefined accepts either open mode).
export function assertSetupOpen(state: SetupState, claimMode?: ClaimMode): string {
  if (!state.needs_setup || state.claim_mode === "sealed") {
    throw new Error(
      `expected first-run setup to be open, got needs_setup=${state.needs_setup} claim_mode=${state.claim_mode}`,
    );
  }
  if (claimMode !== undefined && state.claim_mode !== claimMode) {
    throw new Error(`expected claim_mode ${claimMode}, got ${state.claim_mode}`);
  }
  return `setup-state needs_setup=true claim_mode=${state.claim_mode}`;
}

// assertSetupSealed proves setup_completed_at is recorded: needs_setup=false
// with claim_mode "sealed".
export function assertSetupSealed(state: SetupState): string {
  if (state.needs_setup || state.claim_mode !== "sealed") {
    throw new Error(
      `expected sealed setup-state, got needs_setup=${state.needs_setup} claim_mode=${state.claim_mode}`,
    );
  }
  return "setup-state needs_setup=false claim_mode=sealed";
}

// resolveSetupClaim picks the step-1 proof from the deployment's advertised
// claim mode. A setup_token deployment REQUIRES the operator-known token
// (ESHU_E2E_SETUP_TOKEN, the same value the stack's ESHU_SETUP_TOKEN holds);
// a generated_credential deployment requires the CLI-retrieved credential. A
// missing prerequisite throws instead of silently choosing the other mode.
export function resolveSetupClaim(
  state: SetupState,
  setupToken: string,
  credential: InitialCredential | null,
): SetupClaim {
  if (state.claim_mode === "setup_token") {
    if (setupToken.trim().length === 0) {
      throw new Error(
        "stack advertises claim_mode=setup_token but ESHU_E2E_SETUP_TOKEN is not set for the harness",
      );
    }
    return { mode: "setup_token", setupToken: setupToken.trim() };
  }
  if (state.claim_mode === "generated_credential") {
    if (credential === null) {
      throw new Error(
        "stack advertises claim_mode=generated_credential but no credential was read",
      );
    }
    return {
      mode: "generated_credential",
      username: credential.username,
      password: credential.password,
    };
  }
  throw new Error(`cannot claim setup in claim_mode=${state.claim_mode}`);
}

// postStatus issues an unauthenticated JSON POST and returns only the status.
async function postStatus(
  apiBase: string,
  path: string,
  body: Record<string, unknown>,
): Promise<number> {
  const res = await fetch(`${apiBase}${path}`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  return res.status;
}

// assertSetupRoutesGone proves the three pre-auth setup mutations (claim,
// admin, mfa) all answer 410 Gone, so a sealed instance can never be
// re-claimed — with either a generated credential or a setup token body.
export async function assertSetupRoutesGone(apiBase: string): Promise<string> {
  const bodies: readonly [string, Record<string, unknown>][] = [
    ["/api/v0/auth/setup/claim", { username: "irrelevant", password: "irrelevant" }],
    [
      "/api/v0/auth/setup/admin",
      { username: "irrelevant", password: "irrelevant", new_password: "irrelevant-password-1" },
    ],
    ["/api/v0/auth/setup/mfa", { username: "irrelevant", password: "irrelevant" }],
    ["/api/v0/auth/setup/claim", { setup_token: "irrelevant" }],
  ];
  const wrong: string[] = [];
  for (const [path, body] of bodies) {
    const status = await postStatus(apiBase, path, body);
    if (status !== 410) {
      wrong.push(`${path}=${status}`);
    }
  }
  if (wrong.length > 0) {
    throw new Error(`expected 410 Gone from every sealed setup route, got ${wrong.join(", ")}`);
  }
  return "POST setup/claim, setup/admin, setup/mfa all return 410 Gone";
}
