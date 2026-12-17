// eshuConsoleCatalogServices.ts
// Catalog roster loader for the console snapshot (see eshuConsoleSections.ts).
// It maps GET /api/v0/catalog into one row per workload and records the
// repo_id -> name map that later sections read from the shared context.

import type { EshuApiClient } from "./client";
import { EshuEnvelopeError } from "./envelope";
import type { ServiceRow } from "./eshuConsoleLive";
import type { SectionContext } from "./eshuConsoleSections";

export interface CatalogResponse {
  readonly count?: number;
  readonly limit?: number;
  readonly limitations?: readonly string[];
  readonly next_offset?: number | null;
  readonly offset?: number;
  readonly repositories?: readonly CatalogRecord[];
  readonly services?: readonly CatalogRecord[];
  readonly truncated?: boolean;
  readonly workloads_truncated?: boolean;
  readonly workloads?: readonly CatalogRecord[];
}
export interface CatalogRecord {
  readonly id?: string;
  readonly name?: string;
  readonly kind?: string;
  readonly repo_name?: string;
  readonly repo_id?: string;
  readonly repo_slug?: string;
  readonly environments?: readonly string[];
  readonly materialization_status?: string;
  readonly instance_count?: number;
  // "owned" | "unlinked" when served by the #12572 API; absent on older
  // servers, where ownership is derived from the repository fields instead.
  readonly ownership_status?: string;
  readonly tier?: string;
  readonly category?: string;
  readonly domain?: string;
  readonly language?: string;
}

// loadServices reads the catalog into the service/workload roster and harvests
// the repo_id -> human name map used by downstream sections (vulnerabilities).
// Because it mutates ctx.repoNames, the orchestrator awaits it before launching
// the vulnerabilities section.
export const SERVICE_CATALOG_TIMEOUT_MS = 30_000;

export async function loadServices(
  client: EshuApiClient,
  ctx: SectionContext,
): Promise<readonly ServiceRow[] | null> {
  const env = await client.get<CatalogResponse>("/api/v0/catalog?limit=2000&offset=0", {
    timeoutMs: SERVICE_CATALOG_TIMEOUT_MS,
  });
  if (env.error) throw new EshuEnvelopeError(env.error);
  const c = env.data ?? {};
  // workloads[] is the canonical roster and already contains every service, so
  // rendering services[] alongside it lists each service twice. services[] is
  // only read for servers that return no workloads[].
  const source = c.workloads && c.workloads.length > 0 ? c.workloads : (c.services ?? []);
  ctx.serviceCatalogSummary = {
    count: c.count ?? (c.repositories?.length ?? 0) + source.length,
    limit: c.limit ?? 2000,
    truncated: c.workloads_truncated ?? c.truncated ?? false,
  };
  if (env.truth) ctx.truth.services = env.truth;
  const lvl = env.truth?.level ?? "exact";
  const fresh = env.truth?.freshness.state ?? "fresh";
  // Harvest repo names from every collection, including the ones not rendered,
  // so downstream sections resolve as many repo ids as the catalog knows.
  for (const r of c.repositories ?? []) {
    harvestRepoName(ctx, r.repo_id?.trim() || r.id?.trim(), r.name?.trim() || r.repo_name?.trim());
  }
  for (const w of [...(c.workloads ?? []), ...(c.services ?? [])]) {
    harvestRepoName(ctx, w.repo_id?.trim(), w.repo_name?.trim() || w.name?.trim());
  }
  const rows = mapCatalogRecordsToServiceRows(source, lvl, fresh);
  return rows.length > 0 ? rows : null;
}

export function mapCatalogRecordsToServiceRows(
  source: readonly CatalogRecord[],
  lvl: ServiceRow["truth"],
  fresh: ServiceRow["freshness"],
): readonly ServiceRow[] {
  const byId = new Map<string, ServiceRow>();
  for (const w of source) {
    const repoId = w.repo_id?.trim() ?? "";
    const repoName = w.repo_name?.trim() ?? "";
    const id = w.id ?? w.name ?? "";
    if (id === "" || byId.has(id)) continue;
    const linked = repoId !== "" || repoName !== "";
    // Drop only pre-#5385 legacy unscoped workload:<name> shells that have no
    // owning repository, no instances, and no environments. Non-legacy unlinked
    // rows stay visible as Unlinked so indexed workloads are never hidden.
    if (
      !linked &&
      isLegacyUnscopedWorkloadId(id) &&
      (w.instance_count ?? 0) === 0 &&
      (w.environments?.length ?? 0) === 0
    ) {
      continue;
    }
    const ownershipStatus =
      w.ownership_status === "owned" || w.ownership_status === "unlinked"
        ? w.ownership_status
        : linked
          ? "owned"
          : "unlinked";
    const row: ServiceRow = {
      id,
      name: w.name ?? w.id ?? "",
      kind: w.kind ?? "service",
      repo: repoName || repoId,
      environments: w.environments ?? [],
      truth: lvl,
      freshness: fresh,
      ownershipStatus,
      ...(repoId ? { repoId } : {}),
      ...(w.instance_count !== undefined ? { instanceCount: w.instance_count } : {}),
      ...(w.materialization_status ? { materializationStatus: w.materialization_status } : {}),
      ...(w.tier ? { tier: w.tier } : {}),
      ...(w.category ? { category: w.category } : {}),
      ...(w.domain ? { domain: w.domain } : {}),
      ...(w.language ? { language: w.language } : {}),
    };
    byId.set(id, row);
  }
  // Drop only pre-#5385 legacy unscoped workload:<name> rows that have no
  // repository and are shadowed by an owned row of the same name. Scoped
  // same-name siblings and non-legacy unlinked workloads are never collapsed.
  const linkedNames = new Set<string>();
  for (const row of byId.values()) {
    if (row.repo !== "") linkedNames.add(normalizedName(row.name));
  }
  return [...byId.values()].filter(
    (row) =>
      row.repo !== "" ||
      !isLegacyUnscopedWorkloadId(row.id) ||
      !linkedNames.has(normalizedName(row.name)),
  );
}

function harvestRepoName(ctx: SectionContext, repoId?: string, name?: string): void {
  if (repoId && name && !ctx.repoNames.has(repoId)) ctx.repoNames.set(repoId, name);
}

// isLegacyUnscopedWorkloadId matches pre-#5385 unscoped "workload:<name>" ids
// (exactly one colon after the prefix). Repo-scoped ids carry "workload:<repo>:<name>".
function isLegacyUnscopedWorkloadId(id: string): boolean {
  const prefix = "workload:";
  return (
    id.startsWith(prefix) && id.length > prefix.length && id.indexOf(":", prefix.length) === -1
  );
}

function normalizedName(name: string): string {
  return name.trim().toLowerCase();
}
