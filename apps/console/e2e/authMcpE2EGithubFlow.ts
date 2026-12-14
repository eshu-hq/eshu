// authMcpE2EGithubFlow.ts — shape C (GitHub, stubbed) step bodies for the
// MCP-identity E2E suite (F-9, issue #5170, design §4 "Shape C"). Runs AFTER
// shape A and BEFORE shape B (design §1's load-bearing phase order). Proves
// the admin drawer's GitHub provider CRUD (F-5), that a team-role mapping is
// REQUIRED for login to succeed at all (not merely for permissions — mirrors
// authE2EOidcFlow.ts's createMemberGroupRoleMapping doc comment), the real
// browser OAuth2 round trip against go/cmd/mock-github, and that MCP still
// authenticates the existing personal token with a GitHub-only provider
// configured. Discovery and challenge posture no longer depend on DB
// provider rows: the satellite serves static discovery from boot
// (eshu-hq/eshu#9731), so a GitHub-only deployment advertises the same
// static document shape A saw.
import { execFile } from "node:child_process";
import { promisify } from "node:util";
import type { Browser, Page } from "playwright";

import { assertBrandedLoginButtons } from "./authE2EBranding.ts";
import { apiFetchInPage, chromiumLaunchArgs as baseChromiumLaunchArgs } from "./authE2EOidcFlow.ts";
import { resolveEshuCommand, type EshuCommand } from "./authE2ECredential.ts";
import { fetchStaticDiscoveryDocWithRetry } from "./authMcpE2EJsonRpc.ts";
import type { AuthE2EStep } from "./authE2EStepRecorder.ts";
import { assertMcpToolCallRowFiltered, type ShapeAContext } from "./authMcpE2ETokenFlow.ts";

const execFileAsync = promisify(execFile);

const navTimeoutMs = 30000;
const mockGithubHostname = "mock-github";

// mockGithubLaunchArgs extends authE2EOidcFlow.ts's chromiumLaunchArgs table
// with the mock-github hostname mapping (docker-compose.e2e.yaml's mock-github
// service comment documents the identical reachability decision the two mock
// OIDC IdPs use). Chromium only accepts ONE --host-resolver-rules flag per
// launch, so this suite's browser launch must build the full combined rules
// string in one place rather than merging two separate flag arrays.
export function chromiumLaunchArgsWithGithub(
  mockOidcPort: string,
  mockOidcAdminPort: string,
  mockGithubPort: string,
): string[] {
  const base = baseChromiumLaunchArgs(mockOidcPort, mockOidcAdminPort)[0]!;
  return [`${base}, MAP ${mockGithubHostname} 127.0.0.1:${mockGithubPort}`];
}

export interface GithubProviderOpts {
  readonly clientId: string;
  readonly clientSecret: string;
  readonly allowedOrgsText: string;
  readonly baseUrl: string;
  readonly apiBaseUrl: string;
  // displayLabel/brandPreset set the login-button branding (#12774) through the
  // drawer's "Display label" input and "Brand preset" select.
  readonly displayLabel?: string;
  readonly brandPreset?: "github" | "okta" | "oidc" | "saml";
}

