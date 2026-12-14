// api/repoSource.ts
// Repository source browsing loaders, wired to the merged content endpoints:
//   GET /api/v0/repositories/{id}/tree?path=&limit=&cursor=  (#1431, paged #12743)
//   GET /api/v0/repositories/{id}/content?path=            (#1432)
//   GET /api/v0/repositories/{id}/branches?limit=&cursor=  (#1433, paged #5503)
// Defensive over response shape; never fabricates files or branch names.

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuEnvelope } from "./envelope";
import { repoSourceConflict, type RepoSourceConflict } from "./repoSourceConflict";

export interface TreeEntry {
  readonly name: string;
  readonly type: "dir" | "file";
  readonly path: string;
  readonly size: number | null;
  readonly language: string | null;
  readonly childCount: number | null;
}

export interface RepoTree {
  readonly ref: string;
  readonly path: string;
  readonly entries: readonly TreeEntry[];
  readonly truncated: boolean;
}

export interface RepoFile {
  readonly path: string;
  readonly ref: string;
  readonly encoding: "utf-8" | "base64";
  readonly content: string;
  readonly size: number;
  readonly language: string | null;
  readonly truncated: boolean;
  readonly provenance: "live" | "unavailable";
  // conflict is set when the read failed with an HTTP 409 (#12492), so the
  // viewer can disclose the ref conflict instead of a bare "unavailable".
  readonly conflict: RepoSourceConflict | null;
}

export interface RepoSourceMeta {
  readonly name: string;
  readonly repoSlug: string;
  readonly remoteUrl: string;
  readonly languages: readonly string[];
  readonly fileCount: number | null;
}

interface StatsResponse {
  readonly repository?: {
    readonly id?: string;
    readonly name?: string;
    readonly repo_slug?: string;
    readonly remote_url?: string;
  };
  readonly languages?: readonly unknown[];
  readonly file_count?: number | null;
  readonly entity_count?: number | null;
}

function repoSlugLeaf(slug: string): string {
  const parts = slug.split(/[\\/]/).filter(Boolean);
  return parts.length > 0 ? (parts[parts.length - 1] ?? "") : "";
}

const emptyMeta = (id: string): RepoSourceMeta => ({
  name: id,
  repoSlug: "",
  remoteUrl: "",
  languages: [],
  fileCount: null,
});

// loadRepoSourceMeta reads repository display data from one /stats call,
// replacing the paged repository-list scan that only needed this repo's name.
export async function loadRepoSourceMeta(
  client: EshuApiClient,
  id: string,
  options?: EshuApiRequestOptions,
): Promise<RepoSourceMeta> {
  try {
    const env = await getWith<StatsResponse>(
      client,
      `/api/v0/repositories/${encodeURIComponent(id)}/stats`,
      options,
    );
    if (env.error) return emptyMeta(id);
    const repo = env.data?.repository ?? {};
    const rawName = str(repo.name);
    const repoSlug = str(repo.repo_slug);
    const name =
      rawName !== "" && !rawName.startsWith("repository:")
        ? rawName
        : repoSlugLeaf(repoSlug) || rawName || id;
    const langs = Array.isArray(env.data?.languages) ? env.data.languages : [];
    const languages = [...new Set(langs.filter((l): l is string => typeof l === "string"))].sort();
    return {
      name,
      repoSlug,
      remoteUrl: str(repo.remote_url),
      languages,
      fileCount: num(env.data?.file_count),
    };
  } catch {
    return emptyMeta(id);
  }
}

export interface RepoBranch {
  readonly name: string;
  readonly headSha: string;
  readonly lastIndexedAt: string | null;
}

export interface RepoBranches {
  readonly defaultBranch: string;
  readonly branches: readonly RepoBranch[];
  // complete is false ONLY when the MAX_REPO_BRANCH_PAGES sanity cap tripped
  // before the server reported the stream as done -- a defense-in-depth
  // backstop, not the normal completion signal. It is true for every
  // ordinary single-page, multi-page, and legacy-fallback response.
  readonly complete: boolean;
}

