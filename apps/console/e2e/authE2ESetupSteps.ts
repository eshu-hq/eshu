// authE2ESetupSteps.ts — the first-run setup phase of the browser-auth E2E
// (#12776, #12778, epic #12773): claim, 4-step wizard, permanent seal,
// reset-initial-credential, and the explicit reopen proofs. Extracted from
// runAuthE2E.ts to keep that runner under the 500-line cap.
//
// Sequence and why it is ordered this way:
//   wizard -> sealed -> initial-credential consumed
//   -> reset-initial-credential (re-arms retrieval and rotates the password and
//      recovery code, but never clears setup_completed_at)
//   -> reopen refused twice (no ESHU_AUTH_SETUP_REOPEN; no --confirm)
//   -> reopen accepted (both) -> immediately re-sealed through the still-open
//      owner session so every later step sees a sealed deployment again.
import { resolve } from "node:path";
import type { Page } from "playwright";

import {
  assertReopenDenied,
  assertReopenSucceeded,
  reopenSetupArgs,
  resetInitialCredential,
  runAdminCli,
} from "./authE2EAdminCli.ts";
import { retrieveInitialCredential, type InitialCredential } from "./authE2ECredential.ts";
import { apiFetchInPage } from "./authE2EOidcFlow.ts";
import { runPreAuthLeakageProbe, type SecretProbe } from "./authE2ELeakage.ts";
import type { AuthE2ERunContext } from "./authE2ERunContext.ts";
import {
  assertFreshStackShowsSetupWizard,
  driveSetupWizard,
  expectedRecoveryCodeCount,
} from "./authE2ESetupWizard.ts";
import {
  assertSetupOpen,
  assertSetupRoutesGone,
  assertSetupSealed,
  fetchSetupState,
  resolveSetupClaim,
  type ClaimMode,
} from "./authE2ESetupSeal.ts";

// superUsername is the CUSTOM super-user login the wizard's step 2 renames the
// bootstrap owner to (the field defaults to "admin").
export const superUsername = "e2e-super-user";
// wizardNewPassword is the 12+ character replacement password step 2 submits.
export const wizardNewPassword = "E2E-auth-runner-P@ssw0rd-1";

export interface SetupPhaseResult {
  readonly claimMode: ClaimMode;
  // loginUsername/loginPassword/recoveryCode are the CURRENT break-glass local
  // login: reset-initial-credential rotated the password and recovery factor.
  readonly loginUsername: string;
  readonly loginPassword: string;
  readonly recoveryCode: string;
  // secrets are every plaintext value the phase handled, for the item-6
  // negative-leakage scan.
  readonly secrets: readonly SecretProbe[];
}

