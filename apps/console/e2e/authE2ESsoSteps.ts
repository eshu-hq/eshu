// authE2ESsoSteps.ts — SSO provider phase of the browser-auth E2E (#12774,
// #12775, #12777, #12778, epic #12773): declarative reconciliation or local
// fallback, DB-backed member and owner providers with login-button branding,
// branded buttons on the default-tenant login page `/`, and the member and
// owner SSO sessions. Extracted from runAuthE2E.ts for the 500-line cap.
//
// Two DB-backed OIDC providers are configured through the real Add-provider UI:
//   - "Okta"      (brand okta) -> mock IdP group "member" -> role "developer": a
//                  genuinely NON-admin session (no Admin nav, 403 on admin API).
//   - "Owner SSO" (brand oidc) -> mock admin IdP group "admin-e2e" -> role
//                  "owner": since #12775 a DB-backed owner mapping resolves to an
//                  AllScopes super-user session (Admin nav, admin API 200).
// The env/file-backed pc_e2e_admin_static provider is separate and is driven
// by direct URL in authE2ERequireSSOFlow.ts.
import { resolve } from "node:path";
import type { Browser, Page } from "playwright";

import { assertBrandedLoginButtons, type BrandedButtonExpectation } from "./authE2EBranding.ts";
import {
  assertDeclarativeReconciled,
  assertLocalFallback,
  expectedBrandedButtons,
  resolveDeclaredLiveOidcButton,
} from "./authE2EDeclarative.ts";
import {
  apiFetchInPage,
  assertProviderRowActive,
  createMemberGroupRoleMapping,
  driveAddOidcProviderViaUI,
  driveOidcLogin,
  findProviderConfigIdByIssuer,
} from "./authE2EOidcFlow.ts";
import { runPreAuthLeakageProbe } from "./authE2ELeakage.ts";
import type { AuthE2ERunContext } from "./authE2ERunContext.ts";

type BrowserContext = Awaited<ReturnType<Browser["newContext"]>>;

export const memberOidcIssuer = "http://mock-oidc-idp:8080";
export const memberOidcGroup = "member"; // docker-compose.e2e.yaml mock-oidc-idp MOCK_OIDC_GROUPS default
export const memberClientSecret = "unused-member-provider-secret-e2e";
export const ownerOidcIssuer = "http://mock-oidc-idp-admin:8080";
export const ownerOidcGroup = "admin-e2e"; // mock-oidc-idp-admin MOCK_OIDC_GROUPS default
export const ownerClientSecret = "unused-owner-provider-secret-e2e";

const memberBranding: BrandedButtonExpectation = { label: "Okta", brand: "okta" };
const ownerBranding: BrandedButtonExpectation = { label: "Owner SSO", brand: "oidc" };

// uiBrandedButtons returns every branded button the login page must list once
// the UI providers (and any declared ones) exist.
export function expectedLoginButtons(ctx: AuthE2ERunContext): BrandedButtonExpectation[] {
  const declared = ctx.declaredFile === null ? [] : expectedBrandedButtons(ctx.declaredFile);
  return [...declared, memberBranding, ownerBranding];
}

// runDeclarativeProof asserts the ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE half of
// #12777. With a declared file the stack must have reconciled it at boot into
// active branded rows and mappings and shown them on `/`; without one the
// deployment must be in clean local-user mode. Runs BEFORE any UI provider
// exists, so a clean list is attributable to the unset variable.
export async function runDeclarativeProof(ctx: AuthE2ERunContext, page: Page): Promise<void> {
  const { step, apiBase } = ctx;
  const declared = ctx.declaredFile;
  await step("item10_declarative_reconciliation_or_local_fallback", async () => {
    const posture = await (await fetch(`${apiBase}/api/v0/auth/providers`)).text();
    const rows = await apiFetchInPage(page, "GET", "/api/v0/auth/admin/provider-configs");
    const mappings = await apiFetchInPage(page, "GET", "/api/v0/auth/admin/idp-group-mappings");
    if (rows.status !== 200 || mappings.status !== 200) {
      throw new Error(`admin reads returned ${rows.status}/${mappings.status}, expected 200/200`);
    }
    if (declared === null) {
      return assertLocalFallback(posture, rows.text, mappings.text);
    }
    const reconciled = assertDeclarativeReconciled(rows.text, mappings.text, declared);
    const branded = await assertBrandedLoginButtons(ctx.browser, expectedBrandedButtons(declared), {
      baseUrl: ctx.baseUrl,
      navTimeoutMs: ctx.navTimeoutMs,
      expectLocalForm: true,
    });
    return `${reconciled}; ${branded}`;
  });
}

