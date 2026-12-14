import { existsSync } from "node:fs";
import { resolve } from "node:path";

import { describe, expect, it } from "vitest";

import {
  assertDeclarativeReconciled,
  assertLocalFallback,
  enabledDeclarativeProviders,
  expectedBrandedButtons,
  expectedBranding,
  loadDeclarativeFile,
  parseDeclarativeFile,
  resolveDeclaredLiveOidcButton,
} from "./authE2EDeclarative.ts";

// The console vitest root is apps/console; accept the repo root too so the test
// resolves the committed fixture from either working directory.
const fixturePath =
  [
    resolve(process.cwd(), "e2e", "fixtures", "declarative-providers.json"),
    resolve(process.cwd(), "apps", "console", "e2e", "fixtures", "declarative-providers.json"),
  ].find((candidate) => existsSync(candidate)) ?? "missing-declarative-providers.json";

const doc = JSON.stringify({
  providers: [
    {
      provider_config_id: "pc_gh",
      provider_kind: "github",
      display_label: "GitHub",
      brand_preset: "github",
      allowed_orgs: ["example-org"],
      client_secret_file: "/run/secrets/gh",
      group_role_mappings: [{ external_group: "example-org/platform-team", role_id: "owner" }],
    },
    {
      provider_config_id: "pc_okta",
      provider_kind: "oidc",
      display_label: "Okta",
      brand_preset: "okta",
      issuer: "https://idp.example.com",
      group_role_mappings: [{ external_group: "admins", role_id: "owner" }],
    },
    { provider_config_id: "pc_off", provider_kind: "saml", enabled: false },
  ],
});

describe("parseDeclarativeFile", () => {
  it("parses the committed e2e fixture", async () => {
    const file = await loadDeclarativeFile(fixturePath);
    expect(file.providers.map((p) => p.provider_config_id)).toEqual([
      "pc_declared_github",
      "pc_declared_okta",
    ]);
    expect(expectedBrandedButtons(file)).toEqual([
      { label: "Declared GitHub", brand: "github" },
      { label: "Declared Okta", brand: "okta" },
    ]);
  });

  it("skips disabled entries when listing enabled providers", () => {
    const file = parseDeclarativeFile(doc);
    expect(enabledDeclarativeProviders(file).map((p) => p.provider_config_id)).toEqual([
      "pc_gh",
      "pc_okta",
    ]);
  });

  it("rejects inline secret fields but allows *_file references", () => {
    const inline = JSON.stringify({
      providers: [{ provider_config_id: "a", provider_kind: "oidc", client_secret: "hunter2" }],
    });
    expect(() => parseDeclarativeFile(inline)).toThrow('inline secret field "client_secret"');
    expect(() => parseDeclarativeFile(doc)).not.toThrow();
  });

  it("rejects bad structure with a named reason", () => {
    expect(() => parseDeclarativeFile("nope")).toThrow("not valid JSON");
    expect(() => parseDeclarativeFile("{}")).toThrow('"providers" array');
    expect(() =>
      parseDeclarativeFile(JSON.stringify({ providers: [{ provider_kind: "oidc" }] })),
    ).toThrow("no provider_config_id");
    expect(() =>
      parseDeclarativeFile(
        JSON.stringify({ providers: [{ provider_config_id: "a", provider_kind: "ldap" }] }),
      ),
    ).toThrow("provider_kind must be one of");
    expect(() =>
      parseDeclarativeFile(
        JSON.stringify({
          providers: [
            { provider_config_id: "a", provider_kind: "oidc" },
            { provider_config_id: "a", provider_kind: "oidc" },
          ],
        }),
      ),
    ).toThrow("repeats provider_config_id a");
    expect(() =>
      parseDeclarativeFile(
        JSON.stringify({ providers: [{ provider_config_id: "g", provider_kind: "github" }] }),
      ),
    ).toThrow("without allowed_orgs");
    expect(() =>
      parseDeclarativeFile(
        JSON.stringify({
          providers: [{ provider_config_id: "a", provider_kind: "oidc", brand_preset: "azure" }],
        }),
      ),
    ).toThrow("brand_preset must be one of");
    expect(() =>
      parseDeclarativeFile(
        JSON.stringify({
          providers: [
            {
              provider_config_id: "a",
              provider_kind: "oidc",
              group_role_mappings: [{ role_id: "owner" }],
            },
          ],
        }),
      ),
    ).toThrow("needs external_group and role_id");
  });
});

