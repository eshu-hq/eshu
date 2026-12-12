// api/repoCatalog.ts
// Repository browser loaders. Repo list comes from GET /api/v0/repositories;
// per-repo detail from GET /api/v0/repositories/{id}/stats and /story. Defensive
// over response shape (see GET /api/v0/openapi.json); never fabricates counts.

import type { EshuApiClient } from "./client";
import { EshuEnvelopeError } from "./envelope";

export type RepoRole = "service" | "iac" | "library" | "repository";

export interface RepoListItem {
  readonly id: string;
  readonly name: string;
  readonly repoSlug: string;
  readonly remoteUrl: string;
  readonly isDependency: boolean;
  readonly groupKey: string;
  readonly groupSource: string;
  readonly groupTruth: string;
  readonly groupKind: string;
  readonly groupReason: string;
  // Additive fields from the repository list contract. loadRepositoryCatalog
  // always normalizes them, so older servers that omit the wire fields still
  // produce a role, a workload count, and platform lists. They stay optional
  // on the type so existing in-repo fixtures that build a RepoListItem by
  // hand keep compiling; readers should use the repoRole / repoPlatforms /
  // repoInfraFamilies / repoWorkloadCount helpers for the fallback rules.
  readonly role?: RepoRole;
  // True when the wire response supplied a valid role; false when the loader
  // fell back because an older server omitted it, so summary tiles can avoid
  // presenting missing server role counts as zero.
  readonly roleReported?: boolean;
  readonly workloadCount?: number;
  readonly platforms?: readonly string[];
  readonly infraFamilies?: readonly string[];
}

export function hasReportedRepoRole(repo: RepoListItem): boolean {
  if (typeof repo.roleReported === "boolean") return repo.roleReported;
  return (
    repo.role === "service" ||
    repo.role === "iac" ||
    repo.role === "library" ||
    repo.role === "repository"
  );
}

export function repoRole(repo: RepoListItem): RepoRole {
  if (
    repo.role === "service" ||
    repo.role === "iac" ||
    repo.role === "library" ||
    repo.role === "repository"
  ) {
    return repo.role;
  }
  return repo.isDependency ? "library" : "repository";
}

export function repoWorkloadCount(repo: RepoListItem): number {
  return typeof repo.workloadCount === "number" && Number.isFinite(repo.workloadCount)
    ? repo.workloadCount
    : 0;
}

export function repoPlatforms(repo: RepoListItem): readonly string[] {
  return repo.platforms ?? [];
}

export function repoInfraFamilies(repo: RepoListItem): readonly string[] {
  return repo.infraFamilies ?? [];
}

export interface RepoStats {
  readonly fileCount: number | null;
  readonly entityCount: number | null;
  readonly languages: readonly string[];
  readonly entityTypes: readonly string[];
  readonly coverageState: string;
}

export interface RepoDetail {
  readonly id: string;
  readonly name: string;
  readonly stats: RepoStats;
  readonly story: string;
  readonly highlights: readonly string[];
  readonly workloads: readonly string[];
  readonly platforms: readonly string[];
  readonly infraFamilies: readonly string[];
  readonly dependencyCount: number | null;
  readonly remoteUrl: string;
  readonly limitations: readonly string[];
  readonly provenance: "live" | "empty" | "unavailable";
}

export interface RepositoryCatalog {
  readonly completeness: "complete" | "truncated";
  readonly repositories: readonly RepoListItem[];
  readonly warning: string;
}

interface RepoRecord {
  readonly id?: string;
  readonly name?: string;
  readonly repo_slug?: string;
  readonly remote_url?: string;
  readonly is_dependency?: boolean;
  readonly group_key?: string;
  readonly group_source?: string;
  readonly group_truth?: string;
  readonly group_kind?: string;
  readonly group_reason?: string;
  readonly role?: string;
  readonly workload_count?: number;
  readonly platforms?: readonly unknown[];
  readonly infra_families?: readonly unknown[];
}
interface RepoListResponse {
  readonly repositories?: readonly RepoRecord[];
  readonly truncated?: boolean;
  readonly offset?: number;
}

// API max page size for GET /api/v0/repositories (repositoryListMaxLimit in the
// query handler). Larger values are clamped server-side, so request exactly the
// cap to page through a large stack in the fewest round trips.
const REPOSITORY_PAGE_LIMIT = 500;

