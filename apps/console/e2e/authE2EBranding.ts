// authE2EBranding.ts — branded default-tenant SSO login assertions for the
// browser-auth E2E (#12774, #12778, epic #12773). The console login page now
// renders at `/` WITHOUT a `?tenant_id` hint: the API resolves
// ESHU_DEFAULT_TENANT_ID ("default" when unset), and each provider's
// operator-set display_label / brand_preset drives a "Continue with <label>"
// button with a brand SVG (apps/console/src/pages/ProviderBrandIcon.tsx).
import type { Browser } from "playwright";

export type BrandKey = "github" | "okta" | "oidc" | "saml";

// BrandedButtonExpectation names one SSO button the login page must render.
export interface BrandedButtonExpectation {
  readonly label: string;
  readonly brand: BrandKey;
}

// expectedSsoButtonText mirrors ProviderBrandIcon.tsx's formatSSOButtonLabel:
// a label already phrased "Continue with …" or "Sign in with …" is kept
// verbatim, an empty label becomes "Continue with SSO", anything else is
// prefixed with "Continue with ".
export function expectedSsoButtonText(displayLabel: string): string {
  const trimmed = displayLabel.trim();
  if (trimmed.length === 0) {
    return "Continue with SSO";
  }
  if (/^(continue|sign in)\s+with\b/i.test(trimmed)) {
    return trimmed;
  }
  return `Continue with ${trimmed}`;
}

// hasTenantHint reports whether a URL carries a tenant_id query parameter. The
// branded-login proofs navigate to `/` and must prove they never needed one.
export function hasTenantHint(url: string): boolean {
  try {
    return new URL(url, "http://placeholder.invalid").searchParams.has("tenant_id");
  } catch {
    return /[?&]tenant_id=/.test(url);
  }
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

export interface BrandedLoginOptions {
  readonly baseUrl: string;
  readonly navTimeoutMs: number;
  // path defaults to "/" (the default-tenant login page). "/?local=1" is the
  // break-glass view that reveals the local form under require_sso.
  readonly path?: "/" | "/?local=1";
  // expectLocalForm is true when `#login-id` must be present, false when
  // require_sso=true must have hidden it.
  readonly expectLocalForm: boolean;
  readonly screenshotPath?: string;
}

// assertBrandedLoginButtons opens a never-authenticated context at the
// default-tenant login page and proves every expected branded button renders
// with its brand SVG, the URL carries no tenant hint, and the local password
// form is present or hidden as expected. Returns a one-line detail.
export async function assertBrandedLoginButtons(
  browser: Browser,
  expectations: readonly BrandedButtonExpectation[],
  options: BrandedLoginOptions,
): Promise<string> {
  const path = options.path ?? "/";
  const context = await browser.newContext({ baseURL: options.baseUrl });
  try {
    const page = await context.newPage();
    await page.goto(path, { waitUntil: "domcontentloaded", timeout: options.navTimeoutMs });
    await page.waitForSelector("button.btn-sso", { timeout: options.navTimeoutMs });
    if (hasTenantHint(page.url())) {
      throw new Error(`default-tenant login page URL carries a tenant_id hint: ${page.url()}`);
    }
    for (const expectation of expectations) {
      const text = expectedSsoButtonText(expectation.label);
      const button = page.locator("button.btn-sso", {
        hasText: new RegExp(`^\\s*${escapeRegExp(text)}\\s*$`),
      });
      const count = await button.count();
      if (count !== 1) {
        throw new Error(`expected exactly one "${text}" button on ${path}, found ${count}`);
      }
      const iconCount = await button.locator(`svg[data-brand-icon="${expectation.brand}"]`).count();
      if (iconCount !== 1) {
        throw new Error(
          `"${text}" button has ${iconCount} ${expectation.brand} brand icon(s), expected 1`,
        );
      }
    }
    const localFormCount = await page.locator("#login-id").count();
    if (options.expectLocalForm && localFormCount === 0) {
      throw new Error(`#login-id is absent on ${path} but the local form was expected`);
    }
    if (!options.expectLocalForm && localFormCount !== 0) {
      throw new Error(`#login-id is present on ${path} but require_sso should hide it`);
    }
    if (options.screenshotPath !== undefined) {
      await page.screenshot({ path: options.screenshotPath, fullPage: true });
    }
    const labels = expectations.map((e) => expectedSsoButtonText(e.label)).join(", ");
    return `${path} rendered [${labels}] with brand SVGs, no tenant_id hint, local form ${options.expectLocalForm ? "present" : "hidden"}`;
  } finally {
    await context.close();
  }
}