describe("parseDeclarativeFile Go startup rules", () => {
  const one = (entry: Record<string, unknown>): string =>
    JSON.stringify({ providers: [{ provider_kind: "oidc", ...entry }] });

  it("rejects a provider_config_id outside [a-z0-9_-]{1,87}, even when disabled", () => {
    for (const id of ["Okta", "pc okta", "pc.okta", "a".repeat(88)]) {
      expect(() => parseDeclarativeFile(one({ provider_config_id: id, enabled: false }))).toThrow(
        "provider_config_id must be 1-87 lowercase ASCII characters",
      );
    }
    expect(() => parseDeclarativeFile(one({ provider_config_id: "a".repeat(87) }))).not.toThrow();
  });

  it("accepts minimal disabled github kill-switch entries without allowed_orgs", () => {
    const disabledGithub = one({
      provider_config_id: "pc_github_main",
      provider_kind: "github",
      enabled: false,
    });
    const parsed = parseDeclarativeFile(disabledGithub);
    expect(parsed.providers).toEqual([
      { provider_config_id: "pc_github_main", provider_kind: "github", enabled: false },
    ]);
    expect(enabledDeclarativeProviders(parsed)).toEqual([]);
  });

  it("rejects group_role_mappings on an enabled saml provider but not a disabled one", () => {
    const saml = {
      provider_config_id: "pc_saml",
      provider_kind: "saml",
      group_role_mappings: [{ external_group: "admins", role_id: "owner" }],
    };
    expect(() => parseDeclarativeFile(one(saml))).toThrow(
      "group_role_mappings is not supported for saml providers",
    );
    expect(() => parseDeclarativeFile(one({ ...saml, enabled: false }))).not.toThrow();
  });

  it("rejects github mappings that are not org/team or whose org is not allowed", () => {
    const github = (external_group: string, orgs: string[] = ["Example-Org"]): string =>
      one({
        provider_config_id: "pc_gh",
        provider_kind: "github",
        allowed_orgs: orgs,
        group_role_mappings: [{ external_group, role_id: "owner" }],
      });
    for (const group of ["platform", "example-org/", "/team", "example-org/a/b"]) {
      expect(() => parseDeclarativeFile(github(group))).toThrow("must be an org/team handle");
    }
    expect(() => parseDeclarativeFile(github("other-org/team"))).toThrow(
      'github org "other-org" is not in allowed_orgs',
    );
    expect(() => parseDeclarativeFile(github("EXAMPLE-org/Team"))).not.toThrow();
  });

  it("rejects non-https, userinfo, fragment and hostless endpoint URLs on enabled entries", () => {
    const bad = [
      "http://idp.example.test",
      "https://user:pw@idp.example.test",
      "https://@idp.example.test",
      "https://idp.example.test/#frag",
      "https://",
      "not a url",
    ];
    for (const issuer of bad) {
      expect(() => parseDeclarativeFile(one({ provider_config_id: "pc_o", issuer }))).toThrow(
        "issuer must be an https URL with a host and no userinfo or fragment",
      );
    }
    expect(() =>
      parseDeclarativeFile(
        one({
          provider_config_id: "pc_g",
          provider_kind: "github",
          allowed_orgs: ["o"],
          base_url: "https://ok.example.test",
          api_base_url: "http://api.example.test",
        }),
      ),
    ).toThrow("api_base_url must be an https URL");
    expect(() =>
      parseDeclarativeFile(
        one({
          provider_config_id: "pc_s",
          provider_kind: "saml",
          metadata_url: "http://idp.example.test/metadata",
        }),
      ),
    ).toThrow("metadata_url must be an https URL");
    expect(() =>
      parseDeclarativeFile(
        one({ provider_config_id: "pc_o", issuer: "http://idp.example.test", enabled: false }),
      ),
    ).not.toThrow();
  });

  it("trims provider_config_id before duplicate detection and storage", () => {
    const parsed = parseDeclarativeFile(one({ provider_config_id: "  pc_trimmed  " }));
    expect(parsed.providers[0]?.provider_config_id).toBe("pc_trimmed");
    expect(() =>
      parseDeclarativeFile(
        JSON.stringify({
          providers: [
            { provider_config_id: "pc_dup", provider_kind: "oidc" },
            { provider_config_id: "  pc_dup  ", provider_kind: "oidc" },
          ],
        }),
      ),
    ).toThrow("repeats provider_config_id pc_dup");
  });
});

describe("expectedBranding", () => {
  it("uses the operator label and brand, else the protocol default", () => {
    const file = parseDeclarativeFile(doc);
    expect(expectedBranding(file.providers[0]!)).toEqual({ label: "GitHub", brand: "github" });
    expect(expectedBranding({ provider_config_id: "x", provider_kind: "oidc" })).toEqual({
      label: "Single sign-on (OIDC)",
      brand: "oidc",
    });
    expect(
      expectedBranding({ provider_config_id: "y", provider_kind: "saml", display_label: "  " }),
    ).toEqual({ label: "Single sign-on (SAML)", brand: "saml" });
  });
});

