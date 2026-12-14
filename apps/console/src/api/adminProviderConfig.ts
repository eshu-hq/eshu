// api/adminProviderConfig.ts
// Loaders and mutators for the DB-backed identity provider-config CRUD surface
// (#4966, epic #4962) consumed by the Admin -> Identity & Access -> Providers
// tab (#4967). Field names mirror the backend OpenAPI fragments verbatim
// (go/internal/query/openapi/paths/auth/admin_provider_configs.go,
//  openapi/components_provider_configs.go). No loader, mutator, or type here
// ever models a plaintext secret: has_secret, secret_fingerprint, and key_id
// are the only secret-adjacent fields, matching the backend's own leakage
// boundary (go/internal/query/admin_provider_config_leakage_test.go). Every
// secret input field (client_secret, sp_private_key, sp_certificate) is
// write-only and is sent to the backend but never read back from any
// response modeled here.
import type { AdminProvenance } from "./adminConsoleTypes";
import type { EshuApiClient } from "./client";

const PROVIDER_CONFIGS_PATH = "/api/v0/auth/admin/provider-configs";

// ---------------------------------------------------------------------------
// Read types — GET /api/v0/auth/admin/provider-configs[/{id}][/revisions]
// ---------------------------------------------------------------------------

// AdminProviderConfigKind is the vocabulary the GET responses use for
// provider_kind. Distinct from ProviderConfigFormKind (the create/update
// request vocabulary) — see toFormKind below for why the two differ.
export type AdminProviderConfigKind = "external_oidc" | "external_saml" | "external_github";

// AdminProviderConfigConfiguration is the non-secret settings blob. Only the
// fields relevant to the provider's kind are populated by the backend; the
// rest are absent, never null-filled.
export interface AdminProviderConfigConfiguration {
  readonly issuer?: string;
  readonly client_id?: string;
  readonly scopes?: readonly string[];
  readonly group_claim?: string;
  readonly redirect_url?: string;
  readonly metadata_url?: string;
  readonly metadata_xml?: string;
  readonly entity_id?: string;
  readonly group_attribute?: string;
  readonly service_provider_entity_id?: string;
  readonly service_provider_acs_url?: string;
  // GitHub (issue #5166, F-5): base_url/api_base_url identify a GitHub
  // Enterprise Server host (absent/empty for github.com); allowed_orgs is the
  // provider's org allow-list. client_id/scopes above are shared with OIDC.
  readonly base_url?: string;
  readonly api_base_url?: string;
  readonly allowed_orgs?: readonly string[];
}

export type ProviderBrandPreset = "github" | "okta" | "oidc" | "saml";
export type ProviderBrandPresetWrite = "" | ProviderBrandPreset;

export interface AdminProviderConfigItem {
  readonly provider_config_id: string;
  readonly provider_kind: AdminProviderConfigKind;
  readonly status: string; // "draft" | "active"
  readonly active_revision_id?: string;
  readonly configuration: AdminProviderConfigConfiguration;
  readonly display_label?: string;
  readonly brand_preset?: ProviderBrandPreset;
  readonly has_secret: boolean;
  readonly secret_fingerprint?: string;
  readonly key_id?: string;
  readonly shadowed_by_environment: boolean;
  readonly managed_by: string; // "database" | "environment"
  readonly created_at?: string;
  readonly updated_at?: string;
}

export interface AdminProviderConfigsResult {
  readonly items: readonly AdminProviderConfigItem[];
  readonly truncated: boolean;
  readonly provenance: AdminProvenance;
}

interface AdminProviderConfigsWire {
  readonly provider_configs?: readonly AdminProviderConfigItem[];
  readonly truncated?: boolean;
}

// loadProviderConfigs lists the tenant's DB-backed and env-registered
// provider configs. On a load error it returns an EMPTY list with
// provenance "unavailable" — never fabricated rows, matching the existing
// admin-panel convention (see AdminIdPGroupMappingsPanel doc comment).
export async function loadProviderConfigs(
  client: EshuApiClient,
): Promise<AdminProviderConfigsResult> {
  try {
    const resp = await client.getJson<AdminProviderConfigsWire>(PROVIDER_CONFIGS_PATH);
    return {
      items: resp.provider_configs ?? [],
      truncated: resp.truncated ?? false,
      provenance: "live",
    };
  } catch (err) {
    console.error("[adminProviderConfig] loadProviderConfigs failed", err);
    return { items: [], truncated: false, provenance: "unavailable" };
  }
}

export interface AdminProviderConfigRevisionItem {
  readonly revision_id: string;
  readonly status: string;
  readonly has_secret: boolean;
  readonly created_at?: string;
  readonly activated_at?: string;
  readonly superseded_at?: string;
}