// driveAddGithubProviderViaUI opens Admin -> Identity & Access -> Providers,
// selects the "GitHub" provider kind, fills GithubProviderFields, runs a test
// sign-in (asserting it passes against the mock-github stub's unauthenticated
// GET / root probe), then saves. Patterned directly on
// authE2EOidcFlow.ts's driveAddOidcProviderViaUI — see that function's doc
// comment for the deterministic-gate reasoning (network response over
// transient DOM, drawer's own React state before Save).
export async function driveAddGithubProviderViaUI(
  page: Page,
  opts: GithubProviderOpts,
): Promise<void> {
  await page.goto("/admin", { waitUntil: "domcontentloaded", timeout: navTimeoutMs });
  await page.waitForSelector(".identity-access-panel", { timeout: navTimeoutMs });
  await page.click('button:has-text("Add provider")');
  await page.waitForSelector('[aria-label="Add provider"]', { timeout: navTimeoutMs });

  await page.click('[role="radiogroup"][aria-label="Provider kind"] button:has-text("GitHub")');
  if (opts.displayLabel !== undefined) {
    await page.fill('[aria-label="Display label"]', opts.displayLabel);
  }
  if (opts.brandPreset !== undefined) {
    await page.selectOption('[aria-label="Brand preset"]', opts.brandPreset);
  }
  await page.fill('[aria-label="GitHub client ID"]', opts.clientId);
  await page.fill('[aria-label="GitHub client secret"]', opts.clientSecret);
  await page.fill('[aria-label="Allowed organizations"]', opts.allowedOrgsText);
  await page.fill('[aria-label="GitHub base URL"]', opts.baseUrl);
  await page.fill('[aria-label="GitHub API base URL"]', opts.apiBaseUrl);

  let testConnectionResponse: Awaited<ReturnType<Page["waitForResponse"]>>;
  try {
    [testConnectionResponse] = await Promise.all([
      page.waitForResponse(
        (resp) => resp.url().includes("/test-connection") && resp.request().method() === "POST",
        { timeout: navTimeoutMs },
      ),
      page.click('button:has-text("Run test sign-in")'),
    ]);
  } catch (err) {
    throw new Error(
      `test-connection network response never arrived after clicking "Run test sign-in" for the GitHub provider: ${err instanceof Error ? err.message : String(err)}`,
    );
  }
  if (testConnectionResponse.status() !== 200) {
    throw new Error(
      `GitHub provider test-connection returned ${testConnectionResponse.status()} instead of 200`,
    );
  }
  const testConnectionBody: { ok?: boolean } = await testConnectionResponse
    .json()
    .catch(() => ({}) as { ok?: boolean });
  if (testConnectionBody.ok !== true) {
    throw new Error(
      `GitHub provider test-connection responded 200 but body.ok was not true: ${JSON.stringify(testConnectionBody)}`,
    );
  }

  await page.waitForFunction(
    () => {
      const buttons = Array.from(document.querySelectorAll(".drawer button"));
      const saveButton = buttons.find((b) => b.textContent?.trim() === "Save");
      return Boolean(saveButton) && !(saveButton as HTMLButtonElement).disabled;
    },
    undefined,
    { timeout: navTimeoutMs },
  );

  await page.click('.drawer button:has-text("Save")');
  await page.waitForSelector('.drawer p[role="status"]:has-text("Saved and enabled")', {
    timeout: navTimeoutMs,
  });
  await page.click('.drawer button[aria-label="Close"]');
  await page.waitForSelector(".drawer", { state: "detached", timeout: navTimeoutMs });
}

// assertGithubProviderRowActive re-opens /admin's Providers tab and asserts
// the GitHub provider row shows an "active" status badge.
export async function assertGithubProviderRowActive(page: Page, labelText: string): Promise<void> {
  await page.goto("/admin", { waitUntil: "domcontentloaded", timeout: navTimeoutMs });
  await page.waitForSelector('table[aria-label="Providers"]', { timeout: navTimeoutMs });
  const row = page.locator('table[aria-label="Providers"] tr', { hasText: labelText }).first();
  await row.waitFor({ state: "visible", timeout: navTimeoutMs });
  const activeBadgeCount = await row.getByText("active", { exact: true }).count();
  if (activeBadgeCount === 0) {
    throw new Error(`GitHub provider row for ${labelText} is not showing an "active" status badge`);
  }
}

// findGithubProviderConfigId looks up the provider_config_id of the just-created
// GitHub provider by its base_url, and asserts it is active — mirrors
// authE2EOidcFlow.ts's findProviderConfigIdByIssuer for the OIDC case.
export async function findGithubProviderConfigId(page: Page, baseUrl: string): Promise<string> {
  const result = await apiFetchInPage(page, "GET", "/api/v0/auth/admin/provider-configs");
  if (result.status >= 300) {
    throw new Error(`list provider configs failed (${result.status}): ${result.text}`);
  }
  const parsed: {
    provider_configs?: readonly {
      provider_config_id: string;
      status?: string;
      provider_kind?: string;
      configuration?: { base_url?: string };
    }[];
  } = JSON.parse(result.text || "{}");
  // The admin CRUD read API returns the RAW DB provider_kind
  // ("external_github"), not the short form ("github") the write/form layer
  // uses (verified live: admin_provider_config_build.go's builtProviderConfigWrite.kind
  // is "external_github"; providerConfigDetailJSON copies it verbatim).
  const match = (parsed.provider_configs ?? []).find(
    (item) => item.provider_kind === "external_github" && item.configuration?.base_url === baseUrl,
  );
  if (!match) {
    throw new Error(
      `no github provider config found with base_url ${baseUrl}; provider_configs seen: ${JSON.stringify(parsed.provider_configs)}`,
    );
  }
  if (match.status !== "active") {
    throw new Error(
      `github provider config ${match.provider_config_id} is not active (status=${match.status})`,
    );
  }
  return match.provider_config_id;
}

