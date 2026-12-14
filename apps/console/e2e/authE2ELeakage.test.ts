// Unit tests for the item-6 negative-leakage scan primitives (issue #4971).
//
// These cover the pure detection/guard logic — the part where a false pass is
// most dangerous — without needing a live stack: a leakage scan that scans an
// empty haystack, or scans for an empty needle, silently "proves" absence of a
// secret it never actually looked for.
import { describe, expect, it } from "vitest";

import {
  assertAdminReadsSucceeded,
  assertProbesNonEmpty,
  diffExpectedProviders,
  findLeakedProbes,
  scanSurfacesForLeakage,
  stripBootstrapBanner,
  validateAuthPostureBody,
  validateSetupStateBody,
} from "./authE2ELeakage.ts";

const bannerLog = [
  "eshu-1  | starting api",
  "eshu-1  | ================ ESHU BOOTSTRAP ADMIN CREDENTIAL (one-time) ================",
  "eshu-1  | username:      admin",
  "eshu-1  | password:      hunter2",
  "eshu-1  | recovery code: rec-code-xyz",
  "eshu-1  | This banner will not be shown again. Save these values now.",
  "eshu-1  | ==============================================================================",
  "eshu-1  | ready",
].join("\n");

describe("stripBootstrapBanner", () => {
  it("removes the one-time banner block so its sanctioned plaintext is not scanned", () => {
    const stripped = stripBootstrapBanner(bannerLog);
    expect(stripped).not.toContain("hunter2");
    expect(stripped).not.toContain("rec-code-xyz");
    expect(stripped).toContain("starting api");
    expect(stripped).toContain("ready");
    // The bootstrap credential inside the banner is no longer a finding...
    expect(findLeakedProbes(stripped, [{ label: "bootstrap password", value: "hunter2" }])).toEqual(
      [],
    );
  });

  it("still exposes the credential when it leaks OUTSIDE the banner (a real leak)", () => {
    const leaked = `${bannerLog}\neshu-1  | audit: password=hunter2 recorded`;
    const stripped = stripBootstrapBanner(leaked);
    expect(findLeakedProbes(stripped, [{ label: "bootstrap password", value: "hunter2" }])).toEqual(
      ["bootstrap password"],
    );
  });

  it("fails safe: a start marker with no terminating line leaves the log UNCHANGED", () => {
    const truncated = [
      "eshu-1  | ================ ESHU BOOTSTRAP ADMIN CREDENTIAL (one-time) ===",
      "eshu-1  | password:      hunter2",
    ].join("\n");
    expect(stripBootstrapBanner(truncated)).toBe(truncated);
  });

  it("returns the log unchanged when no banner is present", () => {
    expect(stripBootstrapBanner("eshu-1  | just normal logs\neshu-1  | ready")).toBe(
      "eshu-1  | just normal logs\neshu-1  | ready",
    );
  });
});

describe("findLeakedProbes", () => {
  it("returns the labels of every probe whose value occurs in the haystack", () => {
    const haystack = 'log line: password=hunter2 and client_secret="s3cr3t"';
    const leaked = findLeakedProbes(haystack, [
      { label: "bootstrap password", value: "hunter2" },
      { label: "client secret", value: "s3cr3t" },
      { label: "recovery code", value: "never-appears" },
    ]);
    expect(leaked).toEqual(["bootstrap password", "client secret"]);
  });

  it("finds nothing in a clean haystack", () => {
    expect(findLeakedProbes("nothing sensitive here", [{ label: "pw", value: "hunter2" }])).toEqual(
      [],
    );
  });

  it("never treats a blank probe value as a universal match", () => {
    // The critical false-pass guard: an empty needle must NOT 'match' every
    // surface — String.includes('') is always true, which would report every
    // secret as leaked (or, if inverted, mask a real leak).
    expect(findLeakedProbes("any text at all", [{ label: "empty", value: "" }])).toEqual([]);
    expect(findLeakedProbes("any text at all", [{ label: "whitespace", value: "   " }])).toEqual(
      [],
    );
  });
});

