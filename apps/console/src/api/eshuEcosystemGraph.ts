// api/eshuEcosystemGraph.ts
// Bounded paged loader for GET /api/v0/ecosystem/dependency-graph plus pure
// helpers the Dependencies workbench uses to read it: a stable repository
// key, edge-target resolution inside the loaded graph, the reverse (incoming)
// dependent index, and edge/hub counts.
//
// Servers before the additive id fields (issue #12690) send no repository `id`
// and no edge `target_id`. Those stay empty strings here: never fabricated.
// Edge resolution then falls back to the target name, matching the server's
// own label rule (name, else slug tail, else id).

import type { EshuApiClient } from "./client";
import { EshuEnvelopeError } from "./envelope";
import type { EshuTruth } from "./envelope";

export type EcosystemScope = "connected" | "platform" | "all";

interface EcosystemEdgeRecord {
  readonly target?: string;
  readonly target_id?: string;
  readonly verb?: string;
  readonly source_tool?: string;
}

interface EcosystemRepositoryRecord {
  readonly id?: string;
  readonly name?: string;
  readonly repo_slug?: string;
  readonly file_count?: number;
  readonly entity_count?: number;
  readonly languages?: readonly string[];
  readonly entity_types?: readonly string[];
  readonly dependencies?: readonly string[];
  readonly edges?: readonly EcosystemEdgeRecord[];
}

interface EcosystemGraphResponse {
  readonly org?: string;
  readonly generated_at?: string;
  readonly scope?: string;
  readonly total_repos?: number;
  readonly total_count?: number;
  readonly has_more?: boolean;
  readonly next_cursor?: string;
  readonly truncated?: boolean;
  readonly edges_truncated?: boolean;
  readonly repositories?: readonly EcosystemRepositoryRecord[];
}

// EcosystemEdge is one outgoing verified cross-repo edge. targetId is empty
// when the server predates the additive target_id field.
export interface EcosystemEdge {
  readonly target: string;
  readonly targetId: string;
  readonly verb: string;
  readonly sourceTool: string;
}

// EcosystemRepository is one repository in the graph. fileCount and
// entityCount are null when the server omitted summaries, never zero.
export interface EcosystemRepository {
  readonly id: string;
  readonly name: string;
  readonly repoSlug: string;
  readonly fileCount: number | null;
  readonly entityCount: number | null;
  readonly languages: readonly string[];
  readonly entityTypes: readonly string[];
  readonly dependencies: readonly string[];
  readonly edges: readonly EcosystemEdge[];
}

// EcosystemGraph is the whole bounded graph plus truth metadata. totalRepos
// is the merged repository count across every walked page; totalCount is the
// server's whole-set count (null when the server predates it). hasMore stays
// true only when the walk stopped with pages still unfetched.
export interface EcosystemGraph {
  readonly org: string;
  readonly generatedAt: string;
  readonly scope: EcosystemScope;
  readonly totalRepos: number;
  readonly totalCount: number | null;
  readonly hasMore: boolean;
  readonly truncated: boolean;
  readonly edgesTruncated: boolean;
  readonly repositories: readonly EcosystemRepository[];
  readonly truth: EshuTruth | null;
}

// EcosystemGraphQuery selects the repository set. limit caps the page size
// (the loader defaults it to the server maximum); cursor resumes a walk at
// a previously returned next_cursor.
export interface EcosystemGraphQuery {
  readonly scope: EcosystemScope;
  readonly match?: string;
  readonly includeSummaries?: boolean;
  readonly limit?: number;
  readonly cursor?: string;
}

// ECOSYSTEM_GRAPH_DEFAULT_LIMIT is the page size the loader asks for when
// the caller omits one: the server maximum, so a walk costs one request per
// 500 repositories. ECOSYSTEM_GRAPH_MAX_PAGES bounds the walk itself: 20
// pages of 500 hold 10,000 repositories, past which the merged graph stops
// and stays marked hasMore/truncated instead of paging forever.
const ECOSYSTEM_GRAPH_DEFAULT_LIMIT = 500;
const ECOSYSTEM_GRAPH_MAX_PAGES = 20;

// IncomingEdge is one dependent of a repository: the source side of an edge.
export interface IncomingEdge {
  readonly sourceId: string;
  readonly sourceName: string;
  readonly sourceSlug: string;
  readonly verb: string;
  readonly sourceTool: string;
}

function isScope(value: string | undefined): value is EcosystemScope {
  return value === "connected" || value === "platform" || value === "all";
}

function edgeFromRecord(record: EcosystemEdgeRecord): EcosystemEdge {
  return {
    target: record.target ?? "",
    targetId: record.target_id ?? "",
    verb: record.verb ?? "",
    sourceTool: record.source_tool ?? "",
  };
}

