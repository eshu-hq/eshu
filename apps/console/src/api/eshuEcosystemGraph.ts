// api/eshuEcosystemGraph.ts
// Bounded single-call loader for GET /api/v0/ecosystem/dependency-graph plus
// pure helpers the Dependencies workbench uses to read it: a stable repository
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
  readonly truncated?: boolean;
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

// EcosystemGraph is the whole bounded graph plus truth metadata.
export interface EcosystemGraph {
  readonly org: string;
  readonly generatedAt: string;
  readonly scope: EcosystemScope;
  readonly totalRepos: number;
  readonly truncated: boolean;
  readonly repositories: readonly EcosystemRepository[];
  readonly truth: EshuTruth | null;
}

// EcosystemGraphQuery selects the repository set.
export interface EcosystemGraphQuery {
  readonly scope: EcosystemScope;
  readonly match?: string;
  readonly includeSummaries?: boolean;
}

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

// ecosystemGraphPath builds the request path. Summaries default to on.
export function ecosystemGraphPath(query: EcosystemGraphQuery): string {
  const params = new URLSearchParams();
  params.set("scope", query.scope);
  const match = query.match?.trim() ?? "";
  if (match !== "") params.set("match", match);
  params.set("include_summaries", query.includeSummaries === false ? "false" : "true");
  return `/api/v0/ecosystem/dependency-graph?${params.toString()}`;
}

// loadEcosystemDependencyGraph runs the single bounded graph read.
export async function loadEcosystemDependencyGraph(
  client: EshuApiClient,
  query: EcosystemGraphQuery,
): Promise<EcosystemGraph> {
  const env = await client.get<EcosystemGraphResponse>(ecosystemGraphPath(query));
  if (env.error) throw new EshuEnvelopeError(env.error);
  const data = env.data;
  return {
    org: data?.org ?? "",
    generatedAt: data?.generated_at ?? "",
    scope: isScope(data?.scope) ? data.scope : query.scope,
    totalRepos: data?.total_repos ?? 0,
    truncated: Boolean(data?.truncated),
    repositories: (data?.repositories ?? []).map(repositoryFromRecord),
    truth: env.truth,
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
