// Browser-auth E2E runner (issue #4971 phase 2, epic #4962 closer).
//
// Drives a REAL browser through the console's first-run setup wizard and
// the require_sso guardrail against a freshly booted, zero-corpus
// docker-compose.e2e.yaml stack (compose/docker-compose.e2e.yaml under
// $ESHU_DEPLOY_CHECKOUT, moved there under #8871; see
// https://github.com/eshu-hq/eshu-deploy/blob/main/docs/run-locally/docker-compose.md#sso-auth-e2e-stack).
// Unlike
// e2e/runConsoleLiveE2E.ts (pre-shared API key against a corpus-bearing
// stack), this authenticates like a real first-boot operator: no local
// identities exist yet, so it recovers the one-time admin credential from
// Postgres via the `eshu` CLI (authE2ECredential.ts) and drives the browser
// session that results from claiming it.
//
// Stack lifecycle: this runner does NOT start or stop the Compose stack.
// scripts/run-auth-e2e.sh owns `up --wait`/`down -v` around it, going one
// step further than run-console-live-e2e.sh's "gate does not manage Docker"
// convention: since zero identities matter here, the wrapper always brings
// up a FRESH stack and always tears it down. Console-reachability decision:
// see authE2EDevServer.ts's header comment.
//
// Acceptance coverage (epic #12773 refresh): the 4-step first-run wizard
// (claim by generated credential or ESHU_SETUP_TOKEN, editable super-user,
// TOTP QR + 10 recovery codes, sign-in choice), the permanent setup_completed_at
// seal across reset-initial-credential, the explicit reopen-setup opt-in,
// declarative-file reconciliation or local-user fallback, branded default-tenant
// SSO login on `/`, DB-backed owner SSO super-user RBAC, caller-bound
// Profile/Admin reads, require_sso, local MFA/password flows, and negative
// secret-leakage proof. Step bodies live in the extracted authE2E modules.
//
// Optional harness inputs (the stack itself is booted by run-auth-e2e.sh):
//   ESHU_E2E_SETUP_TOKEN        the stack's ESHU_SETUP_TOKEN, required only when
//                               the stack advertises claim_mode=setup_token.
//   ESHU_E2E_DECLARATIVE_FILE   path to the ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE
//                               document the stack booted with; unset asserts the
//                               local-user fallback instead.
//   ESHU_E2E_DECLARATIVE_LIVE_OIDC
//                               set to "true" only when the declared OIDC issuer
//                               points at a live TLS IdP so the runner also
//                               completes a browser OIDC round trip against it.
// A CI job (frontend.yml's auth-sso-e2e) runs this gate on a fresh stack.
import { mkdir, rm, writeFile } from "node:fs/promises";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { chromium, type Browser } from "playwright";

import { buildPostgresDSN, e2eDefaultAuthSecretEncKey } from "./authE2ECredential.ts";
import { loadDeclarativeFile, type DeclarativeFile } from "./authE2EDeclarative.ts";
import {
  startAuthE2EDevServer,
  stopAuthE2EDevServer,
  type AuthE2EDevServer,
} from "./authE2EDevServer.ts";
import { runLeakageScan, type SecretProbe } from "./authE2ELeakage.ts";
import {
  assertMustChangePasswordLogin,
  assertNoFactorMemberMfaRequired,
  assertRotateClearsMustChangeAndRecoveryLoginWorks,
  assertTotpLoginRejectsInvalidCode,
  assertTotpLoginSucceeds,
  provisionLocalMemberFlows,
  seedMustChangePassword,
  setRequireMfaForAllUsers,
  type ProvisionedLocalMembers,
} from "./authE2ELocalMemberFlow.ts";
import { apiFetchInPage, chromiumLaunchArgs } from "./authE2EOidcFlow.ts";
import {
  assertBreakglassLocalLoginStillWorks,
  assertGuardrailRejectsPrematureEnable,
  assertLoginHidesLocalForm,
  assertPreexistingLocalSessionRevoked,
  completeAdminSSOLoginPrecondition,
  enableRequireSSO,
} from "./authE2ERequireSSOFlow.ts";
import type { AuthE2ERunContext } from "./authE2ERunContext.ts";
import { runSetupPhase } from "./authE2ESetupSteps.ts";
import {
  expectedLoginButtons,
  memberClientSecret,
  ownerClientSecret,
  runDeclaredOwnerLogin,
  runDeclarativeProof,
  runProviderSetup,
  runSsoSessionSteps,
} from "./authE2ESsoSteps.ts";
import { recordAuthE2EStep, type StepResult } from "./authE2EStepRecorder.ts";
import { runSessionSurfaceProofSteps } from "./authE2ESurfaceSteps.ts";

