// First-run setup-phase helpers for the auth E2E (issue #4971, #12776, #12778).
// They drive and assert the 4-step wizard a real operator walks through:
//   1. Claim      — one-time generated credential OR ESHU_SETUP_TOKEN
//   2. Super-user — editable super-user username + 12+ character password
//   3. Secure     — authenticated owner session (defer_seal=true), TOTP QR
//                   enrollment, 10 one-time recovery codes
//   4. Sign-in    — Local users only (default), GitHub or Okta; finishing calls
//                   POST /api/v0/auth/setup/complete, the permanent seal.
// Selectors mirror apps/console/src/pages/SetupPage.tsx, SetupSteps.tsx,
// SetupMFAStep.tsx, SetupIdPStep.tsx and TOTPEnrollmentControl.tsx.
import type { Page } from "playwright";

import type { SetupClaim } from "./authE2ESetupSeal.ts";
import { generateTotpCode } from "./totpCode.ts";

export const expectedRecoveryCodeCount = 10;
const stepTitles = ["Claim", "Super-user", "Secure", "Sign-in"] as const;

// assertFreshStackShowsSetupWizard proves a zero-identity stack renders the
// SetupPage (not a dead-end LoginPage) on first navigation, shows all four
// wizard steps, and seeds the console environment with the dev server's OWN
// absolute origin + "/eshu-api". That absolute apiBaseUrl matters because
// oidcRedirectUri()/samlAcsUrl() (apps/console/src/api/adminProviderConfig.ts)
// derive the OIDC/SAML redirect URIs registered with a provider from it, and
// those become literal `Location:` redirect targets a real browser navigates
// to. A relative "/eshu-api/..." redirect_uri would resolve against the IdP's
// OWN origin once the mock IdP 302s the browser there, landing on the wrong
// host. Absolute is what the real browser OIDC round trips need.
export async function assertFreshStackShowsSetupWizard(
  page: Page,
  baseUrl: string,
  navTimeoutMs: number,
): Promise<void> {
  await page.addInitScript(
    ([base]: readonly string[]) => {
      window.localStorage.setItem(
        "eshu.console.environment",
        JSON.stringify({ mode: "private", apiBaseUrl: base, recentApiBaseUrls: [base] }),
      );
    },
    [`${baseUrl}/eshu-api`],
  );
  await page.goto(baseUrl, { waitUntil: "domcontentloaded", timeout: navTimeoutMs });
  await page.waitForSelector(".setup-card", { timeout: navTimeoutMs });
  const loginFieldCount = await page.locator("#login-id").count();
  if (loginFieldCount !== 0) {
    throw new Error(
      "LoginPage's #login-id field is present alongside SetupPage — dead-end login form",
    );
  }
  const titles = (await page.locator("ol.stepper .step-t").allTextContents()).map((t) => t.trim());
  if (titles.join("|") !== stepTitles.join("|")) {
    throw new Error(
      `setup stepper shows [${titles.join(", ")}], expected [${stepTitles.join(", ")}]`,
    );
  }
}

export interface SetupWizardOptions {
  readonly claim: SetupClaim;
  // superUsername is the CUSTOM super-user login chosen in step 2 (the field
  // defaults to "admin" and is editable; see assertSuperUserUsernameEditable).
  readonly superUsername: string;
  readonly newPassword: string;
  readonly navTimeoutMs: number;
  // enrollTotp defaults to true: step 3's authenticator-app enrollment is
  // optional in the product, but the runner proves it. Retained-stack callers
  // that only need an owner session pass false.
  readonly enrollTotp?: boolean;
}

export interface SetupWizardResult {
  // recoveryCodes are the 10 plaintext one-time codes step 3 displayed. Never
  // put them in a step detail string: the JSON report is an artifact.
  readonly recoveryCodes: readonly string[];
  // totpSecret is the base32 manual-entry key of the enrolled authenticator.
  readonly totpSecret: string;
}

