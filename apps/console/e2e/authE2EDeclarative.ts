// authE2EDeclarative.ts — proof helpers for ESHU_AUTH_PROVIDERS_DECLARATIVE_FILE
// startup reconciliation and its clean local-user fallback (#12777, epic
// #12773). The stack's API binary reads the declarative document at boot
// (go/internal/auth/declarative) and converges identity_provider_configs rows,
// revisions and group-role mappings, leaving each declared provider ACTIVE so
// its branded button appears on the login page with no Admin UI step. When
// the variable is unset, or declares zero enabled providers, reconciliation is
// a no-op and the deployment stays in local-user mode.
//
// The harness never boots the stack. It is handed the SAME document the stack
// booted with (ESHU_E2E_DECLARATIVE_FILE), parses it here, and asserts the live
// admin and pre-auth surfaces match; with no file it asserts the local-user
// fallback. apps/console/e2e/fixtures/declarative-providers.json is the
// document shape a compose overlay mounts for the declared run. Its GitHub
// entry (pc_declared_github) only surfaces on GET /api/v0/auth/providers when
// the stack also sets ESHU_AUTH_GITHUB_ENABLED=true.
import { readFile } from "node:fs/promises";

import {
  expectedSsoButtonText,
  type BrandedButtonExpectation,
  type BrandKey,
} from "./authE2EBranding.ts";

export type DeclarativeKind = "github" | "oidc" | "saml";

export interface DeclarativeMapping {
  readonly external_group: string;
  readonly role_id: string;
}

export interface DeclarativeProvider {
  readonly provider_config_id: string;
  readonly provider_kind: DeclarativeKind;
  readonly enabled?: boolean;
  readonly display_label?: string;
  readonly brand_preset?: BrandKey;
  readonly group_role_mappings?: readonly DeclarativeMapping[];
}

export interface DeclarativeFile {
  readonly providers: readonly DeclarativeProvider[];
}

const kinds: readonly string[] = ["github", "oidc", "saml"];
const brands: readonly string[] = ["github", "okta", "oidc", "saml"];

// providerConfigIdPattern mirrors declarative validProviderConfigID: 1-87
// lowercase ASCII characters from [a-z0-9_-], enforced for every entry,
// enabled or not.
const providerConfigIdPattern = /^[a-z0-9_-]{1,87}$/;

// inlineSecretKey matches a key that would carry secret material INLINE. The
// real document names secret FILES (client_secret_file, sp_private_key_file,
// sp_certificate_file, metadata_xml_file), and the server rejects unknown
// fields, so an inline secret key is refused here too.
const inlineSecretKey = /(secret|private_key|certificate|password|token)/i;