describe("assertProbesNonEmpty", () => {
  it("throws when any probe carries no real value, naming the offenders", () => {
    expect(() =>
      assertProbesNonEmpty([
        { label: "bootstrap password", value: "hunter2" },
        { label: "recovery code", value: "" },
        { label: "client secret", value: "   " },
      ]),
    ).toThrow(/recovery code, client secret/);
  });

  it("passes when every probe carries a real value", () => {
    expect(() => assertProbesNonEmpty([{ label: "pw", value: "hunter2" }])).not.toThrow();
  });
});

describe("assertAdminReadsSucceeded", () => {
  it("throws naming every admin read that did not return 200 (issue #5002 P2)", () => {
    expect(() =>
      assertAdminReadsSucceeded([
        { name: "audit events API", status: 200 },
        { name: "audit summary API", status: 401 },
        { name: "provider-configs API", status: 401 },
      ]),
    ).toThrow(/audit summary API=401.*provider-configs API=401/s);
  });

  it("passes when every admin read returned 200", () => {
    expect(() =>
      assertAdminReadsSucceeded([
        { name: "audit events API", status: 200 },
        { name: "provider-configs API", status: 200 },
      ]),
    ).not.toThrow();
  });
});

describe("scanSurfacesForLeakage", () => {
  it("reports each secret/surface pair where a secret leaked", () => {
    const findings = scanSurfacesForLeakage(
      [
        { name: "container logs", body: "started; password=hunter2" },
        { name: "status endpoint", body: '{"status":"ok"}' },
        { name: "audit events", body: '{"actor":"admin","secret":"s3cr3t"}' },
      ],
      [
        { label: "bootstrap password", value: "hunter2" },
        { label: "client secret", value: "s3cr3t" },
      ],
    );
    expect(findings).toEqual([
      "bootstrap password leaked into container logs",
      "client secret leaked into audit events",
    ]);
  });

  it("returns no findings when every surface is clean", () => {
    const findings = scanSurfacesForLeakage(
      [
        { name: "container logs", body: "started; all good" },
        { name: "DOM", body: "<html>dashboard</html>" },
      ],
      [{ label: "bootstrap password", value: "hunter2" }],
    );
    expect(findings).toEqual([]);
  });
});

const preAuthProbes = [
  { label: "setup token", value: "e2e-setup-token-0123456789abcdef0123456789abcdef" },
  { label: "issuer host", value: "idp.example.com" },
  { label: "org name", value: "example-org" },
  { label: "client secret", value: "unused-provider-secret-e2e" },
];

// pageEnvelope is the pagination fields GET /api/v0/auth/providers always emits
// beside "providers" (auth_providers_handler.go authPosturePageJSON).
function pageEnvelope(count: number): Record<string, unknown> {
  return {
    count,
    limit: 50,
    offset: 0,
    truncated: false,
    next_offset: null,
    pagination: {
      mode: "offset",
      returned: count,
      limit: 50,
      total_count: count,
      total_count_accuracy: "exact",
      total_pages: 1,
      current_page: 1,
      has_more: false,
    },
  };
}

const brandedPosture = JSON.stringify({
  ...pageEnvelope(2),
  providers: [
    {
      provider_config_id: "pc_okta",
      display_label: "Okta",
      provider_kind: "oidc",
      icon_hint: "okta",
    },
    {
      provider_config_id: "pc_github",
      display_label: "GitHub",
      provider_kind: "github",
      icon_hint: "github",
    },
  ],
  local_login_offered: true,
  self_service_tokens_offered: true,
});