function repositoryFromRecord(record: EcosystemRepositoryRecord): EcosystemRepository {
  return {
    id: record.id ?? "",
    name: record.name ?? "",
    repoSlug: record.repo_slug ?? "",
    fileCount: typeof record.file_count === "number" ? record.file_count : null,
    entityCount: typeof record.entity_count === "number" ? record.entity_count : null,
    languages: record.languages ?? [],
    entityTypes: record.entity_types ?? [],
    dependencies: record.dependencies ?? [],
    edges: (record.edges ?? []).map(edgeFromRecord),
  };
}

// ecosystemGraphPath builds the request path. Summaries default to on; limit
// and cursor ride along only when the query carries them (the loader fills
// in the default page size, so a bare scope query stays a bare URL).
export function ecosystemGraphPath(query: EcosystemGraphQuery): string {
  const params = new URLSearchParams();
  params.set("scope", query.scope);
  const match = query.match?.trim() ?? "";
  if (match !== "") params.set("match", match);
  params.set("include_summaries", query.includeSummaries === false ? "false" : "true");
  if (query.limit !== undefined) params.set("limit", String(query.limit));
  if (query.cursor !== undefined && query.cursor !== "") params.set("cursor", query.cursor);
  return `/api/v0/ecosystem/dependency-graph?${params.toString()}`;
}

// loadEcosystemDependencyGraph reads the whole bounded graph, following
// next_cursor while has_more is true. The walk stops after
// ECOSYSTEM_GRAPH_MAX_PAGES pages or when a cursor repeats, so a server
// that keeps answering has_more can never trap the workbench in an
// unbounded fetch loop; the merged graph then stays marked hasMore and
// truncated instead of being presented as complete. A page envelope error
// fails the whole load: a partial graph is never rendered as the graph.
export async function loadEcosystemDependencyGraph(
  client: EshuApiClient,
  query: EcosystemGraphQuery,
): Promise<EcosystemGraph> {
  const limit = query.limit ?? ECOSYSTEM_GRAPH_DEFAULT_LIMIT;
  const seenCursors = new Set<string>();
  if (query.cursor !== undefined && query.cursor !== "") seenCursors.add(query.cursor);
  let cursor = query.cursor;
  const merged: EcosystemRepository[] = [];
  const seenRepos = new Set<string>();
  let firstPage = true;
  let org = "";
  let generatedAt = "";
  let scope: EcosystemScope = query.scope;
  let totalCount: number | null = null;
  let totalCountSeen = false;
  let pageTruncated = false;
  let edgesTruncated = false;
  let lastTruth: EshuTruth | null = null;
  let boundTruncatedTruth: EshuTruth | null = null;
  let hasMore = false;

  for (let pages = 0; ; pages += 1) {
    const env = await client.get<EcosystemGraphResponse>(
      ecosystemGraphPath({ ...query, limit, cursor }),
    );
    if (env.error) throw new EshuEnvelopeError(env.error);
    const data = env.data;
    if (firstPage) {
      org = data?.org ?? "";
      generatedAt = data?.generated_at ?? "";
      scope = isScope(data?.scope) ? data.scope : query.scope;
      firstPage = false;
    }
    if (!totalCountSeen && typeof data?.total_count === "number") {
      totalCount = data.total_count;
      totalCountSeen = true;
    }
    // The final fetched page marks a completed walk: mid-walk pages always
    // carry truncated while has_more is true, so only the last page (or an
    // early stop, or a cut edge set) marks the merged graph truncated.
    pageTruncated = data?.truncated === true;
    edgesTruncated = edgesTruncated || data?.edges_truncated === true;
    // Every page refreshes the running truth so a completed walk reports the
    // final page's exact envelope instead of page 1's paging partial. A page
    // cut by a bound rather than by paging (a cut edge set, or truncated
    // with no more pages) separately pins its truth: a later exact page must
    // not erase the bound cut the merged graph still carries.
    if (env.truth !== null) lastTruth = env.truth;
    const boundCut =
      data?.edges_truncated === true || (data?.truncated === true && data?.has_more !== true);
    if (boundCut && env.truth !== null) boundTruncatedTruth = env.truth;
    for (const record of data?.repositories ?? []) {
      const repo = repositoryFromRecord(record);
      const key = ecosystemRepoKey(repo);
      if (key !== "") {
        if (seenRepos.has(key)) continue;
        seenRepos.add(key);
      }
      merged.push(repo);
    }
    const serverHasMore = data?.has_more === true;
    const next = serverHasMore ? (data?.next_cursor ?? "") : "";
    // A page that claims more but names no cursor cannot be followed, yet the
    // walk is still incomplete: keep it marked open so the merged graph stays
    // truncated instead of being presented as complete.
    hasMore = serverHasMore;
    if (next === "") break;
    if (seenCursors.has(next) || pages + 1 >= ECOSYSTEM_GRAPH_MAX_PAGES) break;
    seenCursors.add(next);
    cursor = next;
  }

  // A bound cut anywhere in the walk wins over the final page's exact
  // envelope; otherwise the merged graph carries the last page's truth. A
  // walk that stopped with pages still unfetched is never exact, even when
  // the last fetched page claimed to be.
  let truth: EshuTruth | null = boundTruncatedTruth ?? lastTruth;
  if (hasMore && truth?.level === "exact") truth = { ...truth, level: "partial" };

  return {
    org,
    generatedAt,
    scope,
    totalRepos: merged.length,
    totalCount,
    hasMore,
    truncated: hasMore || pageTruncated || edgesTruncated,
    edgesTruncated,
    repositories: merged,
    truth,
  };
}