// parseDeclarativeFile validates a JSON declarative document the way the
// harness needs it: provider ids unique, kind/brand from the closed sets, no
// inline secret fields, GitHub entries carry a non-empty allowed_orgs, every
// mapping names an external group and a role. It also mirrors the Go loader's
// startup rules (go/internal/auth/declarative file.go and build.go): the id
// pattern for every entry, and for ENABLED entries no SAML group_role_mappings,
// github mappings shaped org/team with the org in allowed_orgs, and https
// endpoint URLs. YAML documents are not parsed here; the harness fixture is
// JSON.
export function parseDeclarativeFile(text: string): DeclarativeFile {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new Error("declarative file is not valid JSON");
  }
  const root = parsed as { providers?: unknown } | null;
  if (root === null || typeof root !== "object" || !Array.isArray(root.providers)) {
    throw new Error('declarative file must be an object with a "providers" array');
  }
  const seen = new Set<string>();
  const providers: DeclarativeProvider[] = root.providers.map((raw: unknown, index: number) => {
    const entry = raw as Record<string, unknown> | null;
    const where = `providers[${index}]`;
    if (entry === null || typeof entry !== "object" || Array.isArray(entry)) {
      throw new Error(`${where} is not an object`);
    }
    for (const key of Object.keys(entry)) {
      if (inlineSecretKey.test(key) && !key.endsWith("_file")) {
        throw new Error(`${where} carries inline secret field "${key}"; use a *_file reference`);
      }
    }
    const id = entry.provider_config_id;
    const kind = entry.provider_kind;
    if (typeof id !== "string" || id.trim() === "") {
      throw new Error(`${where} has no provider_config_id`);
    }
    const trimmedId = id.trim();
    if (!providerConfigIdPattern.test(trimmedId)) {
      throw new Error(
        `${where} provider_config_id must be 1-87 lowercase ASCII characters matching [a-z0-9_-]`,
      );
    }
    if (seen.has(trimmedId)) {
      throw new Error(`${where} repeats provider_config_id ${trimmedId}`);
    }
    seen.add(trimmedId);
    if (typeof kind !== "string" || !kinds.includes(kind)) {
      throw new Error(`${where} provider_kind must be one of ${kinds.join("|")}`);
    }
    if (entry.brand_preset !== undefined && !brands.includes(String(entry.brand_preset))) {
      throw new Error(`${where} brand_preset must be one of ${brands.join("|")}`);
    }
    if (kind === "github") {
      const orgs = entry.allowed_orgs;
      if (!Array.isArray(orgs) || orgs.length === 0) {
        throw new Error(`${where} is a github provider without allowed_orgs`);
      }
    }
    const mappings = parseMappings(entry.group_role_mappings, where);
    if (entry.enabled !== false) {
      validateEnabledEntry(entry, kind as DeclarativeKind, mappings, where);
    }
    return {
      provider_config_id: trimmedId,
      provider_kind: kind as DeclarativeKind,
      ...(typeof entry.enabled === "boolean" ? { enabled: entry.enabled } : {}),
      ...(typeof entry.display_label === "string" ? { display_label: entry.display_label } : {}),
      ...(entry.brand_preset !== undefined ? { brand_preset: entry.brand_preset as BrandKey } : {}),
      ...(mappings.length > 0 ? { group_role_mappings: mappings } : {}),
    };
  });
  return { providers };
}

// validateEnabledEntry applies the kind-specific startup rules the Go loader
// enforces only for enabled entries (a disabled entry may stay incomplete).
function validateEnabledEntry(
  entry: Record<string, unknown>,
  kind: DeclarativeKind,
  mappings: readonly DeclarativeMapping[],
  where: string,
): void {
  const urlFields: Record<DeclarativeKind, readonly string[]> = {
    oidc: ["issuer"],
    github: ["base_url", "api_base_url"],
    saml: ["metadata_url"],
  };
  for (const field of urlFields[kind]) {
    const raw = entry[field];
    if (typeof raw === "string" && raw.trim() !== "" && !isHttpsEndpoint(raw.trim())) {
      throw new Error(
        `${where} ${field} must be an https URL with a host and no userinfo or fragment`,
      );
    }
  }
  if (kind === "saml" && mappings.length > 0) {
    throw new Error(`${where} group_role_mappings is not supported for saml providers`);
  }
  if (kind === "github") {
    const orgs = new Set(
      (Array.isArray(entry.allowed_orgs) ? entry.allowed_orgs : [])
        .filter((org): org is string => typeof org === "string")
        .map((org) => org.trim().toLowerCase()),
    );
    mappings.forEach((mapping, index) => {
      const group = mapping.external_group.trim().toLowerCase();
      const slash = group.indexOf("/");
      const org = slash < 0 ? "" : group.slice(0, slash);
      const team = slash < 0 ? "" : group.slice(slash + 1);
      if (org === "" || team === "" || team.includes("/")) {
        throw new Error(
          `${where}.group_role_mappings[${index}] github external_group must be an org/team handle`,
        );
      }
      if (!orgs.has(org)) {
        throw new Error(
          `${where}.group_role_mappings[${index}] github org "${org}" is not in allowed_orgs`,
        );
      }
    });
  }
}