// createGithubTeamRoleMapping maps a GitHub "org/team-slug" handle to a
// built-in catalog role through the same generic admin API
// authE2EOidcFlow.ts's createMemberGroupRoleMapping uses for OIDC groups
// (identity_provider_group_role_mappings is shared across provider kinds).
// Since #12775 a DB-backed GitHub "owner" mapping resolves to an AllScopes=true
// super-user session; roleId defaults to "owner" for that proof.
export async function createGithubTeamRoleMapping(
  page: Page,
  providerConfigId: string,
  teamHandle: string,
  roleId = "owner",
): Promise<void> {
  const result = await apiFetchInPage(page, "POST", "/api/v0/auth/admin/idp-group-mappings", {
    provider_config_id: providerConfigId,
    external_group: teamHandle,
    role_id: roleId,
  });
  if (result.status >= 300) {
    throw new Error(
      `create idp group mapping (${teamHandle} -> ${roleId}) failed (${result.status}): ${result.text}`,
    );
  }
}

// attemptGithubLoginExpectDenied clicks the GitHub .btn-sso button on the
// default-tenant login page `/` (no ?tenant_id, #12774) in a fresh context and asserts the callback denies the login with 403
// (go/internal/query/github_login_handler.go's writeGitHubLoginError,
// ErrGitHubLoginDenied) — proving the team-role mapping is REQUIRED for login
// to succeed at all, not merely for permissions (CompleteGitHubLogin returns
// ErrGitHubLoginDenied when zero role grants resolve, mirroring
// CompleteOIDCLogin's identical guard).
export async function attemptGithubLoginExpectDenied(
  browser: Browser,
  baseUrl: string,
): Promise<string> {
  const context = await browser.newContext({ baseURL: baseUrl });
  try {
    const page = await context.newPage();
    await page.goto("/", { waitUntil: "domcontentloaded", timeout: navTimeoutMs });
    await page.locator(".btn-sso").first().waitFor({ state: "visible", timeout: navTimeoutMs });
    const [callbackResponse] = await Promise.all([
      page.waitForResponse((resp) => resp.url().includes("/github/callback"), {
        timeout: navTimeoutMs,
      }),
      page.locator(".btn-sso").first().click(),
    ]);
    if (callbackResponse.status() !== 403) {
      throw new Error(
        `expected 403 from the GitHub callback with no team-role mapping yet, got ${callbackResponse.status()}`,
      );
    }
    return `GitHub login correctly DENIED (403) before any team-role mapping exists`;
  } finally {
    await context.close();
  }
}

// driveGithubLoginExpectSuccess clicks the GitHub .btn-sso button in a fresh
// context and waits for the authenticated shell to render, mirroring
// authE2EOidcFlow.ts's driveOidcLogin. Returns the opened context so the
// caller can inspect the resulting session's role (admin-nav presence).
export async function driveGithubLoginExpectSuccess(
  browser: Browser,
  baseUrl: string,
): Promise<Awaited<ReturnType<Browser["newContext"]>>> {
  const context = await browser.newContext({ baseURL: baseUrl });
  const page = await context.newPage();
  await page.goto("/", { waitUntil: "domcontentloaded", timeout: navTimeoutMs });
  await page.locator(".btn-sso").first().waitFor({ state: "visible", timeout: navTimeoutMs });
  // App.tsx's AppSidebar renders UNCONDITIONALLY as soon as the post-login
  // shell mounts, using a fail-open (show-everything) allowedNav set until
  // the async bootFromSession() GET /api/v0/auth/browser-session resolves and
  // re-renders with the real, permission-catalog-enforced set
  // (buildAllowedNavSet's own doc comment: "No session ... -> show
  // everything"). The listener MUST be registered before the click (via
  // Promise.all, not a separate await afterward): a fast mock-github round
  // trip reliably completes that fetch WHILE nav.sidebar is still being
  // detected, so a listener attached only after waitForSelector resolves
  // races the response and can miss it entirely, hanging until timeout
  // (caught live — this exact ordering bug, not a random flake, reproduced
  // deterministically twice before this fix).
  try {
    const [, sessionResponse] = await Promise.all([
      page.locator(".btn-sso").first().click(),
      page.waitForResponse((resp) => resp.url().includes("/auth/browser-session"), {
        timeout: navTimeoutMs,
      }),
      page.waitForSelector("nav.sidebar", { timeout: navTimeoutMs }),
    ]);
    if (!sessionResponse.ok()) {
      throw new Error(`GET .../auth/browser-session returned ${sessionResponse.status()}`);
    }
  } catch (err) {
    await context.close();
    throw new Error(
      `nav.sidebar/browser-session fetch never settled after clicking GitHub .btn-sso (final url: ${page.url()}): ${err instanceof Error ? err.message : String(err)}`,
    );
  }
  return context;
}