// Hard ceiling on pages. The server clamps offset at repositoryListMaxOffset
// (10000), so at most 10000/500 = 20 advancing pages exist before the offset
// stalls. 24 gives 4 pages of headroom over that real bound; anything beyond
// is a misbehaving API and will be caught by the offset-stall break first.
const REPOSITORY_MAX_PAGES = 24;

function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}

function repoSlugLeaf(slug: string): string {
  const parts = slug.split(/[\\/]/).filter(Boolean);
  return parts.length > 0 ? (parts[parts.length - 1] ?? "") : "";
}

function isOpaqueRepositoryId(value: string): boolean {
  return value.startsWith("repository:");
}

function repoDisplayName(repo: RepoRecord): string {
  const name = str(repo.name);
  if (name !== "" && !isOpaqueRepositoryId(name)) return name;
  return repoSlugLeaf(str(repo.repo_slug)) || name || str(repo.id);
}

function parseWireRepoRole(value: unknown): RepoRole | null {
  const role = str(value).trim().toLowerCase();
  if (role === "service" || role === "iac" || role === "library" || role === "repository") {
    return role;
  }
  return null;
}

function dedupedStringsCaseInsensitive(values: readonly unknown[] | undefined): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  if (!Array.isArray(values)) return out;
  for (const value of values) {
    const text = str(value).trim();
    if (text === "") continue;
    const key = text.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(text);
  }
  return out;
}

// humanizeGroupKey strips a legacy raw "repository:" identifier prefix from a
// dependency-cluster group key. Older servers emitted the opaque repository
// id as the cluster label (e.g. "repository:r_001_infra"); the bare suffix is
// the readable cluster name. Human names and other group sources pass through.
export function humanizeGroupKey(groupKey: string, groupSource: string): string {
  const key = groupKey.trim();
  if (groupSource !== "dependency_cluster") return key;
  if (!key.startsWith("repository:")) return key;
  return key.slice("repository:".length) || key;
}

function repoListItem(r: RepoRecord): RepoListItem {
  const isDependency = r.is_dependency === true;
  const wireRole = parseWireRepoRole(r.role);
  const platforms = dedupedStringsCaseInsensitive(r.platforms);
  const platformKeys = new Set(platforms.map((platform) => platform.toLowerCase()));
  const groupSource = str(r.group_source);
  return {
    id: str(r.id) || str(r.name),
    name: repoDisplayName(r),
    repoSlug: str(r.repo_slug),
    remoteUrl: str(r.remote_url),
    isDependency,
    groupKey: humanizeGroupKey(str(r.group_key), groupSource),
    groupSource,
    groupTruth: str(r.group_truth),
    groupKind: str(r.group_kind),
    groupReason: str(r.group_reason),
    role: wireRole ?? (isDependency ? "library" : "repository"),
    roleReported: wireRole !== null,
    workloadCount:
      typeof r.workload_count === "number" && Number.isFinite(r.workload_count)
        ? r.workload_count
        : 0,
    platforms,
    infraFamilies: dedupedStringsCaseInsensitive(r.infra_families).filter(
      (family) => !platformKeys.has(family.toLowerCase()),
    ),
  };
}

// warnIncomplete surfaces a truncated repository list so operators see it rather
// than silently trusting an incomplete count. Both truncation paths (page-cap and
// offset-stall) call this with a distinct reason so alerts can be distinguished.
function warnIncomplete(reason: string): void {
  console.warn(
    `loadRepositories: repository list may be incomplete — ${reason}. ` +
      `Repositories beyond the reachable offset are not shown.`,
  );
}