interface TreeResponse {
  readonly ref?: string;
  readonly path?: string;
  readonly truncated?: boolean;
  readonly next_cursor?: string;
  readonly entries?: ReadonlyArray<{
    name?: string;
    type?: string;
    path?: string;
    size?: number;
    language?: string;
    child_count?: number;
  }>;
}

interface BranchesResponse {
  readonly default_branch?: string;
  readonly branches?: ReadonlyArray<{
    readonly name?: string;
    readonly head_sha?: string;
    readonly last_indexed_at?: string;
  }>;
  // tags is never mapped into RepoBranches (the console does not surface
  // tags today) -- it is read only to detect the branch/tag boundary below.
  readonly tags?: ReadonlyArray<unknown>;
  readonly truncated?: boolean;
  readonly next_cursor?: string;
}

// REPO_BRANCH_PAGE_LIMIT requests the server's maximum page size (the
// repositoryRefPageMaxLimit in go/internal/query/repository_refs_page.go) on
// every page, minimizing the number of round trips needed to reach
// completeness.
const REPO_BRANCH_PAGE_LIMIT = 500;

// MAX_REPO_BRANCH_PAGES is defense-in-depth only, NOT the functional
// completeness bound -- see the stop conditions in loadRepoBranches below.
// 40 pages * 500 refs/page = 20,000 refs, far beyond any real repository's
// ref count; tripping it is a signal something is wrong with the server
// (e.g. it never stops reporting truncated:true), not normal operation.
const MAX_REPO_BRANCH_PAGES = 40;

// getWith keeps the single-argument transport call when no signal is given,
// so callers and fixtures that never pass a signal see an unchanged call.
function getWith<T>(
  client: EshuApiClient,
  path: string,
  options: EshuApiRequestOptions | undefined,
): Promise<EshuEnvelope<T>> {
  return options?.signal !== undefined
    ? client.get<T>(path, { signal: options.signal })
    : client.get<T>(path);
}

function num(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? v : null;
}
function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}

// loadRepoBranches follows the branches endpoint's next_cursor across pages
// so the branch selector sees every branch even though the server bounds
// each response to a page (#5503). It stops, in order: (a) the server says
// truncated is not true (or omits next_cursor) -- the stream is genuinely
// done; (b) the current page contains at least one tag -- the paged stream
// orders all branches before all tags, so seeing a tag proves every branch
// has already been returned, regardless of what truncated says; (c) the
// MAX_REPO_BRANCH_PAGES sanity cap, purely as a backstop against a
// misbehaving server. complete is false only for (c).
export async function loadRepoBranches(
  client: EshuApiClient,
  id: string,
  options?: EshuApiRequestOptions,
): Promise<RepoBranches> {
  let defaultBranch = "";
  const branches: RepoBranch[] = [];
  let cursor = "";
  for (let page = 0; page < MAX_REPO_BRANCH_PAGES; page++) {
    // A transport that ignores the signal must still not start the next page.
    if (options?.signal?.aborted) throw new DOMException("aborted", "AbortError");
    const params = new URLSearchParams({ limit: String(REPO_BRANCH_PAGE_LIMIT) });
    if (cursor) params.set("cursor", cursor);
    const env = await getWith<BranchesResponse>(
      client,
      `/api/v0/repositories/${encodeURIComponent(id)}/branches?${params.toString()}`,
      options,
    );
    if (env.error) throw new EshuEnvelopeError(env.error);
    const data = env.data ?? {};
    if (page === 0) defaultBranch = str(data.default_branch);
    for (const branch of data.branches ?? []) {
      const mapped: RepoBranch = {
        name: str(branch.name),
        headSha: str(branch.head_sha),
        lastIndexedAt: branch.last_indexed_at ? str(branch.last_indexed_at) : null,
      };
      if (mapped.name !== "" || mapped.headSha !== "") branches.push(mapped);
    }
    if (data.truncated !== true || !data.next_cursor) {
      return { defaultBranch, branches, complete: true };
    }
    if ((data.tags?.length ?? 0) > 0) {
      return { defaultBranch, branches, complete: true };
    }
    if (page === MAX_REPO_BRANCH_PAGES - 1) {
      return { defaultBranch, branches, complete: false };
    }
    cursor = data.next_cursor;
  }
  return { defaultBranch, branches, complete: true };
}