// assertDiscoveryStillStatic proves the shape-C posture cross-check under
// static discovery (eshu-hq/eshu#9731): adding a GitHub-only provider changes
// neither the discovery document nor the credential-less challenge, because
// both come from the satellite's static operator config, not DB provider
// rows. GitHub is never an oidcbearer issuer, so under the retired in-tree
// transport this 404'd with a bare challenge; under the satellite it serves
// the same static 200 + discovery challenge shape A saw. Keeps the
// shapeC_discovery_and_challenge_unaffected step id for the manifest gate.
async function assertDiscoveryStillStatic(mcpBase: string): Promise<string> {
  // The first read retries briefly: a fresh stack answers readiness probes
  // before discovery is servable. The helper only returns on 200.
  await fetchStaticDiscoveryDocWithRetry(mcpBase);
  const initRes = await fetch(`${mcpBase}/mcp/message`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "initialize" }),
  });
  if (initRes.status !== 401) {
    throw new Error(`expected 401 from credential-less initialize, got ${initRes.status}`);
  }
  const challenge = initRes.headers.get("WWW-Authenticate");
  if (challenge === null || !challenge.includes("resource_metadata=")) {
    throw new Error(
      `expected the resource_metadata challenge with only a GitHub provider configured, got: ${challenge}`,
    );
  }
  return "discovery route STILL serves the static 200 and the credential-less 401 challenge STILL steers to discovery with only a GitHub provider configured";
}

export function resolveMcpSetupCommand(
  eshuBinary: string,
  repoGoDir: string,
  mcpBase: string,
): EshuCommand {
  return resolveEshuCommand(eshuBinary, repoGoDir, [
    "mcp",
    "setup",
    "--hosted",
    "--service-url",
    mcpBase,
  ]);
}

// assertMcpSetupPostureIsSso shells out to `eshu mcp setup --hosted
// --service-url <mcpBase>` (design §4 item 6, F-8) and asserts the printed
// snippet wires the OAuth flow, not the per-user token env var. The CLI's
// auto probe resolves SSO whenever the discovery document advertises issuers,
// and the satellite serves static discovery from boot (eshu-hq/eshu#9731) —
// even with only a GitHub provider registered in the DB. The retired
// in-tree transport 404'd here, so the probe resolved token posture; under
// the satellite it resolves SSO. Keeps the shapeC_mcp_setup_posture_is_token
// step id for the manifest gate.
async function assertMcpSetupPostureIsSso(
  repoGoDir: string,
  mcpBase: string,
  eshuBinary = process.env.ESHU_E2E_ESHU_BINARY ?? "",
): Promise<string> {
  const command = resolveMcpSetupCommand(eshuBinary, repoGoDir, mcpBase);
  const { stdout } = await execFileAsync(command.file, command.args, { timeout: 60000 });
  if (stdout.includes("ESHU_MCP_TOKEN")) {
    throw new Error(
      `expected the printed MCP setup snippet to wire OAuth (SSO posture), not the per-user token: ${stdout}`,
    );
  }
  if (!stdout.includes("authenticate via OAuth")) {
    throw new Error(
      `expected the printed MCP setup snippet to carry the SSO guidance (OAuth posture): ${stdout}`,
    );
  }
  return "eshu mcp setup --hosted resolved SSO posture (snippet wires OAuth against the advertised issuer, no ESHU_MCP_TOKEN)";
}

export interface ShapeCContext extends ShapeAContext {
  readonly repoGoDir: string;
}