interface AdminProviderConfigRevisionsWire {
  readonly revisions?: readonly AdminProviderConfigRevisionItem[];
}

export interface AdminProviderConfigRevisionsResult {
  readonly revisions: readonly AdminProviderConfigRevisionItem[];
  readonly provenance: AdminProvenance;
}

export async function loadProviderConfigRevisions(
  client: EshuApiClient,
  providerConfigId: string,
): Promise<AdminProviderConfigRevisionsResult> {
  try {
    const resp = await client.getJson<AdminProviderConfigRevisionsWire>(
      `${PROVIDER_CONFIGS_PATH}/${encodeURIComponent(providerConfigId)}/revisions`,
    );
    return { revisions: resp.revisions ?? [], provenance: "live" };
  } catch (err) {
    console.error("[adminProviderConfig] loadProviderConfigRevisions failed", err);
    return { revisions: [], provenance: "unavailable" };
  }
}

// ---------------------------------------------------------------------------
// Write types — POST create/update/revert/enable/disable/test-connection
// ---------------------------------------------------------------------------

// ProviderConfigFormKind is the create/update request body's provider_kind
// vocabulary ("oidc" | "saml" — go/internal/query/admin_provider_config_types.go
// adminProviderConfigWriteRequest). The backend deliberately uses a DIFFERENT
// vocabulary on read (AdminProviderConfigKind, "external_oidc" | "external_saml"
// — see admin_provider_config_build.go buildProviderConfigWrite's builtKind).
// toFormKind bridges the two so the same value can drive an edit form.
export type ProviderConfigFormKind = "oidc" | "saml" | "github";

export function toFormKind(kind: string | undefined): ProviderConfigFormKind {
  if (kind === "external_saml") return "saml";
  if (kind === "external_github") return "github";
  return "oidc";
}

export interface OIDCProviderConfigInput {
  readonly kind: "oidc";
  readonly providerConfigId?: string;
  readonly displayLabel?: string;
  readonly brandPreset?: ProviderBrandPresetWrite;
  readonly issuer: string;
  readonly clientId: string;
  readonly clientSecret: string;
  readonly scopes: readonly string[];
  readonly groupClaim: string;
  readonly redirectUrl: string;
}

export interface SAMLProviderConfigInput {
  readonly kind: "saml";
  readonly providerConfigId?: string;
  readonly displayLabel?: string;
  readonly brandPreset?: ProviderBrandPresetWrite;
  readonly metadataUrl: string;
  readonly metadataXml: string;
  readonly entityId: string;
  readonly groupAttribute: string;
  readonly serviceProviderEntityId: string;
  readonly serviceProviderAcsUrl: string;
  readonly spPrivateKey: string;
  readonly spCertificate: string;
}

// GitHubProviderConfigInput is one GitHub provider's typed create/update
// input (issue #5166, F-5). allowedOrgs is required and non-empty — a GitHub
// OAuth App can authenticate any GitHub account, so the org allow-list is the
// connector's only tenant boundary (mirrors githublogin.ProviderConfig).
// baseUrl/apiBaseUrl are blank for github.com and set only for a GitHub
// Enterprise Server host. redirectUrl is the fixed, deployment-wide GitHub
// callback (see githubCallbackUri), sent like OIDC's redirectUrl.
export interface GitHubProviderConfigInput {
  readonly kind: "github";
  readonly providerConfigId?: string;
  readonly displayLabel?: string;
  readonly brandPreset?: ProviderBrandPresetWrite;
  readonly clientId: string;
  readonly clientSecret: string;
  readonly baseUrl: string;
  readonly apiBaseUrl: string;
  readonly scopes: readonly string[];
  readonly allowedOrgs: readonly string[];
  readonly redirectUrl: string;
}

export type ProviderConfigInput =
  | OIDCProviderConfigInput
  | SAMLProviderConfigInput
  | GitHubProviderConfigInput;

// OIDCProviderConfigWireBody / SAMLProviderConfigWireBody are the exact JSON
// shapes adminProviderConfigWriteRequest expects (go/internal/query/admin/
// provider/config/types.go). provider_config_id is optional on both —
// omitted on update (the URL id wins) and on an edit-existing-row create.
export interface OIDCProviderConfigWireBody {
  readonly provider_kind: "oidc";
  readonly provider_config_id?: string;
  readonly display_label?: string;
  readonly brand_preset?: ProviderBrandPresetWrite;
  readonly issuer: string;
  readonly client_id: string;
  readonly client_secret: string;
  readonly scopes: readonly string[];
  readonly group_claim: string;
  readonly redirect_url: string;
}

