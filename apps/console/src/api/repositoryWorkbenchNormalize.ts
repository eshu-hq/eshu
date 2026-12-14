// api/repositoryWorkbenchNormalize.ts
// Defensive wire -> UI normalizers for the /repositories workbench reads
// (#12804). Never fabricates counts: absent numbers stay null or 0 as the
// contract documents, and paging signals come only from the wire.

import type {
  DeployedInfraItem,
  DeployedInfraKind,
  DeployedInfraPage,
  LanguageInventoryPage,
  ManifestDependenciesPage,
  ManifestDependencyScope,
  RepositoriesByLanguagePage,
  RepositoryContextSummary,
  RepositoryCoverage,
} from "./repositoryWorkbenchTypes";

type Rec = Record<string, unknown>;

function rec(v: unknown): Rec {
  return v !== null && typeof v === "object" && !Array.isArray(v) ? (v as Rec) : {};
}
function arr(v: unknown): readonly unknown[] {
  return Array.isArray(v) ? v : [];
}
function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}
function optStr(v: unknown): string | null {
  const s = str(v).trim();
  return s === "" ? null : s;
}
function optNum(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? v : null;
}
function num(v: unknown): number {
  return optNum(v) ?? 0;
}
function strList(v: unknown): readonly string[] {
  return arr(v).filter((x): x is string => typeof x === "string" && x.trim() !== "");
}

// nextOffsetFrom honours next_offset only while truncated is true, so a
// contradictory terminal page can never offer a Next button.
function nextOffsetFrom(r: Rec, truncated: boolean): number | null {
  if (!truncated) return null;
  const direct = optNum(r.next_offset);
  if (direct !== null) return direct;
  return optNum(rec(rec(r.pagination).next_args).offset);
}

function languageCounts(
  v: unknown,
): readonly { readonly language: string; readonly fileCount: number }[] {
  return arr(v)
    .map((raw) => rec(raw))
    .map((row) => ({ language: str(row.language), fileCount: num(row.file_count) }))
    .filter((row) => row.language !== "");
}

export function normalizeLanguageInventory(raw: unknown): LanguageInventoryPage {
  const r = rec(raw);
  const truncated = r.truncated === true;
  return {
    languages: arr(r.languages)
      .map((row) => rec(row))
      .map((row) => ({
        language: str(row.language),
        repositoryCount: num(row.repository_count),
        fileCount: num(row.file_count),
        lastIndexedAt: optStr(row.last_indexed_at),
      }))
      .filter((row) => row.language !== ""),
    limit: num(r.limit),
    offset: num(r.offset),
    truncated,
    nextOffset: nextOffsetFrom(r, truncated),
  };
}

export function normalizeRepositoriesByLanguage(raw: unknown): RepositoriesByLanguagePage {
  const r = rec(raw);
  const truncated = r.truncated === true;
  return {
    language: str(r.language),
    normalizedLanguages: strList(r.normalized_languages),
    repositoryCount: num(r.repository_count),
    fileCount: num(r.file_count),
    lastIndexedAt: optStr(r.last_indexed_at),
    repositories: arr(r.repositories)
      .map((row) => rec(row))
      .map((row) => ({
        id: str(row.id),
        name: str(row.name) || str(row.id),
        repoSlug: str(row.repo_slug),
        fileCount: optNum(row.file_count),
        languages: languageCounts(row.languages),
        lastIndexedAt: optStr(row.last_indexed_at),
      }))
      .filter((row) => row.id !== ""),
    limit: num(r.limit),
    offset: num(r.offset),
    truncated,
    nextOffset: nextOffsetFrom(r, truncated),
  };
}

function scopeOf(v: unknown): ManifestDependencyScope {
  return v === "dev" || v === "test" ? v : "runtime";
}