const activeRows = JSON.stringify({
  provider_configs: [
    {
      provider_config_id: "pc_gh",
      provider_kind: "external_github",
      status: "active",
      display_label: "GitHub",
      brand_preset: "github",
      managed_by: "database",
    },
    {
      provider_config_id: "pc_okta",
      provider_kind: "external_oidc",
      status: "active",
      display_label: "Okta",
      brand_preset: "okta",
      managed_by: "database",
    },
  ],
});
const mappingRows = JSON.stringify({
  group_mappings: [
    { provider_config_id: "pc_gh", role_id: "owner", status: "active" },
    { provider_config_id: "pc_okta", role_id: "owner", status: "active" },
  ],
});

describe("assertDeclarativeReconciled", () => {
  it("accepts active branded rows with their mappings", () => {
    expect(
      assertDeclarativeReconciled(activeRows, mappingRows, parseDeclarativeFile(doc)),
    ).toContain("2 declared provider(s) reconciled");
  });

  it("names a missing row, an inactive row, wrong branding, and a missing mapping", () => {
    const file = parseDeclarativeFile(doc);
    const rows = JSON.stringify({
      provider_configs: [
        {
          provider_config_id: "pc_gh",
          provider_kind: "external_github",
          status: "draft",
          display_label: "Other",
          brand_preset: "oidc",
          managed_by: "database",
        },
      ],
    });
    const empty = JSON.stringify({ group_mappings: [] });
    expect(() => assertDeclarativeReconciled(rows, empty, file)).toThrow(
      /pc_gh: status draft.*pc_gh: display_label Other.*pc_gh: brand_preset oidc.*pc_gh: 0\/1 active mappings to owner.*pc_okta: no reconciled row/,
    );
  });

  it("names a row stored with the wrong provider kind", () => {
    const rows = activeRows.replace('"external_oidc"', '"external_saml"');
    expect(() => assertDeclarativeReconciled(rows, mappingRows, parseDeclarativeFile(doc))).toThrow(
      "pc_okta: kind external_saml",
    );
  });

  it("rejects an environment-managed row standing in for a declared provider", () => {
    const rows = activeRows.replaceAll('"database"', '"environment"');
    expect(() => assertDeclarativeReconciled(rows, mappingRows, parseDeclarativeFile(doc))).toThrow(
      "reported environment-managed",
    );
  });

  it("rejects an unparseable list body", () => {
    expect(() => assertDeclarativeReconciled("x", mappingRows, parseDeclarativeFile(doc))).toThrow(
      "not valid JSON",
    );
    expect(() => assertDeclarativeReconciled("{}", mappingRows, parseDeclarativeFile(doc))).toThrow(
      'no "provider_configs" array',
    );
  });
});

describe("assertLocalFallback", () => {
  const posture = JSON.stringify({ providers: [], local_login_offered: true });
  const noRows = JSON.stringify({ provider_configs: [] });
  const noMappings = JSON.stringify({ group_mappings: [] });

  it("accepts the empty local-user posture and ignores environment-managed rows", () => {
    expect(assertLocalFallback(posture, noRows, noMappings)).toContain("local login offered");
    const envRow = JSON.stringify({
      provider_configs: [{ provider_config_id: "pc_env", managed_by: "environment" }],
    });
    expect(() => assertLocalFallback(posture, envRow, noMappings)).not.toThrow();
  });

  it("names every deviation from local-user mode", () => {
    const listed = JSON.stringify({ providers: [{}], local_login_offered: false });
    const dbRow = JSON.stringify({
      provider_configs: [{ provider_config_id: "pc", managed_by: "database" }],
    });
    const mapped = JSON.stringify({ group_mappings: [{}] });
    expect(() => assertLocalFallback(listed, dbRow, mapped)).toThrow(
      /providers list is not empty.*local_login_offered is not true.*1 DB-backed.*1 group mapping/,
    );
  });
});

describe("resolveDeclaredLiveOidcButton", () => {
  it("derives the button text from the first enabled declared OIDC provider", () => {
    expect(resolveDeclaredLiveOidcButton(parseDeclarativeFile(doc))).toBe("Continue with Okta");
    expect(
      resolveDeclaredLiveOidcButton({
        providers: [
          {
            provider_config_id: "pc_off",
            provider_kind: "oidc",
            enabled: false,
            display_label: "Off",
          },
          { provider_config_id: "pc_default", provider_kind: "oidc" },
        ],
      }),
    ).toBe("Continue with Single sign-on (OIDC)");
  });

  it("fails closed when no enabled OIDC provider is declared", () => {
    expect(() =>
      resolveDeclaredLiveOidcButton({
        providers: [
          { provider_config_id: "pc_gh", provider_kind: "github", display_label: "GitHub" },
          { provider_config_id: "pc_off", provider_kind: "oidc", enabled: false },
        ],
      }),
    ).toThrow("requires at least one enabled oidc provider");
  });
});