// REPO_TREE_PAGE_LIMIT requests the server's maximum tree page size
// (readmodel.TreePageMaxLimit in go/internal/query/repository/readmodel/tree_page.go)
// so large directories load in minimal round trips without losing entries at the
// 200-entry default.
const REPO_TREE_PAGE_LIMIT = 1000;

// MAX_REPO_TREE_PAGES bounds tree cursor traversal as defense-in-depth against
// a misbehaving server (50 * 1000 = 50,000 entries, matching TreeFileLimit).
const MAX_REPO_TREE_PAGES = 50;

export interface RepoTreePage extends RepoTree {
  // nextCursor is the opaque keyset token for the next page; "" on the last
  // page and on a scan-capped page (truncated without a cursor).
  readonly nextCursor: string;
}

export interface RepoTreePageQuery {
  readonly path?: string;
  readonly ref?: string;
  readonly language?: string;
  readonly cursor?: string;
}

// loadRepoTreePage reads exactly one bounded tree page (#12804) so the source
// browser pays for one round trip per directory view and pages forward with
// the server's keyset cursor instead of walking up to 50 pages up front.
export async function loadRepoTreePage(
  client: EshuApiClient,
  id: string,
  query: RepoTreePageQuery,
  options?: EshuApiRequestOptions,
): Promise<RepoTreePage> {
  const qs = repoSourceQuery({
    path: query.path,
    ref: query.ref,
    language: query.language,
    limit: REPO_TREE_PAGE_LIMIT,
    cursor: query.cursor,
  });
  const env = await getWith<TreeResponse>(
    client,
    `/api/v0/repositories/${encodeURIComponent(id)}/tree${qs}`,
    options,
  );
  if (env.error) throw new EshuEnvelopeError(env.error);
  const data = env.data ?? {};
  const entries: TreeEntry[] = [];
  for (const e of data.entries ?? []) {
    const name = str(e.name);
    if (name === "") continue;
    entries.push({
      name,
      type: e.type === "dir" ? "dir" : "file",
      path: str(e.path),
      size: num(e.size),
      language: e.language ? str(e.language) : null,
      childCount: num(e.child_count),
    });
  }
  const truncated = data.truncated === true;
  return {
    ref: str(data.ref),
    path: str(data.path),
    entries,
    truncated,
    nextCursor: truncated ? str(data.next_cursor).trim() : "",
  };
}

// loadRepoTree walks every tree page for callers that need a whole listing.
export async function loadRepoTree(
  client: EshuApiClient,
  id: string,
  path = "",
  ref = "",
  language = "",
): Promise<RepoTree> {
  let treeRef = "";
  let treePath = "";
  const entries: TreeEntry[] = [];
  let cursor = "";
  const seenCursors = new Set<string>();

  for (let page = 0; page < MAX_REPO_TREE_PAGES; page++) {
    const result = await loadRepoTreePage(client, id, { path, ref, language, cursor });
    if (page === 0) {
      treeRef = result.ref;
      treePath = result.path;
    }
    entries.push(...result.entries);
    if (!result.truncated) {
      return { ref: treeRef, path: treePath, entries, truncated: false };
    }
    const nextCursor = result.nextCursor;
    if (nextCursor === "" || seenCursors.has(nextCursor) || page === MAX_REPO_TREE_PAGES - 1) {
      return { ref: treeRef, path: treePath, entries, truncated: true };
    }
    seenCursors.add(nextCursor);
    cursor = nextCursor;
  }

  return { ref: treeRef, path: treePath, entries, truncated: true };
}

interface ContentResponse {
  readonly path?: string;
  readonly ref?: string;
  readonly encoding?: string;
  readonly content?: string;
  readonly size?: number;
  readonly language?: string;
  readonly truncated?: boolean;
}