export function normalizeManifestDependencies(raw: unknown): ManifestDependenciesPage {
  const r = rec(raw);
  const truncated = r.truncated === true;
  const cursor = rec(r.next_cursor);
  const afterObservedAt = str(cursor.after_observed_at).trim();
  const afterFactId = str(cursor.after_fact_id).trim();
  const freshness = str(rec(r.freshness).freshness_state);
  const dependencies = arr(r.dependencies)
    .map((row) => rec(row))
    .map((row) => ({
      packageName: str(row.package_name),
      declaredRange: str(row.declared_range),
      manifestFile: str(row.manifest_file),
      ecosystem: str(row.ecosystem),
      packageManager: str(row.package_manager),
      section: str(row.section),
      scope: scopeOf(row.scope),
      factId: str(row.fact_id),
      observedAt: optStr(row.observed_at),
    }))
    .filter((row) => row.packageName !== "");
  return {
    repositoryId: str(r.repository_id),
    dependencies,
    count: optNum(r.count) ?? dependencies.length,
    limit: num(r.limit),
    truncated,
    includeDevDependencies: r.include_dev_dependencies === true,
    // The keyset pair is only usable when both halves are present.
    nextCursor:
      truncated && afterObservedAt !== "" && afterFactId !== ""
        ? { afterObservedAt, afterFactId }
        : null,
    freshnessState: freshness === "fresh" || freshness === "unavailable" ? freshness : "",
  };
}

function kindOf(v: unknown): DeployedInfraKind {
  return v === "terraform_state_resource" || v === "dns_record" ? v : "cloud_resource";
}

export function normalizeDeployedInfra(raw: unknown): DeployedInfraPage {
  const r = rec(raw);
  const truncated = r.truncated === true;
  const items: DeployedInfraItem[] = arr(r.items)
    .map((row) => rec(row))
    .map((row) => ({
      kind: kindOf(row.kind),
      uid: str(row.uid) || str(row.id),
      name: str(row.name) || str(row.record_name),
      resourceType: str(row.resource_type),
      provider: str(row.provider),
      accountId: str(row.account_id),
      region: str(row.region),
      environment: str(row.environment),
      state: str(row.state),
      recordType: str(row.record_type),
      provenanceHops: strList(row.provenance_hops),
    }))
    .filter((row) => row.uid !== "");
  const summaryRec = r.summary === undefined ? null : rec(r.summary);
  const partialReasons = strList(r.partial_reasons);
  const totalIsLowerBound =
    partialReasons.includes("candidate_cap_reached") ||
    rec(r.pagination).total_count_accuracy === "lower_bound";
  return {
    repositoryId: str(r.repository_id),
    repositoryName: str(r.repository_name),
    items,
    summary: summaryRec
      ? {
          totalItems: num(summaryRec.total_items),
          cloudResourceCount: num(summaryRec.cloud_resource_count),
          terraformStateResourceCount: num(summaryRec.terraform_state_resource_count),
          dnsRecordCount: num(summaryRec.dns_record_count),
          truncated: summaryRec.truncated === true,
          totalIsLowerBound,
        }
      : null,
    limit: num(r.limit),
    truncated,
    nextCursor: truncated ? str(r.next_cursor).trim() : "",
    partialReasons,
  };
}

export function normalizeCoverage(raw: unknown): RepositoryCoverage {
  const r = rec(raw);
  return {
    completenessState: str(r.completeness_state) || "unknown",
    graphAvailable: r.graph_available === true,
    serverContentAvailable: r.server_content_available === true,
    graphGapCount: num(r.graph_gap_count),
    contentGapCount: num(r.content_gap_count),
    fileCount: num(r.file_count),
    entityCount: num(r.entity_count),
    contentLastIndexedAt: str(r.content_last_indexed_at),
    languages: languageCounts(r.languages),
    languagesTruncated: r.languages_truncated === true,
  };
}

export function normalizeContextSummary(raw: unknown): RepositoryContextSummary {
  const r = rec(raw);
  const breakdown = Object.entries(rec(r.language_breakdown))
    .map(([language, count]) => ({ language, count: num(count) }))
    .sort((a, b) => b.count - a.count || a.language.localeCompare(b.language));
  return {
    fileCount: optNum(r.file_count),
    workloadCount: optNum(r.workload_count),
    platformCount: optNum(r.platform_count),
    dependencyCount: optNum(r.dependency_count),
    relationshipCount: arr(r.relationships).length,
    consumerCount: arr(r.consumers).length,
    languageBreakdown: breakdown,
    partialReasons: strList(r.partial_reasons),
  };
}