const here = dirname(fileURLToPath(import.meta.url));
const consoleDir = resolve(here, "..");
const repoRoot = resolve(consoleDir, "..", "..");
const repoGoDir = resolve(repoRoot, "go");
const artifactsDir = resolve(repoRoot, "e2e-artifacts");
const screenshotsDir = resolve(artifactsDir, "auth-e2e-screenshots");
const reportPath = resolve(artifactsDir, "auth-e2e-report.json");

const apiBase = (process.env.ESHU_E2E_API_BASE ?? "http://127.0.0.1:28080").trim();
const composeProject = (process.env.ESHU_E2E_PROJECT_NAME ?? "eshu-e2e-auth").trim();
const postgresDSN =
  (process.env.ESHU_E2E_POSTGRES_DSN ?? "").trim() ||
  buildPostgresDSN({
    host: (process.env.ESHU_E2E_POSTGRES_HOST ?? "127.0.0.1").trim(),
    port: (process.env.ESHU_E2E_POSTGRES_PORT ?? "28432").trim(),
    password: (process.env.ESHU_E2E_POSTGRES_PASSWORD ?? "change-me").trim(),
    database: "eshu",
  });
const authSecretEncKey =
  (process.env.ESHU_AUTH_SECRET_ENC_KEY ?? "").trim() || e2eDefaultAuthSecretEncKey;
// A distinct port from the live corpus gate (5180); the mock-mode per-page
// harness takes a free port, so all three can run concurrently on one machine.
// Fixed (not dynamically discovered): apps/console/e2e/fixtures/
// oidc-static-config.json hardcodes this exact port in its redirect_url, so
// changing it here requires updating that file too (see its provider's
// redirect_url comment and docker-compose.e2e.yaml's ESHU_AUTH_OIDC_CONFIG_FILE
// comment for why the redirect URI must be a fixed, absolute, host-reachable
// URL rather than a runtime-discovered one).
const devServerPort = 5185;
const navTimeoutMs = 30000;
const mockOidcPort = (process.env.ESHU_E2E_MOCK_OIDC_PORT ?? "28090").trim();
const mockOidcAdminPort = (process.env.ESHU_E2E_MOCK_OIDC_ADMIN_PORT ?? "28091").trim();
const setupToken = (process.env.ESHU_E2E_SETUP_TOKEN ?? "").trim();
const declarativeFilePath = (process.env.ESHU_E2E_DECLARATIVE_FILE ?? "").trim();
const declaredLiveOidc =
  (process.env.ESHU_E2E_DECLARATIVE_LIVE_OIDC ?? "").trim().toLowerCase() === "true";
// declarativeSecret is the content of fixtures/declarative-client-secret, the
// *_file secret the declared providers reference; it must never leak.
const declarativeSecret = "unused-declarative-provider-secret-e2e";

const results: StepResult[] = [];
const step = (id: string, fn: () => Promise<string>): Promise<void> =>
  recordAuthE2EStep(results, id, fn);

// adminStaticProviderId is the env/file-backed provider with NO DB row (see
// authE2EOidcFlow.ts's header comment for why it is driven by direct URL).
const adminStaticProviderId = "pc_e2e_admin_static";