// driveSetupWizard completes the 4-step wizard choosing "Local users only" in
// step 4 and returns the secrets it handled (for the negative-leakage probes
// and the break-glass login). callers must not reuse a recovery code for more
// than one login: each works once.
export async function driveSetupWizard(
  page: Page,
  options: SetupWizardOptions,
): Promise<SetupWizardResult> {
  const timeout = options.navTimeoutMs;
  await driveClaimStep(page, options.claim, timeout);
  await driveSuperUserStep(page, options, timeout);
  const result = await driveSecureStep(page, timeout, options.enrollTotp ?? true);
  await driveLocalOnlyFinish(page, timeout);
  return result;
}

async function driveClaimStep(page: Page, claim: SetupClaim, timeout: number): Promise<void> {
  if (claim.mode === "setup_token") {
    await page.waitForSelector("#setup-token", { timeout });
    await page.fill("#setup-token", claim.setupToken);
  } else {
    await page.waitForSelector("#setup-username", { timeout });
    await page.fill("#setup-username", claim.username);
    await page.fill("#setup-password", claim.password);
  }
  await page.click('.card-foot button[type="submit"]');
}

// assertSuperUserUsernameEditable proves step 2's username field is a real,
// editable input defaulting to "admin" — not a read-only echo of the claim.
async function assertSuperUserUsernameEditable(page: Page): Promise<void> {
  const field = page.locator("#setup-admin-username");
  if (!(await field.isEditable())) {
    throw new Error("#setup-admin-username is not editable (readOnly or disabled)");
  }
  if ((await field.getAttribute("readonly")) !== null) {
    throw new Error("#setup-admin-username carries a readonly attribute");
  }
}

async function driveSuperUserStep(
  page: Page,
  options: SetupWizardOptions,
  timeout: number,
): Promise<void> {
  await page.waitForSelector("#setup-admin-username", { timeout });
  await assertSuperUserUsernameEditable(page);
  await page.fill("#setup-admin-username", options.superUsername);
  await page.fill("#setup-new-password", options.newPassword);
  await page.fill("#setup-confirm-password", options.newPassword);
  await page.click('.card-foot button[type="submit"]');
}

// driveSecureStep proves step 3: exactly 10 recovery codes with Copy and
// Download controls, a working QR-based TOTP enrollment (the control only
// renders because step 3 issued the authenticated owner session with
// defer_seal=true), and a Continue button gated on the saved-codes checkbox.
async function driveSecureStep(
  page: Page,
  timeout: number,
  enrollTotp: boolean,
): Promise<SetupWizardResult> {
  await page.waitForSelector("ul.codes li", { timeout });
  const recoveryCodes = (await page.locator("ul.codes li").allTextContents()).map((c) => c.trim());
  if (recoveryCodes.length !== expectedRecoveryCodeCount || recoveryCodes.some((c) => c === "")) {
    throw new Error(
      `wizard step 3 rendered ${recoveryCodes.length} recovery codes, expected ${expectedRecoveryCodeCount} non-empty`,
    );
  }
  if (new Set(recoveryCodes).size !== recoveryCodes.length) {
    throw new Error("wizard step 3 rendered duplicate recovery codes");
  }
  await page.waitForSelector('.recovery-actions button:has-text("Copy all")', { timeout });
  const [download] = await Promise.all([
    page.waitForEvent("download", { timeout }),
    page.click('.recovery-actions button:has-text("Download .txt")'),
  ]);
  if (download.suggestedFilename() !== "eshu-recovery-codes.txt") {
    throw new Error(`recovery-code download named ${download.suggestedFilename()}`);
  }

  const totpSecret = enrollTotp ? await enrollTotpViaQrControl(page, timeout) : "";

  // Continue stays disabled until the operator confirms the codes are saved.
  const continueButton = page.locator('.card-foot button.btn-primary:has-text("Continue")');
  if (!(await continueButton.isDisabled())) {
    throw new Error("step 3 Continue is enabled before the recovery codes were confirmed saved");
  }
  // Click the <label>: authFlow.css visually hides the native checkbox input
  // behind a styled sibling span, so the input has no in-viewport box.
  await page.waitForSelector("#setup-codes-saved", { timeout, state: "attached" });
  await page.click('label[for="setup-codes-saved"]');
  await continueButton.click();
  return { recoveryCodes, totpSecret };
}