describe("validateAuthPostureBody", () => {
  it("accepts the branded GitHub and Okta providers with only allowlisted fields", () => {
    expect(validateAuthPostureBody(brandedPosture, preAuthProbes)).toEqual([]);
  });

  it("accepts the empty local-fallback posture", () => {
    const body = JSON.stringify({
      ...pageEnvelope(0),
      providers: [],
      local_login_offered: true,
      self_service_tokens_offered: true,
    });
    expect(validateAuthPostureBody(body, preAuthProbes)).toEqual([]);
  });

  it("accepts a truncated page that carries next_offset and next_args", () => {
    const envelope = pageEnvelope(1) as { pagination: Record<string, unknown> };
    const body = JSON.stringify({
      ...envelope,
      truncated: true,
      next_offset: 1,
      pagination: {
        ...envelope.pagination,
        total_count: 2,
        total_count_accuracy: "lower_bound",
        total_pages: 2,
        has_more: true,
        next_args: { offset: 1 },
      },
      providers: [
        { provider_config_id: "pc", display_label: "X", provider_kind: "oidc", icon_hint: "oidc" },
      ],
      local_login_offered: true,
      self_service_tokens_offered: true,
    });
    expect(validateAuthPostureBody(body, preAuthProbes)).toEqual([]);
  });

  it("rejects an unexpected key inside the pagination block or its next_args", () => {
    const envelope = pageEnvelope(0) as { pagination: Record<string, unknown> };
    const body = JSON.stringify({
      ...envelope,
      pagination: {
        ...envelope.pagination,
        issuer: "https://idp.example.com",
        next_args: { offset: 1, org: "example-org" },
      },
      providers: [],
      local_login_offered: true,
      self_service_tokens_offered: true,
    });
    const problems = validateAuthPostureBody(body, preAuthProbes);
    expect(problems).toContain('GET /api/v0/auth/providers pagination: unexpected field "issuer"');
    expect(problems).toContain(
      'GET /api/v0/auth/providers pagination next_args: unexpected field "org"',
    );
  });

  it("flags a missing or malformed pagination envelope", () => {
    const body = JSON.stringify({
      providers: [],
      local_login_offered: true,
      self_service_tokens_offered: true,
      count: "0",
      limit: 50,
      offset: 0,
      truncated: false,
      next_offset: "1",
      pagination: { mode: "cursor" },
    });
    const problems = validateAuthPostureBody(body, preAuthProbes);
    expect(problems).toContain('GET /api/v0/auth/providers: "count" is not a number');
    expect(problems).toContain('GET /api/v0/auth/providers: "next_offset" is not a number or null');
    expect(problems).toContain('GET /api/v0/auth/providers pagination: "total_count" is missing');
    expect(problems).toContain('GET /api/v0/auth/providers pagination: "mode" is not "offset"');
    expect(
      validateAuthPostureBody(
        '{"providers":[],"local_login_offered":true,"self_service_tokens_offered":true}',
        preAuthProbes,
      ),
    ).toContain('GET /api/v0/auth/providers: "pagination" is not an object');
  });

  it("names an extra provider field such as an issuer or org leak", () => {
    const body = JSON.stringify({
      ...pageEnvelope(1),
      providers: [
        {
          provider_config_id: "pc_okta",
          display_label: "Okta",
          provider_kind: "oidc",
          icon_hint: "okta",
          issuer: "https://idp.example.com",
        },
      ],
      local_login_offered: true,
      self_service_tokens_offered: true,
    });
    const problems = validateAuthPostureBody(body, preAuthProbes);
    expect(problems).toContain(
      'GET /api/v0/auth/providers providers[0]: unexpected field "issuer"',
    );
    expect(problems).toContain("GET /api/v0/auth/providers: issuer host appears in the body");
  });

  it("flags a forbidden value hidden inside an allowed field", () => {
    const body = brandedPosture.replace('"GitHub"', '"example-org GitHub"');
    expect(validateAuthPostureBody(body, preAuthProbes)).toContain(
      "GET /api/v0/auth/providers: org name appears in the body",
    );
  });

  it("flags an unexpected top-level field and an icon hint outside the brand set", () => {
    const body = JSON.stringify({
      ...pageEnvelope(1),
      providers: [
        { provider_config_id: "pc", display_label: "X", provider_kind: "oidc", icon_hint: "ldap" },
      ],
      local_login_offered: true,
      self_service_tokens_offered: true,
      tenant_name: "example-org",
    });
    const problems = validateAuthPostureBody(body, preAuthProbes);
    expect(problems).toContain('GET /api/v0/auth/providers: unexpected field "tenant_name"');
    expect(problems).toContain(
      'GET /api/v0/auth/providers providers[0]: icon_hint "ldap" is outside the brand set',
    );
  });

  it("flags non-boolean posture flags and a non-array provider list", () => {
    const body = JSON.stringify({
      ...pageEnvelope(0),
      providers: "none",
      local_login_offered: "yes",
      self_service_tokens_offered: true,
    });
    const problems = validateAuthPostureBody(body, preAuthProbes);
    expect(problems).toContain('GET /api/v0/auth/providers: "providers" is not an array');
    expect(problems).toContain(
      'GET /api/v0/auth/providers: "local_login_offered" is not a boolean',
    );
  });

  it("rejects an unparseable body instead of passing vacuously", () => {
    expect(validateAuthPostureBody("<html>", preAuthProbes)).toEqual([
      "GET /api/v0/auth/providers: body is not valid JSON",
    ]);
  });
});