// loadRepositories pages through GET /api/v0/repositories until the API stops
// reporting more repositories. The route caps a page at 500 rows and signals
// more pages with `truncated=true`, so a single fetch silently dropped every
// repository beyond the first page on large stacks (issue #3376). Paging makes
// the returned list the true total, which the Repositories page then counts
// honestly instead of showing a single-page slice. A short page (fewer rows than
// the page limit) is also treated as terminal so callers that omit `truncated`
// still stop. Three safety rails prevent silent wrong counts:
//   1. REPOSITORY_MAX_PAGES caps total iterations; warns when hit.
//   2. An offset-stall break stops the loop when the server-echoed offset does
//      not advance (the server clamps offset at 10000, so without this guard
//      subsequent pages would duplicate rows); warns when hit with truncated:true
//      because more data exists that the server will not serve.
//   3. Both warn paths use warnIncomplete with a distinct reason so operators
//      can tell which cap was hit.
export async function loadRepositoryCatalog(client: EshuApiClient): Promise<RepositoryCatalog> {
  const items: RepoListItem[] = [];
  let incompleteReason = "";
  let offset = 0;
  let page = 0;
  for (; page < REPOSITORY_MAX_PAGES; page += 1) {
    const env = await client.get<RepoListResponse>(
      `/api/v0/repositories?limit=${REPOSITORY_PAGE_LIMIT}&offset=${offset}`,
    );
    if (env.error) throw new EshuEnvelopeError(env.error);
    // Offset-stall guard: check BEFORE appending rows. The server echoes the
    // offset it actually applied after server-side clamping
    // (repositoryListMaxOffset = 10000). If the echoed offset does not match
    // what we requested, the server clamped us — appending this page would
    // duplicate rows already collected from the last un-clamped page. Only warn
    // when truncated:true confirms more data exists that we cannot reach.
    const echoedOffset = env.data?.offset;
    if (typeof echoedOffset === "number" && echoedOffset !== offset) {
      if (env.data?.truncated === true) {
        incompleteReason =
          `server offset clamped at ${echoedOffset} (requested ${offset}); ` +
          `catalog has more repositories beyond the server offset limit`;
        warnIncomplete(incompleteReason);
      }
      break;
    }
    const wire = env.data?.repositories ?? [];
    for (const record of wire) {
      const item = repoListItem(record);
      if (item.id !== "") items.push(item);
    }
    // An empty page is always terminal. If the server simultaneously reports
    // truncation, preserve that contradiction as incomplete truth rather than
    // presenting an authoritative empty or complete catalog.
    if (wire.length === 0) {
      if (env.data?.truncated === true) {
        incompleteReason = "received an empty page while the server still reports truncation";
        warnIncomplete(incompleteReason);
      }
      break;
    }
    // truncated is the authoritative paging signal. When the API omits it
    // (older/fixture shape), a full page is the only hint that more may exist;
    // a short page is terminal.
    const truncated = env.data?.truncated;
    const morePages = truncated === undefined ? wire.length === REPOSITORY_PAGE_LIMIT : truncated;
    if (!morePages) break;
    offset += REPOSITORY_PAGE_LIMIT;
  }
  if (page === REPOSITORY_MAX_PAGES) {
    incompleteReason = `reached page limit (${REPOSITORY_MAX_PAGES} pages × ${REPOSITORY_PAGE_LIMIT} rows)`;
    warnIncomplete(incompleteReason);
  }
  return {
    completeness: incompleteReason === "" ? "complete" : "truncated",
    repositories: items,
    warning: incompleteReason,
  };
}

export async function loadRepositories(client: EshuApiClient): Promise<readonly RepoListItem[]> {
  return (await loadRepositoryCatalog(client)).repositories;
}

export async function loadRepositoryNameMap(
  client: EshuApiClient,
): Promise<ReadonlyMap<string, string>> {
  const repos = await loadRepositories(client);
  return new Map(repos.map((repo) => [repo.id, repo.name]));
}

interface StatsResponse {
  readonly repository?: { id?: string; name?: string; remote_url?: string };
  readonly partial_reasons?: readonly unknown[];
  readonly file_count?: number | null;
  readonly entity_count?: number | null;
  readonly languages?: readonly string[];
  readonly entity_types?: readonly string[];
  readonly coverage?: { source_backend?: string };
}
interface StorySection {
  readonly title?: string;
  readonly summary?: string;
}
// StoryResponse mirrors GET /api/v0/repositories/{id}/story
// (go/internal/query/repository/story.go). `highlights` and `sections` are the
// legacy fixture shapes and stay readable so older fixtures keep working.
interface StoryResponse {
  readonly repository?: { id?: string; name?: string };
  readonly story?: string;
  readonly story_sections?: readonly StorySection[];
  readonly deployment_overview?: {
    readonly workloads?: readonly unknown[];
    readonly platforms?: readonly unknown[];
    readonly infrastructure_families?: readonly unknown[];
  };
  readonly gitops_overview?: {
    readonly tool_families?: readonly unknown[];
    readonly observed_targets?: readonly unknown[];
  };
  readonly documentation_overview?: { readonly remote_url?: string };
  readonly support_overview?: { readonly dependency_count?: number };
  readonly limitations?: readonly unknown[];
  readonly highlights?: readonly unknown[];
  readonly sections?: readonly StorySection[];
}

function num(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? v : null;
}