// enrollTotpViaQrControl drives TOTPEnrollmentControl: begin, assert the QR
// SVG and otpauth:// provisioning URI render, compute a live RFC 6238 code from
// the manual-entry key, and activate. Returns the base32 key.
async function enrollTotpViaQrControl(page: Page, timeout: number): Promise<string> {
  await page.click('button:has-text("Set up authenticator app")');
  await page.waitForSelector("svg.totp-enroll-qr", { state: "visible", timeout });
  const uri = await page.locator("#totp-uri").inputValue();
  if (!uri.startsWith("otpauth://totp/")) {
    throw new Error("TOTP provisioning URI is not an otpauth://totp/ URI");
  }
  const secret = (await page.locator("#totp-secret").inputValue()).trim();
  if (secret === "") {
    throw new Error("TOTP manual entry key is empty");
  }
  await page.fill("#totp-code", generateTotpCode(secret, Math.floor(Date.now() / 1000)));
  await page.click('.setup-totp-box button:has-text("Activate")');
  await page.waitForSelector('.totp-enroll-success:has-text("Authenticator app enabled")', {
    timeout,
  });
  return secret;
}

// driveLocalOnlyFinish proves step 4 offers the three sign-in choices with
// "Local users only" selected by default, then finishes with local users only:
// the button calls POST /api/v0/auth/setup/complete (the permanent seal) and
// the app lands on the connected dashboard.
async function driveLocalOnlyFinish(page: Page, timeout: number): Promise<void> {
  await page.waitForSelector(".setup-idp-choices", { timeout });
  const choices = (await page.locator('.setup-idp-choices [role="radio"]').allTextContents()).map(
    (t) => t.replace(/\s+/g, " ").trim(),
  );
  const expected = ["Local users only", "Connect GitHub OAuth", "Connect Okta"];
  for (const label of expected) {
    if (!choices.some((choice) => choice.includes(label))) {
      throw new Error(`step 4 sign-in choices [${choices.join(" | ")}] are missing "${label}"`);
    }
  }
  const localChecked = await page
    .locator('.setup-idp-choices [role="radio"]', { hasText: "Local users only" })
    .getAttribute("aria-checked");
  if (localChecked !== "true") {
    throw new Error('step 4 does not default to "Local users only"');
  }
  const [sealResponse] = await Promise.all([
    page.waitForResponse(
      (resp) =>
        resp.url().endsWith("/api/v0/auth/setup/complete") && resp.request().method() === "POST",
      { timeout },
    ),
    page.click('.card-foot button:has-text("Finish setup")'),
  ]);
  if (sealResponse.status() !== 200) {
    throw new Error(
      `POST /api/v0/auth/setup/complete returned ${sealResponse.status()}, expected 200`,
    );
  }
  await page.waitForSelector(".source-pill.src-connected", { timeout });
}

// driveSetupWizardWithGeneratedCredential is the retained-stack entry point
// (runAuthMcpE2E.ts, liveE2EBrowserSession.ts): claim with the one-time
// generated credential, keep the claim username as the super-user login, skip
// the optional TOTP enrollment, finish with local users only, and return ONE
// plaintext recovery code for later break-glass logins. Each code works once.
export async function driveSetupWizardWithGeneratedCredential(
  page: Page,
  username: string,
  password: string,
  newPassword: string,
  navTimeoutMs: number,
): Promise<string> {
  const result = await driveSetupWizard(page, {
    claim: { mode: "generated_credential", username, password },
    superUsername: username,
    newPassword,
    navTimeoutMs,
    enrollTotp: false,
  });
  return result.recoveryCodes[0] ?? "";
}

// assertSetupRouteGone proves the setup claim route returns 410 Gone once setup
// has sealed, so it can never be replayed to re-seed an admin. The full route
// matrix lives in authE2ESetupSeal.ts's assertSetupRoutesGone.
export async function assertSetupRouteGone(apiBase: string): Promise<void> {
  const res = await fetch(`${apiBase}/api/v0/auth/setup/claim`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ username: "irrelevant", password: "irrelevant" }),
  });
  if (res.status !== 410) {
    throw new Error(
      `expected 410 Gone from POST /api/v0/auth/setup/claim after setup, got ${res.status}`,
    );
  }
}