export async function loadRepoFile(
  client: EshuApiClient,
  id: string,
  path: string,
  ref = "",
  options?: EshuApiRequestOptions,
): Promise<RepoFile> {
  try {
    const env = await getWith<ContentResponse>(
      client,
      `/api/v0/repositories/${encodeURIComponent(id)}/content${repoSourceQuery({ path, ref })}`,
      options,
    );
    if (env.error) {
      // HTTP 409 ref conflicts throw EshuApiHttpError into the catch branch;
      // a resolved 2xx error envelope degrades cleanly to unavailable.
      return {
        path,
        ref: "",
        encoding: "utf-8",
        content: "",
        size: 0,
        language: null,
        truncated: false,
        provenance: "unavailable",
        conflict: null,
      };
    }
    const d = env.data ?? {};
    return {
      path: str(d.path) || path,
      ref: str(d.ref),
      encoding: d.encoding === "base64" ? "base64" : "utf-8",
      content: str(d.content),
      size: num(d.size) ?? 0,
      language: d.language ? str(d.language) : null,
      truncated: d.truncated === true,
      provenance: env.data ? "live" : "unavailable",
      conflict: null,
    };
  } catch (error: unknown) {
    return {
      path,
      ref: "",
      encoding: "utf-8",
      content: "",
      size: 0,
      language: null,
      truncated: false,
      provenance: "unavailable",
      conflict: repoSourceConflict(error),
    };
  }
}

function repoSourceQuery(values: {
  readonly path?: string;
  readonly ref?: string;
  readonly language?: string;
  readonly limit?: number;
  readonly cursor?: string;
}): string {
  const params = new URLSearchParams();
  const path = values.path?.trim() ?? "";
  const ref = values.ref?.trim() ?? "";
  const language = values.language?.trim() ?? "";
  const cursor = values.cursor?.trim() ?? "";
  if (path !== "") params.set("path", path);
  if (ref !== "") params.set("ref", ref);
  if (language !== "") params.set("language", language);
  if (values.limit !== undefined) params.set("limit", String(values.limit));
  if (cursor !== "") params.set("cursor", cursor);
  const query = params.toString();
  return query === "" ? "" : `?${query}`;
}

// decodeRepoFile returns displayable text. base64 (non-UTF-8) content is decoded
// to a binary marker rather than rendered as garbled text.
export function decodeRepoFile(file: RepoFile): { text: string; binary: boolean } {
  if (file.encoding === "base64") return { text: "", binary: true };
  return { text: file.content, binary: false };
}

// Branch selector display helpers shared by the source page.
export function branchSelectorValue(branch: RepoBranch): string {
  return branch.name || branch.headSha;
}

export function branchByValue(branches: readonly RepoBranch[], value: string): RepoBranch | null {
  return branches.find((branch) => branch.name === value || branch.headSha === value) ?? null;
}

export function branchValueForTree(
  branches: readonly RepoBranch[],
  treeRef: string,
  defaultBranch: string,
): string {
  const indexedBranch = branches.find((branch) => treeRef !== "" && branch.headSha === treeRef);
  if (indexedBranch) return branchSelectorValue(indexedBranch);
  const defaultBranchRow = branches.find(
    (branch) => defaultBranch !== "" && branch.name === defaultBranch,
  );
  if (defaultBranchRow) return branchSelectorValue(defaultBranchRow);
  return branches[0] ? branchSelectorValue(branches[0]) : "";
}

// sortBranchesDefaultFirst orders branches for display only: the default
// branch (matched by name) pinned to the top, then the rest alphabetically
// by name. This is the locked UX decision preserving the pre-#5503
// default-first dropdown ordering now that the server returns branches[]
// alphabetically. Selection logic (branchByValue, branchValueForTree) is
// unaffected -- it operates on the unsorted list and matches by name/SHA,
// not position.
export function sortBranchesDefaultFirst(
  branches: readonly RepoBranch[],
  defaultBranch: string,
): readonly RepoBranch[] {
  return [...branches].sort((a, b) => {
    const aIsDefault = defaultBranch !== "" && a.name === defaultBranch;
    const bIsDefault = defaultBranch !== "" && b.name === defaultBranch;
    if (aIsDefault !== bIsDefault) return aIsDefault ? -1 : 1;
    return a.name.localeCompare(b.name);
  });
}

export function branchOptionLabel(branch: RepoBranch): string {
  const label = branch.name || branch.headSha;
  return branch.headSha ? `${label} · ${branch.headSha.slice(0, 10)}` : label;
}