// ecosystemRepoKey is the stable selection key: the id when the server sent
// one, else the slug (owner-qualified, so same-named repositories in two orgs
// stay apart), else the name.
export function ecosystemRepoKey(repo: EcosystemRepository): string {
  return repo.id || repo.repoSlug || repo.name;
}

function slugTail(slug: string): string {
  const index = slug.lastIndexOf("/");
  return index >= 0 && index + 1 < slug.length ? slug.slice(index + 1) : slug;
}

// findUnique returns the sole matching repository, null when none match, or
// "ambiguous" when two or more repositories match the same fallback label.
function findUnique(
  repos: readonly EcosystemRepository[],
  predicate: (repo: EcosystemRepository) => boolean,
): EcosystemRepository | null | "ambiguous" {
  let match: EcosystemRepository | null = null;
  for (const repo of repos) {
    if (!predicate(repo)) continue;
    if (match !== null) return "ambiguous";
    match = repo;
  }
  return match;
}

// resolveEdgeTarget finds the edge's target inside the loaded repositories.
// A non-empty targetId is authoritative: when no loaded repository carries
// it, the target is outside the loaded set and a same-named repository is not
// substituted. Without a targetId the target label is matched against name,
// then slug tail, then id, mirroring how the server derives the label — but
// returns null if two loaded repositories share the matched label so edges
// never attach to the wrong repository on legacy servers.
export function resolveEdgeTarget(
  repos: readonly EcosystemRepository[],
  edge: EcosystemEdge,
): EcosystemRepository | null {
  if (edge.targetId !== "") {
    return repos.find((repo) => repo.id === edge.targetId) ?? null;
  }
  if (edge.target === "") return null;
  const byName = findUnique(repos, (repo) => repo.name === edge.target);
  if (byName === "ambiguous") return null;
  if (byName !== null) return byName;
  const bySlugTail = findUnique(
    repos,
    (repo) => repo.repoSlug !== "" && slugTail(repo.repoSlug) === edge.target,
  );
  if (bySlugTail === "ambiguous") return null;
  if (bySlugTail !== null) return bySlugTail;
  const byId = findUnique(repos, (repo) => repo.id === edge.target);
  return byId === "ambiguous" ? null : byId;
}

// edgeTargetKey is the key an edge's target is indexed under: the resolved
// repository's key, else the raw target id or label so an edge to a
// repository outside the loaded set is kept, not dropped.
export function edgeTargetKey(repos: readonly EcosystemRepository[], edge: EcosystemEdge): string {
  const resolved = resolveEdgeTarget(repos, edge);
  return resolved ? ecosystemRepoKey(resolved) : edge.targetId || edge.target;
}

// incomingEdgesByTarget builds the reverse index: target key -> dependents.
export function incomingEdgesByTarget(
  repos: readonly EcosystemRepository[],
): ReadonlyMap<string, readonly IncomingEdge[]> {
  const incoming = new Map<string, IncomingEdge[]>();
  for (const source of repos) {
    for (const edge of source.edges) {
      const key = edgeTargetKey(repos, edge);
      if (key === "") continue;
      const list = incoming.get(key) ?? [];
      list.push({
        sourceId: source.id,
        sourceName: source.name,
        sourceSlug: source.repoSlug,
        verb: edge.verb,
        sourceTool: edge.sourceTool,
      });
      incoming.set(key, list);
    }
  }
  return incoming;
}

// ecosystemEdgeCount is the total number of outgoing typed edges.
export function ecosystemEdgeCount(repos: readonly EcosystemRepository[]): number {
  return repos.reduce((sum, repo) => sum + repo.edges.length, 0);
}

// dependedOnCount counts repositories with at least one incoming dependent.
export function dependedOnCount(
  repos: readonly EcosystemRepository[],
  incoming: ReadonlyMap<string, readonly IncomingEdge[]>,
): number {
  return repos.filter((repo) => (incoming.get(ecosystemRepoKey(repo))?.length ?? 0) > 0).length;
}

// filterEcosystemRepositories matches a case-insensitive query against the
// repository name, slug, languages, and each edge's target, verb, and tool.
export function filterEcosystemRepositories(
  repos: readonly EcosystemRepository[],
  query: string,
): readonly EcosystemRepository[] {
  const needle = query.trim().toLowerCase();
  if (needle === "") return repos;
  return repos.filter((repo) => {
    const haystack = [
      repo.name,
      repo.repoSlug,
      ...repo.languages,
      ...repo.edges.flatMap((edge) => [edge.target, edge.verb, edge.sourceTool]),
    ];
    return haystack.some((value) => value.toLowerCase().includes(needle));
  });
}