// runShapeC runs every shapeC_* step in design §4's order. adminPage must be
// the same authenticated admin session shape A used; personalToken is the
// token shape A already minted (item 5 reconfirms it still works, rather
// than minting a second one).
export async function runShapeC(
  step: AuthE2EStep,
  adminPage: Page,
  ctx: ShapeCContext,
  personalToken: string,
): Promise<void> {
  const githubBaseUrl = "http://mock-github:8080";
  const org = "eshu-e2e-org";
  const team = "platform-team";
  const teamHandle = `${org}/${team}`;

  await step("shapeC_admin_drawer_provider_crud", async () => {
    await driveAddGithubProviderViaUI(adminPage, {
      clientId: "eshu-e2e-github-client",
      clientSecret: "unused-github-provider-secret-e2e",
      allowedOrgsText: org,
      baseUrl: githubBaseUrl,
      apiBaseUrl: githubBaseUrl,
      displayLabel: "GitHub",
      brandPreset: "github",
    });
    await assertGithubProviderRowActive(adminPage, "GitHub");
    const branded = await assertBrandedLoginButtons(
      ctx.browser,
      [{ label: "GitHub", brand: "github" }],
      { baseUrl: ctx.baseUrl, navTimeoutMs, expectLocalForm: true },
    );
    return `GitHub provider tested, saved, and shows active (base_url=${githubBaseUrl}); ${branded}`;
  });

  let providerConfigId = "";
  await step("shapeC_login_denied_before_team_mapping", async () => {
    providerConfigId = await findGithubProviderConfigId(adminPage, githubBaseUrl);
    return await attemptGithubLoginExpectDenied(ctx.browser, ctx.baseUrl);
  });

  await step("shapeC_team_role_mapping_created", async () => {
    await createGithubTeamRoleMapping(adminPage, providerConfigId, teamHandle);
    return `mapped team "${teamHandle}" on provider ${providerConfigId} to role_id "owner"`;
  });

  let memberContext: Awaited<ReturnType<Browser["newContext"]>> | undefined;
  await step("shapeC_login_succeeds_after_mapping", async () => {
    memberContext = await driveGithubLoginExpectSuccess(ctx.browser, ctx.baseUrl);
    return "GitHub identity completed OAuth2 round trip against mock-github and reached the authenticated shell";
  });

  await step("shapeC_member_session_role_from_mapping", async () => {
    const memberPage = memberContext!.pages()[0]!;
    // Since #12775 a DB-backed GitHub team -> "owner" mapping resolves to an
    // AllScopes=true super-user session, so the Admin nav link renders. Bounded
    // poll, not a point-in-time check: the browser-session GET resolving does
    // not guarantee React has committed the allowedNav re-render on the very
    // next Playwright round trip.
    try {
      await memberPage.waitForSelector('nav.sidebar a[aria-label="Admin"]', {
        timeout: 5000,
        state: "attached",
      });
    } catch {
      const sessionRes = await apiFetchInPage(memberPage, "GET", "/api/v0/auth/browser-session");
      throw new Error(
        `GitHub-mapped "owner"-role session renders no Admin nav link after a 5s settle poll. browser-session (${sessionRes.status}): ${sessionRes.text}`,
      );
    }
    const session = await apiFetchInPage(memberPage, "GET", "/api/v0/auth/browser-session");
    if (session.status !== 200 || !/"all_scopes"\s*:\s*true/.test(session.text)) {
      throw new Error(`GitHub owner session is not all_scopes (browser-session ${session.status})`);
    }
    const admin = await apiFetchInPage(memberPage, "GET", "/api/v0/auth/admin/provider-configs");
    if (admin.status !== 200) {
      throw new Error(`GitHub owner session got ${admin.status} from the admin API, expected 200`);
    }
    return "DB-backed GitHub team -> owner mapping produced an all_scopes super-user session: Admin nav present, admin API 200";
  });
  if (memberContext) await memberContext.close();

  await step("shapeC_discovery_and_challenge_unaffected", () =>
    assertDiscoveryStillStatic(ctx.mcpBase),
  );

  await step("shapeC_mcp_still_works_via_personal_token", () =>
    assertMcpToolCallRowFiltered(ctx, personalToken),
  );

  await step("shapeC_mcp_setup_posture_is_token", () =>
    assertMcpSetupPostureIsSso(ctx.repoGoDir, ctx.mcpBase),
  );
}