export interface SAMLProviderConfigWireBody {
  readonly provider_kind: "saml";
  readonly provider_config_id?: string;
  readonly display_label?: string;
  readonly brand_preset?: ProviderBrandPresetWrite;
  readonly metadata_url: string;
  readonly metadata_xml: string;
  readonly entity_id: string;
  readonly group_attribute: string;
  readonly service_provider_entity_id: string;
  readonly service_provider_acs_url: string;
  readonly sp_private_key: string;
  readonly sp_certificate: string;
}

// GitHubProviderConfigWireBody is the exact JSON shape
// adminProviderConfigWriteRequest expects for a GitHub provider (issue
// #5166; see go/internal/query/admin/provider/config/build.go). base_url and
// api_base_url are always sent (empty string for github.com — the backend
// defaults them); allowed_orgs must be non-empty.
export interface GitHubProviderConfigWireBody {
  readonly provider_kind: "github";
  readonly provider_config_id?: string;
  readonly display_label?: string;
  readonly brand_preset?: ProviderBrandPresetWrite;
  readonly client_id: string;
  readonly client_secret: string;
  readonly base_url: string;
  readonly api_base_url: string;
  readonly scopes: readonly string[];
  readonly allowed_orgs: readonly string[];
  readonly redirect_url: string;
}

export type ProviderConfigWireBody =
  | OIDCProviderConfigWireBody
  | SAMLProviderConfigWireBody
  | GitHubProviderConfigWireBody;

// toWireBody maps a typed form input to the exact JSON field names
// adminProviderConfigWriteRequest expects. Exported for direct unit testing
// of the field-name mapping without a network mock. The return type is a
// discriminated union (not Record<string, unknown>) so a field-name typo or
// a missing required field fails at compile time.
export function toWireBody(input: ProviderConfigInput): ProviderConfigWireBody {
  const idField = input.providerConfigId ? { provider_config_id: input.providerConfigId } : {};
  const brandingFields: {
    display_label?: string;
    brand_preset?: ProviderBrandPresetWrite;
  } = {};
  if (input.displayLabel !== undefined) {
    brandingFields.display_label = input.displayLabel;
  }
  if (input.brandPreset !== undefined) {
    brandingFields.brand_preset = input.brandPreset;
  }
  if (input.kind === "oidc") {
    return {
      provider_kind: "oidc",
      ...idField,
      ...brandingFields,
      issuer: input.issuer,
      client_id: input.clientId,
      client_secret: input.clientSecret,
      scopes: input.scopes,
      group_claim: input.groupClaim,
      redirect_url: input.redirectUrl,
    };
  }
  if (input.kind === "github") {
    return {
      provider_kind: "github",
      ...idField,
      ...brandingFields,
      client_id: input.clientId,
      client_secret: input.clientSecret,
      base_url: input.baseUrl,
      api_base_url: input.apiBaseUrl,
      scopes: input.scopes,
      allowed_orgs: input.allowedOrgs,
      redirect_url: input.redirectUrl,
    };
  }
  return {
    provider_kind: "saml",
    ...idField,
    ...brandingFields,
    metadata_url: input.metadataUrl,
    metadata_xml: input.metadataXml,
    entity_id: input.entityId,
    group_attribute: input.groupAttribute,
    service_provider_entity_id: input.serviceProviderEntityId,
    service_provider_acs_url: input.serviceProviderAcsUrl,
    sp_private_key: input.spPrivateKey,
    sp_certificate: input.spCertificate,
  };
}

export interface ProviderConfigWriteResult {
  readonly provider_config_id: string;
  readonly revision_id: string;
  readonly status: string;
  readonly changed: boolean;
}

// ProviderConfigWriteOutcome never throws to the caller — a failed write
// (validation, conflict, keyring unavailable, managed-by-environment) is
// reported as ok:false with a display-safe message, mirroring the rest of
// this admin surface's "mutators return boolean/outcome, never throw"
// convention (see adminConsole.ts).
export interface ProviderConfigWriteOutcome {
  readonly ok: boolean;
  readonly result?: ProviderConfigWriteResult;
  readonly errorMessage?: string;
}

async function runWrite(
  label: string,
  run: () => Promise<ProviderConfigWriteResult>,
): Promise<ProviderConfigWriteOutcome> {
  try {
    const result = await run();
    return { ok: true, result };
  } catch (err) {
    console.error(`[adminProviderConfig] ${label} failed`, err);
    return {
      ok: false,
      errorMessage: err instanceof Error ? err.message : `${label} failed`,
    };
  }
}

// createProviderConfig — POST /api/v0/auth/admin/provider-configs. The
// resulting provider config is always a draft; it cannot be enabled until a
// test-connection call passes (see enableProviderConfig).
export async function createProviderConfig(
  client: EshuApiClient,
  input: ProviderConfigInput,
): Promise<ProviderConfigWriteOutcome> {
  return runWrite("createProviderConfig", () =>
    client.postJson<ProviderConfigWriteResult>(PROVIDER_CONFIGS_PATH, toWireBody(input)),
  );
}

