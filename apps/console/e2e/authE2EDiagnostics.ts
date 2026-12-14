// authE2EDiagnostics.ts — page-diagnostic capture and local-login driver
// shared by the browser-auth E2E flows. Extracted from authE2EOidcFlow.ts to
// keep that module under the repository's 500-line cap; authE2EOidcFlow.ts
// re-exports driveLocalLogin so existing importers are unchanged.
import type { Page } from "playwright";

const navTimeoutMs = 30000;

// capturePageDiagnostics wires up console/pageerror/response/requestfailed
// listeners on page and returns a dump() function rendering whatever was
// captured into one string. Generalizes the inline capture
// driveAddOidcProviderViaUI already uses (originally written to debug the
// #5033 drawer bug) for reuse by every OIDC login driver below, so a "why
// did this navigation not reach X" failure always carries live
// network/console evidence in its thrown error instead of forcing a
// re-run under a debugger.
export function capturePageDiagnostics(page: Page): { stop: () => void; dump: () => string } {
  const captured: string[] = [];
  const onConsole = (msg: { type: () => string; text: () => string }): void => {
    captured.push(`console.${msg.type()}: ${msg.text()}`);
  };
  const onPageError = (err: Error): void => {
    captured.push(`pageerror: ${err.message}`);
  };
  const onResponse = (resp: { url: () => string; status: () => number }): void => {
    if (resp.url().includes("/oidc/") || resp.url().includes("/auth/") || resp.status() >= 400) {
      captured.push(`response: ${resp.status()} ${resp.url()}`);
    }
  };
  const onRequestFailed = (req: {
    url: () => string;
    failure: () => { errorText: string } | null;
  }): void => {
    captured.push(`requestfailed: ${req.url()} — ${req.failure()?.errorText ?? "unknown"}`);
  };
  page.on("console", onConsole);
  page.on("pageerror", onPageError);
  page.on("response", onResponse);
  page.on("requestfailed", onRequestFailed);
  return {
    stop: () => {
      page.off("console", onConsole);
      page.off("pageerror", onPageError);
      page.off("response", onResponse);
      page.off("requestfailed", onRequestFailed);
    },
    dump: () =>
      captured.length > 0
        ? captured.join(" | ")
        : "(no console/network/error events captured at all)",
  };
}

// driveLocalLogin fills and submits the local password form (#login-id /
// #login-password), for the break-glass ?local=1 assertion. The break-glass
// admin account enrolled a REAL recovery code during the setup wizard
// (SetupPage.tsx step 3 — MFA recovery codes are the only working MFA
// control today), so POST /api/v0/auth/local/login for that account now
// returns 202 {status:"mfa_required"} on every subsequent login (verified
// live: a plain login/password submit against this account gets 202, not
// 200/303) — mirroring LoginPage.tsx's handleSubmit "mfa_required" branch,
// which reveals #login-mfa and re-submits. recoveryCode is optional so
// non-MFA-enrolled accounts (none currently use this helper) still work
// with a plain submit.
export async function driveLocalLogin(
  page: Page,
  login: string,
  password: string,
  recoveryCode?: string,
): Promise<void> {
  const diag = capturePageDiagnostics(page);
  await page.fill("#login-id", login);
  await page.fill("#login-password", password);
  await page.click('button[type="submit"].btn-primary');
  if (recoveryCode !== undefined) {
    try {
      await page.waitForSelector("#login-mfa", { timeout: navTimeoutMs });
    } catch (err) {
      diag.stop();
      throw new Error(
        `#login-mfa never rendered after local login submit (final url: ${page.url()}): ${err instanceof Error ? err.message : String(err)}. captured: ${diag.dump()}`,
      );
    }
    await page.fill("#login-mfa", recoveryCode);
    await page.click('button[type="submit"].btn-primary');
  }
  try {
    await page.waitForSelector(".source-pill.src-connected", { timeout: navTimeoutMs });
  } catch (err) {
    diag.stop();
    throw new Error(
      `.source-pill.src-connected never rendered after local login submit (final url: ${page.url()}): ${err instanceof Error ? err.message : String(err)}. captured: ${diag.dump()}`,
    );
  }
  diag.stop();
}