export interface ProviderPhaseResult {
  readonly memberProviderId: string;
  readonly ownerProviderId: string;
}

// runProviderSetup adds the member and owner providers through the Add-provider
// UI with branding, maps their groups, and proves the branded buttons and the
// pre-auth allowlist on the default-tenant login page.
export async function runProviderSetup(
  ctx: AuthE2ERunContext,
  page: Page,
): Promise<ProviderPhaseResult> {
  const { step, navTimeoutMs } = ctx;
  const scopesText = "openid, profile, email, groups";

  await step("item3_configure_member_oidc_provider_branded_okta", async () => {
    await driveAddOidcProviderViaUI(page, {
      issuer: memberOidcIssuer,
      clientId: "eshu-e2e-member",
      clientSecret: memberClientSecret,
      scopesText,
      groupClaim: "groups",
      displayLabel: memberBranding.label,
      brandPreset: "okta",
    });
    await assertProviderRowActive(page, memberBranding.label);
    await page.screenshot({
      path: resolve(ctx.screenshotsDir, "3-provider-active.png"),
      fullPage: true,
    });
    return `provider for issuer ${memberOidcIssuer} saved with label "Okta" / brand okta and shows active`;
  });

  let memberProviderId = "";
  await step("item3_member_group_mapped_to_developer_role", async () => {
    memberProviderId = await findProviderConfigIdByIssuer(
      page,
      memberOidcIssuer,
      memberBranding.label,
    );
    await createMemberGroupRoleMapping(page, memberProviderId, memberOidcGroup, "developer");
    return `mapped group "${memberOidcGroup}" on provider ${memberProviderId} to the non-admin role "developer"`;
  });

  await step("item3_configure_owner_oidc_provider_branded", async () => {
    await driveAddOidcProviderViaUI(page, {
      issuer: ownerOidcIssuer,
      clientId: "eshu-e2e-owner",
      clientSecret: ownerClientSecret,
      scopesText,
      groupClaim: "groups",
      displayLabel: ownerBranding.label,
      brandPreset: "oidc",
    });
    await assertProviderRowActive(page, ownerBranding.label);
    return `provider for issuer ${ownerOidcIssuer} saved with label "Owner SSO" and shows active`;
  });

  let ownerProviderId = "";
  await step("item3_owner_group_mapped_to_owner_role", async () => {
    ownerProviderId = await findProviderConfigIdByIssuer(
      page,
      ownerOidcIssuer,
      ownerBranding.label,
    );
    await createMemberGroupRoleMapping(page, ownerProviderId, ownerOidcGroup, "owner");
    return `mapped group "${ownerOidcGroup}" on provider ${ownerProviderId} to role "owner"`;
  });

  await step("item3_branded_buttons_on_default_tenant_login", () =>
    assertBrandedLoginButtons(ctx.browser, expectedLoginButtons(ctx), {
      baseUrl: ctx.baseUrl,
      navTimeoutMs,
      expectLocalForm: true,
      screenshotPath: resolve(ctx.screenshotsDir, "3-branded-login.png"),
    }),
  );

  await step("item3_pre_auth_providers_list_is_branded_and_allowlisted", () =>
    runPreAuthLeakageProbe({
      apiBase: ctx.apiBase,
      probes: [
        { label: "member issuer host", value: "mock-oidc-idp" },
        { label: "member client id", value: "eshu-e2e-member" },
        { label: "owner client id", value: "eshu-e2e-owner" },
        { label: "member client secret", value: memberClientSecret },
        { label: "owner client secret", value: ownerClientSecret },
        { label: "member group", value: `"${memberOidcGroup}"` },
        { label: "owner group", value: ownerOidcGroup },
      ],
      expectedProviders: expectedLoginButtons(ctx).map((b) => ({
        display_label: b.label,
        icon_hint: b.brand,
      })),
    }),
  );

  return { memberProviderId, ownerProviderId };
}

export interface SsoSessions {
  readonly memberContext: BrowserContext;
  readonly ownerContext: BrowserContext;
}