export async function runAuthE2E(): Promise<number> {
  const runStart = Date.now();
  await rm(screenshotsDir, { recursive: true, force: true });
  await rm(reportPath, { force: true });
  await mkdir(screenshotsDir, { recursive: true });

  process.stdout.write(`auth-e2e: api base ${apiBase}\n`);

  let devServer: AuthE2EDevServer | undefined;
  let browser: Browser | undefined;
  try {
    // A configured but unreadable declarative file fails the run closed: the
    // harness must never silently downgrade to the local-user fallback proof.
    const declaredFile: DeclarativeFile | null =
      declarativeFilePath === "" ? null : await loadDeclarativeFile(declarativeFilePath);
    devServer = await startAuthE2EDevServer(repoRoot, apiBase, devServerPort);
    // --host-resolver-rules lets this one Chromium process resolve the two
    // Compose-network-only mock IdP hostnames to their host-published ports —
    // see authE2EOidcFlow.ts's chromiumLaunchArgs doc comment.
    browser = await chromium.launch({ args: chromiumLaunchArgs(mockOidcPort, mockOidcAdminPort) });
    const baseUrl = devServer.baseUrl;
    // baseURL lets every relative page.goto("/admin"), page.goto("/"), etc.
    // resolve against the dev server's own origin without repeating it.
    const context = await browser.newContext({ baseURL: baseUrl });
    const page = await context.newPage();

    const ctx: AuthE2ERunContext = {
      step,
      browser,
      baseUrl,
      apiBase,
      navTimeoutMs,
      screenshotsDir,
      repoRoot,
      repoGoDir,
      composeProject,
      cli: {
        eshuBinary: process.env.ESHU_E2E_ESHU_BINARY ?? "",
        repoGoDir,
        postgresDSN,
        authSecretEncKey,
      },
      setupToken,
      declaredFile,
      declaredLiveOidc,
    };

    // items 1-2: 4-step wizard, permanent seal, reset and reopen proofs.
    const setup = await runSetupPhase(ctx, page);

    await runSessionSurfaceProofSteps(step, page, navTimeoutMs);

    await step("item5_guardrail_rejects_premature_enable", () =>
      assertGuardrailRejectsPrematureEnable(page),
    );

    // item 10: declarative reconciliation or local-user fallback, BEFORE any UI
    // provider exists so the "no providers" half is attributable.
    await runDeclarativeProof(ctx, page);

    // items 3-4: branded DB-backed providers, buttons on `/`, member (developer)
    // and owner (super-user) SSO sessions.
    await runProviderSetup(ctx, page);
    const { memberContext, ownerContext } = await runSsoSessionSteps(ctx);
    await runDeclaredOwnerLogin(ctx);

    // items 7-9 (#5073): 3 LOCAL member flows (#5001/#4986/#4976). Must run
    // HERE, after item4 / before item5's require_sso=true flip (which would
    // 403 every non-admin local login) — see authE2ELocalMemberFlow.ts.
    const localCtx = { browser, baseUrl, navTimeoutMs };
    let localMembers: ProvisionedLocalMembers | undefined;
    await step("item7_flowA_provisioned_and_mfa_required", async () => {
      localMembers = await provisionLocalMemberFlows(repoRoot, composeProject, localCtx);
      const flip = await setRequireMfaForAllUsers(page);
      const blocked = await assertNoFactorMemberMfaRequired(localCtx, localMembers.flowA);
      return `${localMembers.detail}; ${flip}; ${blocked}`;
    });
    await step("item8_flowB_totp_login", async () => {
      const ok = await assertTotpLoginSucceeds(localCtx, localMembers!.flowB);
      const rejected = await assertTotpLoginRejectsInvalidCode(localCtx, localMembers!.flowB);
      return `${ok}; ${rejected}`;
    });
    await step("item9_flowC_must_change_seed_login_and_rotate", async () => {
      const flowC = localMembers!.flowC;
      const seeded = await seedMustChangePassword(repoRoot, composeProject, flowC.loginId);
      const blocked = await assertMustChangePasswordLogin(localCtx, flowC);
      const rotated = await assertRotateClearsMustChangeAndRecoveryLoginWorks(
        localCtx,
        flowC,
        "E2E-local-member-c-rotated-P@ssw0rd-2",
      );
      return `${seeded}; ${blocked}; ${rotated}`;
    });

    // item 5 (completing the break-glass half): an SSO login through the
    // env/file-backed admin provider, in a fresh context — no DB row exists for
    // it (see authE2EOidcFlow.ts's header comment). It resolves to AllScopes
    // purely through ESHU_AUTH_OIDC_CONFIG_FILE's role_grants, recording the
    // guardrail's SSO-admin-proof precondition. The require_sso flip itself runs
    // on the DB-backed OWNER session item4b opened, so the flip is also proven
    // to be administrable by a DB-backed SSO super-user.
    await step("item5_precondition_admin_sso_login", async () => {
      const { context: envContext, detail } = await completeAdminSSOLoginPrecondition(
        browser!,
        baseUrl,
        adminStaticProviderId,
      );
      await envContext.close();
      return detail;
    });

    await step("item5_enable_require_sso", () => enableRequireSSO(ownerContext.pages()[0]!));

    // Proves issue #5002: the flip must revoke the wizard admin's still-open,
    // pre-existing local session (subject_class='local_user').
    await step("item5_require_sso_flip_revokes_preexisting_local_session", () =>
      assertPreexistingLocalSessionRevoked(page),
    );

    await step("item5_login_hides_local_form_but_keeps_branded_buttons", () =>
      assertLoginHidesLocalForm(
        browser!,
        baseUrl,
        navTimeoutMs,
        screenshotsDir,
        expectedLoginButtons(ctx),
      ),
    );

    // The break-glass login uses the credentials reset-initial-credential issued
    // (setup.loginPassword / setup.recoveryCode), not the wizard's original ones.
    await step("item5_local_breakglass_still_works", () =>
      assertBreakglassLocalLoginStillWorks(
        browser!,
        baseUrl,
        navTimeoutMs,
        screenshotsDir,
        setup.loginUsername,
        setup.loginPassword,
        setup.recoveryCode,
        expectedLoginButtons(ctx),
      ),
    );

    // item 6: negative-leakage scan, run while the member and owner SSO
    // sessions are still open so both dashboards' DOM can be read. adminPage is
    // the owner SSO session (subject_class='external_oidc_user'), NOT the wizard
    // `page` (a local_user session the item5 flip revoked; issue #5002 P2).
    // runLeakageScan itself asserts every admin read returns 200.
    await step("item6_no_secret_leakage", async () => {
      const probes: SecretProbe[] = [
        ...setup.secrets,
        { label: "member provider client secret", value: memberClientSecret },
        { label: "owner provider client secret", value: ownerClientSecret },
        {
          label: "admin static provider client secret",
          value: "unused-static-provider-secret-e2e",
        },
        ...(declaredFile === null
          ? []
          : [{ label: "declarative provider client secret", value: declarativeSecret }]),
      ];
      return runLeakageScan({
        adminPage: ownerContext.pages()[0]!,
        memberPage: memberContext.pages()[0]!,
        apiFetchInPage,
        apiBase,
        repoRoot,
        project: composeProject,
        probes,
        requireBootstrapBanner: setup.claimMode !== "setup_token",
      });
    });

    await memberContext.close();
    await ownerContext.close();

    const failed = results.filter((r) => r.status === "fail");
    const totalMs = Date.now() - runStart;
    await writeFile(reportPath, JSON.stringify({ apiBase, totalMs, results }, null, 2), "utf8");
    process.stdout.write(
      `auth-e2e: ${results.length - failed.length}/${results.length} steps passed in ${totalMs}ms; report ${reportPath}\n`,
    );
    return failed.length > 0 ? 1 : 0;
  } finally {
    if (browser) {
      await browser.close().catch(() => undefined);
    }
    if (devServer) {
      await stopAuthE2EDevServer(devServer);
    }
  }
}