// runSetupPhase drives every setup step on the wizard `page` and returns the
// credentials and secrets later steps need.
export async function runSetupPhase(ctx: AuthE2ERunContext, page: Page): Promise<SetupPhaseResult> {
  const { step, apiBase, navTimeoutMs, screenshotsDir } = ctx;
  const secrets: SecretProbe[] = [];
  let claimMode: ClaimMode = "generated_credential";
  let credential: InitialCredential | null = null;

  await step("item1_setup_wizard_renders", async () => {
    await assertFreshStackShowsSetupWizard(page, ctx.baseUrl, navTimeoutMs);
    const state = await fetchSetupState(apiBase);
    claimMode = state.claim_mode;
    const open = assertSetupOpen(state);
    await page.screenshot({ path: resolve(screenshotsDir, "1-setup-wizard.png"), fullPage: true });
    return `SetupPage rendered with 4 steps and no #login-id field; ${open}`;
  });

  await step("item2_retrieve_initial_credential", async () => {
    if (claimMode === "setup_token") {
      return "claim_mode=setup_token: wizard claims with ESHU_SETUP_TOKEN, no generated credential read";
    }
    const retrieval = await retrieveInitialCredential(
      ctx.repoGoDir,
      ctx.cli.postgresDSN,
      ctx.cli.authSecretEncKey,
    );
    if (retrieval.status !== "available" || !retrieval.credential) {
      throw new Error(
        `eshu admin initial-credential unavailable on a fresh stack (${retrieval.failureReason ?? "credential_command_failed"})`,
      );
    }
    credential = retrieval.credential;
    secrets.push(
      { label: "bootstrap password", value: credential.password },
      { label: "bootstrap recovery code", value: credential.recoveryCode },
    );
    return "one-time bootstrap credential read through the eshu CLI";
  });

  let enrolledCodes: readonly string[] = [];
  await step("item2_wizard_four_steps_complete", async () => {
    const claim = resolveSetupClaim(
      { needs_setup: true, bootstrap_mode: "", claim_mode: claimMode },
      ctx.setupToken,
      credential,
    );
    if (claim.mode === "setup_token") {
      secrets.push({ label: "setup token", value: claim.setupToken });
    }
    const wizard = await driveSetupWizard(page, {
      claim,
      superUsername,
      newPassword: wizardNewPassword,
      navTimeoutMs,
    });
    enrolledCodes = wizard.recoveryCodes;
    secrets.push(
      { label: "wizard replacement password", value: wizardNewPassword },
      { label: "enrolled TOTP secret", value: wizard.totpSecret },
      ...wizard.recoveryCodes.map((value, index) => ({
        label: `enrolled recovery code ${index + 1}`,
        value,
      })),
    );
    await page.screenshot({ path: resolve(screenshotsDir, "2-dashboard.png"), fullPage: true });
    return `claimed via ${claim.mode}; super-user renamed to "${superUsername}"; ${expectedRecoveryCodeCount} recovery codes; TOTP enrolled via QR; sealed in step 4`;
  });

  await step("item2_setup_permanently_sealed", async () => {
    const sealed = assertSetupSealed(await fetchSetupState(apiBase));
    return `${sealed}; ${enrolledCodes.length} recovery codes consumed into the factor`;
  });

  await step("item2_credential_consumed", async () => {
    if (claimMode === "setup_token") {
      const status = await postSetupTokenClaim(apiBase, ctx.setupToken);
      if (status !== 410) {
        throw new Error(`the sealed deployment still answered ${status} to its setup token`);
      }
      return "ESHU_SETUP_TOKEN no longer claims: POST /api/v0/auth/setup/claim returns 410 Gone";
    }
    const retrieval = await retrieveInitialCredential(
      ctx.repoGoDir,
      ctx.cli.postgresDSN,
      ctx.cli.authSecretEncKey,
    );
    if (retrieval.status === "error") {
      throw new Error(
        `eshu admin initial-credential consumption check failed (${retrieval.failureReason ?? "credential_command_failed"})`,
      );
    }
    if (retrieval.credential) {
      throw new Error("eshu admin initial-credential still returns a value after setup completed");
    }
    return "second retrieval correctly reports credential_unavailable";
  });

  await step("item2_setup_routes_gone", () => assertSetupRoutesGone(apiBase));

  let loginPassword = wizardNewPassword;
  let recoveryCode = enrolledCodes[0] ?? "";
  await step("item2_reset_initial_credential_keeps_seal", async () => {
    const reset = await resetInitialCredential(ctx.cli, superUsername);
    if (reset.username !== superUsername) {
      throw new Error("reset-initial-credential did not carry the renamed super-user username");
    }
    loginPassword = reset.password;
    recoveryCode = reset.recoveryCode;
    secrets.push(
      { label: "reset-initial-credential password", value: reset.password },
      { label: "reset-initial-credential recovery code", value: reset.recoveryCode },
    );
    const sealed = assertSetupSealed(await fetchSetupState(apiBase));
    const gone = await assertSetupRoutesGone(apiBase);
    return `reset rotated the break-glass password and recovery code; ${sealed}; ${gone}`;
  });

  await step("item2_reopen_refused_without_env_guard", async () => {
    const result = await runAdminCli(ctx.cli, reopenSetupArgs(true), false);
    const refused = assertReopenDenied(result, "--confirm without ESHU_AUTH_SETUP_REOPEN");
    return `${refused}; ${assertSetupSealed(await fetchSetupState(apiBase))}`;
  });

  await step("item2_reopen_refused_without_confirm", async () => {
    const result = await runAdminCli(ctx.cli, reopenSetupArgs(false), true);
    const refused = assertReopenDenied(result, "ESHU_AUTH_SETUP_REOPEN=true without --confirm");
    return `${refused}; ${assertSetupSealed(await fetchSetupState(apiBase))}`;
  });

  await step("item2_reopen_accepted_then_resealed", async () => {
    const result = await runAdminCli(ctx.cli, reopenSetupArgs(true), true);
    const accepted = assertReopenSucceeded(result);
    const open = assertSetupOpen(await fetchSetupState(apiBase));
    // Re-seal through the still-open owner session: POST /api/v0/auth/setup/
    // complete is the authenticated step-4 call, so no second wizard run (and no
    // second claim credential) is needed to restore the sealed deployment.
    const reseal = await apiFetchInPage(page, "POST", "/api/v0/auth/setup/complete", {});
    if (reseal.status !== 200) {
      throw new Error(
        `re-seal through the owner session returned ${reseal.status}: ${reseal.text.slice(0, 200)}`,
      );
    }
    const sealed = assertSetupSealed(await fetchSetupState(apiBase));
    return `${accepted}; ${open}; owner session re-sealed it; ${sealed}`;
  });

  await step("item2_pre_auth_surfaces_allowlisted", async () => {
    const probes: SecretProbe[] = secrets.filter((secret) => secret.value.trim().length > 0);
    return runPreAuthLeakageProbe({ apiBase, probes });
  });

  return {
    claimMode,
    loginUsername: superUsername,
    loginPassword,
    recoveryCode,
    secrets,
  };
}

async function postSetupTokenClaim(apiBase: string, setupToken: string): Promise<number> {
  const res = await fetch(`${apiBase}/api/v0/auth/setup/claim`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ setup_token: setupToken }),
  });
  return res.status;
}