// loadRepoLanguages returns the per-repo language inventory from the /stats
// endpoint. It is a lightweight alternative to loadRepositoryDetail for callers
// that only need the language list (e.g. the RepoSourcePage language filter
// dropdown). Returns an empty array on any error so the caller degrades silently.
export async function loadRepoLanguages(
  client: EshuApiClient,
  id: string,
): Promise<readonly string[]> {
  try {
    const env = await client.get<StatsResponse>(
      `/api/v0/repositories/${encodeURIComponent(id)}/stats`,
    );
    if (env.error) return [];
    const langs = env.data?.languages;
    if (!Array.isArray(langs)) return [];
    return langs.filter((l): l is string => typeof l === "string").sort();
  } catch {
    return [];
  }
}

// uniqueStrings flattens string lists into one deduplicated list, dropping
// non-string and blank entries while keeping first-seen order.
function uniqueStrings(...lists: ReadonlyArray<readonly unknown[] | undefined>): string[] {
  const seen = new Set<string>();
  for (const list of lists) {
    if (!Array.isArray(list)) continue;
    for (const item of list) {
      const value = str(item).trim();
      if (value !== "") seen.add(value);
    }
  }
  return [...seen];
}

function highlightText(h: unknown): string {
  if (typeof h === "string") return h;
  const section = (h ?? {}) as StorySection;
  const title = str(section.title).trim();
  const summary = str(section.summary).trim();
  if (title !== "" && summary !== "") return `${title}: ${summary}`;
  return summary || title;
}

function storyHighlights(story: StoryResponse | null | undefined): string[] {
  const raw = story?.story_sections ?? story?.highlights ?? story?.sections ?? [];
  return raw.map(highlightText).filter((h) => h !== "");
}

const EMPTY_STORY_FIELDS = {
  story: "",
  highlights: [],
  workloads: [],
  platforms: [],
  infraFamilies: [],
  dependencyCount: null,
  remoteUrl: "",
  limitations: [],
} as const;

export async function loadRepositoryDetail(client: EshuApiClient, id: string): Promise<RepoDetail> {
  try {
    const statsEnv = await client.get<StatsResponse>(
      `/api/v0/repositories/${encodeURIComponent(id)}/stats`,
    );
    if (statsEnv.error) throw new EshuEnvelopeError(statsEnv.error);
    const s = statsEnv.data ?? {};
    // /story is optional: when it fails the detail stays live but says so in
    // limitations, so an operator never reads an empty story as "nothing to say".
    let story: StoryResponse | null = null;
    let storyFailure = "";
    try {
      const storyEnv = await client.get<StoryResponse>(
        `/api/v0/repositories/${encodeURIComponent(id)}/story`,
      );
      if (storyEnv.error) {
        storyFailure = storyEnv.error.message || storyEnv.error.code || "request failed";
      } else {
        story = storyEnv.data;
      }
    } catch (e) {
      storyFailure = e instanceof Error ? e.message : "request failed";
    }
    const dependencyCount = num(story?.support_overview?.dependency_count);
    const platforms = uniqueStrings(story?.deployment_overview?.platforms);
    // The server builds gitops_overview.tool_families as union(platforms, infraFamilies)
    // (go/internal/query/repository/story.go), so subtract platforms before rendering
    // IaC families to avoid showing the same platform twice with different badge roles.
    const platformSet = new Set(platforms);
    const infraFamilies = uniqueStrings(
      story?.deployment_overview?.infrastructure_families,
      story?.gitops_overview?.tool_families,
    ).filter((family) => !platformSet.has(family));
    return {
      id,
      name: s.repository?.name ?? id,
      stats: {
        fileCount: num(s.file_count),
        entityCount: num(s.entity_count),
        languages: s.languages ?? [],
        entityTypes: s.entity_types ?? [],
        coverageState: s.coverage?.source_backend ?? "unavailable",
      },
      story: str(story?.story),
      highlights: storyHighlights(story),
      workloads: uniqueStrings(
        story?.deployment_overview?.workloads,
        story?.gitops_overview?.observed_targets,
      ),
      platforms,
      infraFamilies,
      dependencyCount,
      remoteUrl: str(s.repository?.remote_url) || str(story?.documentation_overview?.remote_url),
      limitations: uniqueStrings(
        story?.limitations,
        s.partial_reasons,
        storyFailure === "" ? [] : [`repository story unavailable: ${storyFailure}`],
      ),
      provenance: statsEnv.data ? "live" : "empty",
    };
  } catch {
    return {
      id,
      name: id,
      stats: {
        fileCount: null,
        entityCount: null,
        languages: [],
        entityTypes: [],
        coverageState: "unavailable",
      },
      ...EMPTY_STORY_FIELDS,
      provenance: "unavailable",
    };
  }
}
