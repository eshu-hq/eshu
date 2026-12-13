// api/terraformCatalog.ts
// Bounded loaders for the Terraform provider and module catalogs (#12728):
// GET /api/v0/terraform/providers and GET /api/v0/terraform/modules. Both are
// keyset-paginated with an opaque next_cursor that the server ties to group_by,
// so callers must restart from page 1 whenever any filter or grouping changes.
// Version comparison is version_below or major_below, never both; the query
// type and the path builder each enforce that. Errors surface as
// EshuEnvelopeError: a 501 unsupported_capability or 503 backend_unavailable
// keeps its code and message, and terraformCatalogUnavailable picks those out
// so a panel can show an inline banner instead of a generic failure.
import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuApiHttpError } from "./client";
import type { EshuError, EshuTruth } from "./envelope";
import { EshuEnvelopeError } from "./envelope";
import type {
  TerraformCatalogTruth,
  TerraformExcludedSummary,
  TerraformModuleGroup,
  TerraformModulePage,
  TerraformModuleQuery,
  TerraformModuleRow,
  TerraformProviderGroup,
  TerraformProviderPage,
  TerraformProviderQuery,
  TerraformProviderRow,
  TerraformSemver,
} from "./terraformCatalogTypes";
import { TERRAFORM_MODULE_GROUP_BY, TERRAFORM_PROVIDER_GROUP_BY } from "./terraformCatalogTypes";

export const TERRAFORM_CATALOG_DEFAULT_LIMIT = 50;
export const TERRAFORM_CATALOG_MAX_LIMIT = 200;

const VERSION_BELOW = /^\d{1,9}(\.\d{1,9}){0,2}$/;
const UNAVAILABLE_CODES = new Set(["unsupported_capability", "backend_unavailable"]);

type Wire = Readonly<Record<string, unknown>>;

/** Reports whether text is a valid version_below bound (5, 5.10, or 5.10.3). */
export function isTerraformVersionBound(text: string): boolean {
  return VERSION_BELOW.test(text.trim());
}

/** Reports whether text is a valid major_below bound (a non-negative integer). */
export function isTerraformMajorBound(text: string): boolean {
  return /^\d{1,9}$/.test(text.trim());
}

export function terraformProvidersPath(query: TerraformProviderQuery): string {
  const params = new URLSearchParams();
  setText(params, "provider_source", query.providerSource);
  setText(params, "repo_id", query.repoId);
  setText(params, "source_kind", query.sourceKind);
  const comparison = query.comparison;
  if (comparison?.mode === "version_below") {
    params.set("version_below", checkedVersion(comparison.version));
  } else if (comparison?.mode === "major_below") {
    if (!Number.isInteger(comparison.major) || comparison.major < 0) {
      throw new RangeError("major_below must be a non-negative integer");
    }
    params.set("major_below", String(comparison.major));
  }
  return catalogPath("/api/v0/terraform/providers", params, query);
}

export function terraformModulesPath(query: TerraformModuleQuery): string {
  const params = new URLSearchParams();
  setText(params, "source", query.source);
  setText(params, "source_kind", query.sourceKind);
  if (query.versionBelow !== undefined && query.versionBelow.trim() !== "") {
    params.set("version_below", checkedVersion(query.versionBelow));
  }
  setText(params, "repo_id", query.repoId);
  return catalogPath("/api/v0/terraform/modules", params, query);
}

export async function loadTerraformProviders(
  client: EshuApiClient,
  query: TerraformProviderQuery,
  options: EshuApiRequestOptions = {},
): Promise<TerraformProviderPage> {
  const data = await catalogData(client, terraformProvidersPath(query), options);
  const groupBy = TERRAFORM_PROVIDER_GROUP_BY.find((value) => value === data.body.group_by);
  return {
    ...pageEnvelope(data.body, data.truth, query.limit),
    groupBy: groupBy ?? query.groupBy ?? "none",
    groups: records(data.body.groups).map(providerGroup),
    rows: records(data.body.providers).map(providerRow),
  };
}

export async function loadTerraformModules(
  client: EshuApiClient,
  query: TerraformModuleQuery,
  options: EshuApiRequestOptions = {},
): Promise<TerraformModulePage> {
  const data = await catalogData(client, terraformModulesPath(query), options);
  const groupBy = TERRAFORM_MODULE_GROUP_BY.find((value) => value === data.body.group_by);
  return {
    ...pageEnvelope(data.body, data.truth, query.limit),
    groupBy: groupBy ?? query.groupBy ?? "none",
    groups: records(data.body.groups).map(moduleGroup),
    rows: records(data.body.modules).map(moduleRow),
  };
}

/** The structured error when a catalog is unsupported or its store is down. */
export function terraformCatalogUnavailable(error: unknown): EshuError | null {
  if (error instanceof EshuEnvelopeError && UNAVAILABLE_CODES.has(error.error.code)) {
    return error.error;
  }
  return null;
}

function catalogPath(
  path: string,
  params: URLSearchParams,
  query: { readonly groupBy?: string; readonly limit?: number; readonly cursor?: string | null },
): string {
  if (query.groupBy !== undefined && query.groupBy !== "none")
    params.set("group_by", query.groupBy);
  if (query.limit !== undefined) {
    if (
      !Number.isInteger(query.limit) ||
      query.limit < 1 ||
      query.limit > TERRAFORM_CATALOG_MAX_LIMIT
    ) {
      throw new RangeError(`limit must be an integer between 1 and ${TERRAFORM_CATALOG_MAX_LIMIT}`);
    }
    params.set("limit", String(query.limit));
  }
  setText(params, "cursor", query.cursor ?? undefined);
  const search = params.toString();
  return search === "" ? path : `${path}?${search}`;
}