// updateProviderConfig — POST /api/v0/auth/admin/provider-configs/{id}. Every
// call creates a new revision superseding the current one; the full secret
// must be resupplied (write-only secrets are never carried forward).
export async function updateProviderConfig(
  client: EshuApiClient,
  providerConfigId: string,
  input: ProviderConfigInput,
): Promise<ProviderConfigWriteOutcome> {
  return runWrite("updateProviderConfig", () =>
    client.postJson<ProviderConfigWriteResult>(
      `${PROVIDER_CONFIGS_PATH}/${encodeURIComponent(providerConfigId)}`,
      toWireBody(input),
    ),
  );
}

// enableProviderConfig — POST .../{id}/enable. The server re-runs
// test-connection synchronously for the current active revision and only
// activates the provider if it passes.
export async function enableProviderConfig(
  client: EshuApiClient,
  providerConfigId: string,
): Promise<ProviderConfigWriteOutcome> {
  return runWrite("enableProviderConfig", () =>
    client.postJson<ProviderConfigWriteResult>(
      `${PROVIDER_CONFIGS_PATH}/${encodeURIComponent(providerConfigId)}/enable`,
      {},
    ),
  );
}

// disableProviderConfig — POST .../{id}/disable. Idempotent.
export async function disableProviderConfig(
  client: EshuApiClient,
  providerConfigId: string,
): Promise<ProviderConfigWriteOutcome> {
  return runWrite("disableProviderConfig", () =>
    client.postJson<ProviderConfigWriteResult>(
      `${PROVIDER_CONFIGS_PATH}/${encodeURIComponent(providerConfigId)}/disable`,
      {},
    ),
  );
}

// ProviderConfigTestResult reports a test-connection outcome. `ran` is false
// only when the call itself could not be made (network/HTTP failure) — the
// drawer uses this to distinguish "test failed" from "could not run the
// test" in its notice text. `detail` never carries a secret (server-enforced;
// see AdminProviderConfigConnectionTestResult's doc comment).
export interface ProviderConfigTestResult {
  readonly ok: boolean;
  readonly detail?: string;
  readonly ran: boolean;
}

interface TestConnectionWire {
  readonly provider_config_id: string;
  readonly ok: boolean;
  readonly detail?: string;
}

// testProviderConfigConnection — POST .../{id}/test-connection. Requires the
// provider config to already exist server-side (it opens the stored sealed
// secret), so callers must create/save the draft first.
export async function testProviderConfigConnection(
  client: EshuApiClient,
  providerConfigId: string,
): Promise<ProviderConfigTestResult> {
  try {
    const resp = await client.postJson<TestConnectionWire>(
      `${PROVIDER_CONFIGS_PATH}/${encodeURIComponent(providerConfigId)}/test-connection`,
      {},
    );
    return { ok: resp.ok, detail: resp.detail, ran: true };
  } catch (err) {
    console.error("[adminProviderConfig] testProviderConfigConnection failed", err);
    return {
      ok: false,
      detail: err instanceof Error ? err.message : "connection test failed to run",
      ran: false,
    };
  }
}

// ---------------------------------------------------------------------------
// Client-side id + IdP-facing endpoint URI helpers
// ---------------------------------------------------------------------------

// Re-exported from adminProviderConfigEndpoints.ts (split out to keep this
// file under the 500-line cap). Every existing import site continues to
// import these from "adminProviderConfig" unchanged.
export {
  newClientProviderConfigId,
  oidcRedirectUri,
  githubCallbackUri,
  samlAcsUrl,
  samlServiceProviderEntityId,
} from "./adminProviderConfigEndpoints";

// deriveProviderLabel renders a human-readable label for a provider row:
// prefers the operator-configured display_label (#12774), then falls back to
// issuer (OIDC), entity_id (SAML), or base_url (GitHub Enterprise Server), and
// finally the opaque provider_config_id.
export function deriveProviderLabel(item: AdminProviderConfigItem): string {
  const custom = item.display_label?.trim() ?? "";
  if (custom.length > 0) {
    return custom;
  }
  const cfg = item.configuration ?? {};
  let raw: string | undefined;
  if (item.provider_kind === "external_saml") {
    raw = cfg.entity_id;
  } else if (item.provider_kind === "external_github") {
    raw = cfg.base_url;
  } else {
    raw = cfg.issuer;
  }
  const trimmed = raw?.trim() ?? "";
  return trimmed.length > 0 ? trimmed : item.provider_config_id;
}