describe("validateSetupStateBody", () => {
  it("accepts the generated-credential, setup-token and sealed states", () => {
    for (const claim_mode of ["generated_credential", "setup_token", "sealed"]) {
      const body = JSON.stringify({
        needs_setup: claim_mode !== "sealed",
        bootstrap_mode: "generated",
        claim_mode,
      });
      expect(validateSetupStateBody(body, preAuthProbes)).toEqual([]);
    }
  });

  it("flags the raw setup token riding in an extra field", () => {
    const body = JSON.stringify({
      needs_setup: true,
      bootstrap_mode: "generated",
      claim_mode: "setup_token",
      setup_token: preAuthProbes[0]!.value,
    });
    const problems = validateSetupStateBody(body, preAuthProbes);
    expect(problems).toContain('GET /api/v0/auth/setup-state: unexpected field "setup_token"');
    expect(problems).toContain("GET /api/v0/auth/setup-state: setup token appears in the body");
  });

  it("flags a claim_mode outside the closed set and a non-boolean needs_setup", () => {
    const body = JSON.stringify({
      needs_setup: "true",
      bootstrap_mode: "generated",
      claim_mode: "x",
    });
    const problems = validateSetupStateBody(body, preAuthProbes);
    expect(problems).toContain('GET /api/v0/auth/setup-state: "needs_setup" is not a boolean');
    expect(problems).toContain(
      'GET /api/v0/auth/setup-state: "claim_mode" is missing or outside generated_credential|setup_token|sealed',
    );
  });
});

describe("diffExpectedProviders", () => {
  const expected = [
    { display_label: "GitHub", icon_hint: "github" },
    { display_label: "Okta", icon_hint: "okta" },
  ];

  it("matches the branded set regardless of order", () => {
    expect(diffExpectedProviders(brandedPosture, expected)).toEqual([]);
  });

  it("reports a missing or re-branded provider", () => {
    const body = brandedPosture.replace('"icon_hint":"okta"', '"icon_hint":"oidc"');
    expect(diffExpectedProviders(body, expected)).toEqual([
      "providers: branded set [GitHub|github, Okta|oidc] != expected [GitHub|github, Okta|okta]",
    ]);
  });

  it("reports an unparseable body", () => {
    expect(diffExpectedProviders("nope", expected)).toEqual([
      "providers: cannot compare branded providers; body unparseable",
    ]);
  });
});