// isHttpsEndpoint mirrors validateProviderEndpointURL: https, a host, no
// userinfo (including empty `https://@host`), no fragment.
function isHttpsEndpoint(raw: string): boolean {
  try {
    const url = new URL(raw);
    const authority = raw.slice("https://".length).split(/[/?#]/, 1)[0] ?? "";
    return (
      url.protocol === "https:" &&
      url.hostname !== "" &&
      url.username === "" &&
      url.password === "" &&
      !authority.includes("@") &&
      url.hash === "" &&
      !raw.includes("#")
    );
  } catch {
    return false;
  }
}

function parseMappings(raw: unknown, where: string): DeclarativeMapping[] {
  if (raw === undefined) {
    return [];
  }
  if (!Array.isArray(raw)) {
    throw new Error(`${where}.group_role_mappings is not an array`);
  }
  return raw.map((item: unknown, index: number) => {
    const mapping = item as Record<string, unknown> | null;
    if (
      mapping === null ||
      typeof mapping !== "object" ||
      typeof mapping.external_group !== "string" ||
      mapping.external_group.trim() === "" ||
      typeof mapping.role_id !== "string" ||
      mapping.role_id.trim() === ""
    ) {
      throw new Error(`${where}.group_role_mappings[${index}] needs external_group and role_id`);
    }
    return { external_group: mapping.external_group, role_id: mapping.role_id };
  });
}

export async function loadDeclarativeFile(path: string): Promise<DeclarativeFile> {
  return parseDeclarativeFile(await readFile(path, "utf8"));
}

// enabledDeclarativeProviders mirrors declarative.File.EnabledProviders: an
// omitted enabled flag means true. The Go reconciler disables an active row for
// an explicit enabled: false entry (#12793) but never creates or updates one,
// so a disabled entry still contributes no expected provider here.
export function enabledDeclarativeProviders(file: DeclarativeFile): DeclarativeProvider[] {
  return file.providers.filter((provider) => provider.enabled !== false);
}

const defaultLabels: Record<DeclarativeKind, string> = {
  github: "GitHub",
  oidc: "Single sign-on (OIDC)",
  saml: "Single sign-on (SAML)",
};

// expectedBranding is the label and icon the public provider list must carry
// for one declared provider: the operator's display_label and brand_preset
// when set, else the protocol default (auth_providers_handler.go).
export function expectedBranding(provider: DeclarativeProvider): BrandedButtonExpectation {
  const label = provider.display_label?.trim() ? provider.display_label.trim() : undefined;
  return {
    label: label ?? defaultLabels[provider.provider_kind],
    brand: provider.brand_preset ?? provider.provider_kind,
  };
}

export function expectedBrandedButtons(file: DeclarativeFile): BrandedButtonExpectation[] {
  return enabledDeclarativeProviders(file).map(expectedBranding);
}

interface AdminProviderRow {
  readonly provider_config_id?: string;
  readonly provider_kind?: string;
  readonly status?: string;
  readonly display_label?: string;
  readonly brand_preset?: string;
  readonly managed_by?: string;
}

interface AdminMappingRow {
  readonly provider_config_id?: string;
  readonly role_id?: string;
  readonly status?: string;
}

function parseList<T>(text: string, key: string, name: string): T[] {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new Error(`${name} body is not valid JSON`);
  }
  const list = (parsed as Record<string, unknown> | null)?.[key];
  if (!Array.isArray(list)) {
    throw new Error(`${name} body has no "${key}" array`);
  }
  return list as T[];
}

// assertDeclarativeReconciled proves every enabled declared provider exists as
// an ACTIVE DB-managed row with the declared kind and branding, and that each
// declared mapping produced an active mapping for the same provider and role.
// External groups are stored hashed, so mappings are matched per
// (provider, role) with multiplicity.
export function assertDeclarativeReconciled(
  providerConfigsText: string,
  mappingsText: string,
  file: DeclarativeFile,
): string {
  const rows = parseList<AdminProviderRow>(
    providerConfigsText,
    "provider_configs",
    "provider-configs",
  );
  const mappings = parseList<AdminMappingRow>(mappingsText, "group_mappings", "idp-group-mappings");
  const problems: string[] = [];
  const declared = enabledDeclarativeProviders(file);
  for (const provider of declared) {
    const row = rows.find(
      (candidate) => candidate.provider_config_id === provider.provider_config_id,
    );
    if (row === undefined) {
      problems.push(`${provider.provider_config_id}: no reconciled row`);
      continue;
    }
    if (row.status !== "active") {
      problems.push(
        `${provider.provider_config_id}: status ${String(row.status)}, expected active`,
      );
    }
    // The Admin API reports the stored long-form kind (external_github,
    // external_oidc, external_saml); the declarative file uses the short kind.
    if (row.provider_kind !== `external_${provider.provider_kind}`) {
      problems.push(`${provider.provider_config_id}: kind ${String(row.provider_kind)}`);
    }
    if (row.managed_by === "environment") {
      problems.push(
        `${provider.provider_config_id}: reported environment-managed, expected a DB row`,
      );
    }
    const brand = expectedBranding(provider);
    if (provider.display_label !== undefined && row.display_label !== brand.label) {
      problems.push(`${provider.provider_config_id}: display_label ${String(row.display_label)}`);
    }
    if (provider.brand_preset !== undefined && row.brand_preset !== provider.brand_preset) {
      problems.push(`${provider.provider_config_id}: brand_preset ${String(row.brand_preset)}`);
    }
    for (const role of new Set((provider.group_role_mappings ?? []).map((m) => m.role_id))) {
      const want = (provider.group_role_mappings ?? []).filter((m) => m.role_id === role).length;
      const got = mappings.filter(
        (m) =>
          m.provider_config_id === provider.provider_config_id &&
          m.role_id === role &&
          (m.status === undefined || m.status === "active"),
      ).length;
      if (got < want) {
        problems.push(`${provider.provider_config_id}: ${got}/${want} active mappings to ${role}`);
      }
    }
  }
  if (problems.length > 0) {
    throw new Error(`declarative reconciliation mismatch: ${problems.join("; ")}`);
  }
  return `${declared.length} declared provider(s) reconciled active with branding and group mappings, no Admin UI step`;
}

// assertLocalFallback proves the unset/empty-file posture: no provider listed
// pre-auth, the local password form offered, no DB-backed provider rows, and
// no declarative mappings.
export function assertLocalFallback(
  postureText: string,
  providerConfigsText: string,
  mappingsText: string,
): string {
  const posture = JSON.parse(postureText) as {
    providers?: unknown[];
    local_login_offered?: boolean;
  };
  const rows = parseList<AdminProviderRow>(
    providerConfigsText,
    "provider_configs",
    "provider-configs",
  );
  const mappings = parseList<AdminMappingRow>(mappingsText, "group_mappings", "idp-group-mappings");
  const dbRows = rows.filter((row) => row.managed_by !== "environment");
  const problems: string[] = [];
  if (!Array.isArray(posture.providers) || posture.providers.length !== 0) {
    problems.push("pre-auth providers list is not empty");
  }
  if (posture.local_login_offered !== true) {
    problems.push("local_login_offered is not true");
  }
  if (dbRows.length !== 0) {
    problems.push(`${dbRows.length} DB-backed provider row(s) exist`);
  }
  if (mappings.length !== 0) {
    problems.push(`${mappings.length} group mapping(s) exist`);
  }
  if (problems.length > 0) {
    throw new Error(
      `local-user fallback expected with no declarative file: ${problems.join("; ")}`,
    );
  }
  return "no declarative file: zero providers pre-auth, local login offered, no DB provider rows or mappings";
}

// resolveDeclaredLiveOidcButton derives the expected login button label for the
// first enabled declared OIDC provider. Fails closed when a live declared OIDC
// round trip was requested without an enabled OIDC entry in the file.
export function resolveDeclaredLiveOidcButton(file: DeclarativeFile): string {
  const oidcProvider = file.providers.find(
    (provider) => provider.enabled !== false && provider.provider_kind === "oidc",
  );
  if (oidcProvider === undefined) {
    throw new Error(
      "ESHU_E2E_DECLARATIVE_LIVE_OIDC=true requires at least one enabled oidc provider in ESHU_E2E_DECLARATIVE_FILE",
    );
  }
  return expectedSsoButtonText(expectedBranding(oidcProvider).label);
}