// runSsoSessionSteps logs in through the branded buttons on `/` as the
// developer-mapped member and the owner-mapped super-user, in fresh contexts.
export async function runSsoSessionSteps(ctx: AuthE2ERunContext): Promise<SsoSessions> {
  const { step, navTimeoutMs, browser, baseUrl } = ctx;
  let memberContext: BrowserContext | undefined;
  let ownerContext: BrowserContext | undefined;

  await step("item4_member_sso_login_completes", async () => {
    memberContext = await browser.newContext({ baseURL: baseUrl });
    const memberPage = await memberContext.newPage();
    await driveOidcLogin(memberPage, "Continue with Okta");
    await memberPage.screenshot({
      path: resolve(ctx.screenshotsDir, "4-member-dashboard.png"),
      fullPage: true,
    });
    return 'member identity signed in from "/" via the "Continue with Okta" button (no tenant_id)';
  });

  await step("item4_member_has_no_admin_nav", async () => {
    const memberPage = memberContext!.pages()[0]!;
    const adminLinkCount = await memberPage.locator('nav.sidebar a[aria-label="Admin"]').count();
    if (adminLinkCount !== 0) {
      throw new Error("developer-role member session's sidebar renders an Admin nav link");
    }
    return "no Admin nav link rendered for the developer-role member session";
  });

  await step("item4_member_admin_route_shows_access_denied", async () => {
    const memberPage = memberContext!.pages()[0]!;
    await memberPage.goto("/admin", { waitUntil: "domcontentloaded", timeout: navTimeoutMs });
    await memberPage.waitForSelector(".access-denied-panel", { timeout: navTimeoutMs });
    if ((await memberPage.locator(".panel-grid").count()) !== 0) {
      throw new Error("member session's /admin rendered the admin shell, not AccessDeniedPage");
    }
    return "GET /admin rendered AccessDeniedPage (403 screen), not the admin shell";
  });

  await step("item4_member_admin_api_call_403s", async () => {
    const memberPage = memberContext!.pages()[0]!;
    const result = await apiFetchInPage(memberPage, "GET", "/api/v0/auth/admin/provider-configs");
    if (result.status !== 403) {
      throw new Error(`expected 403 from an admin API call as the member, got ${result.status}`);
    }
    return `GET /api/v0/auth/admin/provider-configs correctly returned 403: ${result.text.slice(0, 160)}`;
  });

  await step("item4b_owner_sso_login_is_super_user", async () => {
    ownerContext = await browser.newContext({ baseURL: baseUrl });
    const ownerPage = await ownerContext.newPage();
    await driveOidcLogin(ownerPage, "Continue with Owner SSO");
    await ownerPage.waitForSelector('nav.sidebar a[aria-label="Admin"]', { timeout: navTimeoutMs });
    const session = await apiFetchInPage(ownerPage, "GET", "/api/v0/auth/browser-session");
    if (session.status !== 200 || !/"all_scopes"\s*:\s*true/.test(session.text)) {
      throw new Error(
        `owner-mapped DB-backed OIDC session is not all_scopes (browser-session ${session.status})`,
      );
    }
    for (const path of [
      "/api/v0/auth/admin/provider-configs",
      "/api/v0/auth/admin/sign-in-policy",
    ]) {
      const res = await apiFetchInPage(ownerPage, "GET", path);
      if (res.status !== 200) {
        throw new Error(`owner-mapped session got ${res.status} from GET ${path}, expected 200`);
      }
    }
    return "owner-mapped DB-backed OIDC login minted an all_scopes super-user session: Admin nav present, admin APIs return 200";
  });

  return { memberContext: memberContext!, ownerContext: ownerContext! };
}

// runDeclaredOwnerLogin proves a DECLARED OIDC provider signs users in with no
// Admin UI setup when the stack supplies a live TLS IdP reachable at the
// declared https:// issuer (ESHU_E2E_DECLARATIVE_LIVE_OIDC=true). When that
// opt-in is unset (such as with the committed fixtures/declarative-providers.json
// whose issuer is the RFC 2606 placeholder https://idp.example.test),
// runDeclarativeProof already proves reconciliation, branding, and owner
// mappings while item4b_owner_sso_login_is_super_user proves DB-backed OIDC
// owner login -> AllScopes.
export async function runDeclaredOwnerLogin(ctx: AuthE2ERunContext): Promise<void> {
  const declared = ctx.declaredFile;
  if (declared === null || !ctx.declaredLiveOidc) {
    return;
  }
  await ctx.step("item10_declared_oidc_owner_login", async () => {
    const buttonText = resolveDeclaredLiveOidcButton(declared);
    const context = await ctx.browser.newContext({ baseURL: ctx.baseUrl });
    try {
      const declaredPage = await context.newPage();
      await driveOidcLogin(declaredPage, buttonText);
      await declaredPage.waitForSelector('nav.sidebar a[aria-label="Admin"]', {
        timeout: ctx.navTimeoutMs,
      });
      const res = await apiFetchInPage(declaredPage, "GET", "/api/v0/auth/admin/provider-configs");
      if (res.status !== 200) {
        throw new Error(`declared owner session got ${res.status} from the admin API`);
      }
      return `declared OIDC provider (${buttonText}) signed in the declared owner group with an admin session`;
    } finally {
      await context.close();
    }
  });
}
