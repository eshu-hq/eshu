// api/repoDetail.ts
// Per-repository detail loaders for the Repositories inspector: stats + story
// (loadRepositoryDetail) and the lightweight language list (loadRepoLanguages).
// Split out of repoCatalog.ts (#12804); repoCatalog.ts re-exports both.
// Defensive over response shape; never fabricates counts.

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuEnvelope } from "./envelope";
import type { RepoDetail } from "./repoCatalog";

function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}

function getWith<T>(
  client: EshuApiClient,
  path: string,
  options: EshuApiRequestOptions | undefined,
): Promise<EshuEnvelope<T>> {
  return options?.signal !== undefined
    ? client.get<T>(path, { signal: options.signal })
    : client.get<T>(path);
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

export async function loadRepositoryDetail(
  client: EshuApiClient,
  id: string,
  options?: EshuApiRequestOptions,
): Promise<RepoDetail> {
  try {
    const statsEnv = await getWith<StatsResponse>(
      client,
      `/api/v0/repositories/${encodeURIComponent(id)}/stats`,
      options,
    );
    if (statsEnv.error) throw new EshuEnvelopeError(statsEnv.error);
    const s = statsEnv.data ?? {};
    // /story is optional: when it fails the detail stays live but says so in
    // limitations, so an operator never reads an empty story as "nothing to say".
    let story: StoryResponse | null = null;
    let storyFailure = "";
    try {
      const storyEnv = await getWith<StoryResponse>(
        client,
        `/api/v0/repositories/${encodeURIComponent(id)}/story`,
        options,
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