async function catalogData(
  client: EshuApiClient,
  path: string,
  options: EshuApiRequestOptions,
): Promise<{ readonly body: Wire; readonly truth: EshuTruth | null }> {
  let env;
  try {
    env = options.signal ? await client.get<Wire>(path, options) : await client.get<Wire>(path);
  } catch (error) {
    if (error instanceof EshuApiHttpError && (error.status === 501 || error.status === 503)) {
      throw new EshuEnvelopeError(
        error.error ?? {
          code: error.status === 501 ? "unsupported_capability" : "backend_unavailable",
          message: error.message,
        },
      );
    }
    throw error;
  }
  if (env.error) throw new EshuEnvelopeError(env.error);
  return { body: env.data ?? {}, truth: env.truth };
}

function pageEnvelope(body: Wire, truth: EshuTruth | null, limit: number | undefined) {
  const filters: Record<string, string> = {};
  const rawFilters = isRecord(body.filters) ? body.filters : {};
  for (const [key, value] of Object.entries(rawFilters)) {
    if (typeof value === "string") filters[key] = value;
  }
  return {
    count: int(body.count),
    excluded: excludedSummary(body.excluded_from_comparison),
    filters,
    limit: int(body.limit) || (limit ?? TERRAFORM_CATALOG_DEFAULT_LIMIT),
    nextCursor:
      body.truncated === true && typeof body.next_cursor === "string" && body.next_cursor !== ""
        ? body.next_cursor
        : null,
    partialReasons: Array.isArray(body.partial_reasons)
      ? body.partial_reasons.filter((reason): reason is string => typeof reason === "string")
      : [],
    truncated: body.truncated === true,
    truth: catalogTruth(truth),
  };
}

function excludedSummary(value: unknown): TerraformExcludedSummary {
  const record = isRecord(value) ? value : {};
  const bySpecKind: Record<string, number> = {};
  if (isRecord(record.by_spec_kind)) {
    for (const [kind, count] of Object.entries(record.by_spec_kind)) {
      if (typeof count === "number" && Number.isInteger(count) && count > 0)
        bySpecKind[kind] = count;
    }
  }
  return { bySpecKind, total: int(record.total) };
}

function catalogTruth(truth: EshuTruth | null): TerraformCatalogTruth | null {
  if (!truth) return null;
  return {
    capability: truth.capability,
    freshness: truth.freshness.state,
    level: truth.level,
    profile: truth.profile,
  };
}

function semver(record: Wire): TerraformSemver {
  return {
    rawVersion: str(record.raw_version),
    specKind: str(record.spec_kind),
    versionMajor: intOrNull(record.version_major),
    versionMinor: intOrNull(record.version_minor),
    versionPatch: intOrNull(record.version_patch),
  };
}

function providerRow(record: Wire): TerraformProviderRow {
  return {
    ...semver(record),
    constraints: str(record.constraints),
    generationId: str(record.generation_id),
    hashCount: int(record.hash_count),
    lineNumber: int(record.line_number),
    providerAlias: str(record.provider_alias),
    providerName: str(record.provider_name),
    providerSource: str(record.provider_source),
    relativePath: str(record.relative_path),
    repoId: str(record.repo_id),
    scopeId: str(record.scope_id),
    sourceKind: str(record.source_kind),
    updatedAt: str(record.updated_at),
  };
}

function providerGroup(record: Wire): TerraformProviderGroup {
  return {
    ...semver(record),
    declarationCount: int(record.declaration_count),
    exactCount: int(record.exact_count),
    maxVersion: str(record.max_version),
    minVersion: str(record.min_version),
    providerSource: str(record.provider_source),
    repoCount: int(record.repo_count),
    repoId: str(record.repo_id),
    sourceKinds: Array.isArray(record.source_kinds)
      ? record.source_kinds.filter((kind): kind is string => typeof kind === "string")
      : [],
  };
}

function moduleRow(record: Wire): TerraformModuleRow {
  return {
    ...semver(record),
    consumerCount: int(record.consumer_count),
    generationId: str(record.generation_id),
    lineNumber: int(record.line_number),
    moduleName: str(record.module_name),
    normalizedSource: str(record.normalized_source),
    relativePath: str(record.relative_path),
    repoId: str(record.repo_id),
    resolvedRepoId: str(record.resolved_repo_id),
    scopeId: str(record.scope_id),
    source: str(record.source),
    sourceKind: str(record.source_kind),
    updatedAt: str(record.updated_at),
  };
}

function moduleGroup(record: Wire): TerraformModuleGroup {
  return {
    ...semver(record),
    consumerCount: int(record.consumer_count),
    declarationCount: int(record.declaration_count),
    normalizedSource: str(record.normalized_source),
    repoId: str(record.repo_id),
    resolvedRepoId: str(record.resolved_repo_id),
    sourceKind: str(record.source_kind),
  };
}

function checkedVersion(version: string): string {
  const trimmed = version.trim();
  if (!VERSION_BELOW.test(trimmed)) {
    throw new RangeError("version_below must be digits separated by dots, such as 5 or 5.10.3");
  }
  return trimmed;
}

function setText(params: URLSearchParams, key: string, value: string | undefined): void {
  const trimmed = value?.trim() ?? "";
  if (trimmed !== "") params.set(key, trimmed);
}

function records(value: unknown): readonly Wire[] {
  return Array.isArray(value) ? value.filter(isRecord) : [];
}

function isRecord(value: unknown): value is Wire {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function str(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

function int(value: unknown): number {
  return typeof value === "number" && Number.isInteger(value) && value >= 0 ? value : 0;
}

function intOrNull(value: unknown): number | null {
  return typeof value === "number" && Number.isInteger(value) ? value : null;
}
