// api/demoRepositoryWorkbench.ts
// Wire-faithful responder for the /repositories workbench reads (#12804),
// shared by the demo router (dynamic import) and the Playwright E2E mock.
// It honours the Go paging contract of each route -- limit/offset clamps,
// keyset pairs, opaque cursors -- and emits the same last-page signals
// (truncated + next_offset / next_cursor), so the doubles never hand the
// console a full list that ignores its cursor. No imports beyond local data,
// so e2e/ can load it directly.
import {
  DEMO_BRANCHES,
  deployedInfraItems,
  languageFamily,
  languageInventoryRows,
  manifestRows,
  repositoriesForLanguage,
  treeEntries,
  treeFileContent,
  type WireRow,
} from "./demoRepositoryWorkbenchData";

export type WorkbenchDoubleResult =
  | { readonly status: 200; readonly capability: string; readonly data: unknown }
  | {
      readonly status: 400 | 404;
      readonly capability: string;
      readonly code: string;
      readonly message: string;
    };

const LIST_OFFSET_MAX = 10000;
const REPO_PATH =
  /^\/api\/v0\/repositories\/([^/]+)\/(tree|content|branches|coverage|context|deployed-infrastructure)$/;

// isRepositoryWorkbenchPath is the cheap guard the routers test before
// importing this module.
export function isRepositoryWorkbenchPath(path: string): boolean {
  return (
    path === "/api/v0/repositories" ||
    path === "/api/v0/repositories/language-inventory" ||
    path === "/api/v0/repositories/by-language" ||
    path === "/api/v0/repositories/by-language/count" ||
    path === "/api/v0/repository/manifest-dependencies" ||
    REPO_PATH.test(path)
  );
}

function ok(capability: string, data: unknown): WorkbenchDoubleResult {
  return { status: 200, capability, data };
}

function bad(capability: string, message: string, status: 400 | 404 = 400): WorkbenchDoubleResult {
  return { status, capability, code: status === 404 ? "not_found" : "invalid_argument", message };
}

// intParam mirrors the Go readers: absent -> fallback; non-integer or out of
// [min, max] -> 400 (the console clamps before sending, so this is a guard).
function intParam(
  params: URLSearchParams,
  name: string,
  fallback: number,
  min: number,
  max: number,
): number | string {
  const raw = params.get(name);
  if (raw === null || raw.trim() === "") return fallback;
  const value = Number(raw);
  if (!Number.isInteger(value) || value < min || value > max) {
    return `${name} must be an integer between ${min} and ${max}`;
  }
  return value;
}

function offsetPage(
  rows: readonly WireRow[],
  limit: number,
  offset: number,
): { readonly rows: readonly WireRow[]; readonly [key: string]: unknown } {
  const page = rows.slice(offset, offset + limit);
  const truncated = offset + page.length < rows.length;
  const nextOffset = offset + page.length;
  return {
    limit,
    offset,
    truncated,
    ...(truncated && nextOffset <= LIST_OFFSET_MAX ? { next_offset: nextOffset } : {}),
    rows: page,
  };
}

function encodeCursor(scope: string, offset: number): string {
  return btoa(JSON.stringify({ v: 1, s: scope, o: offset }));
}

function decodeCursor(cursor: string, scope: string): number | null {
  try {
    const parsed = JSON.parse(atob(cursor)) as { v?: unknown; s?: unknown; o?: unknown };
    if (parsed.v !== 1 || parsed.s !== scope) return null;
    return typeof parsed.o === "number" && Number.isInteger(parsed.o) && parsed.o >= 0
      ? parsed.o
      : null;
  } catch {
    return null;
  }
}

function cursorPage(
  rows: readonly WireRow[],
  limit: number,
  cursor: string,
  scope: string,
): { readonly page: readonly WireRow[]; readonly next: string } | string {
  const start = cursor === "" ? 0 : decodeCursor(cursor, scope);
  if (start === null) return "cursor is malformed or does not match this request";
  const page = rows.slice(start, start + limit);
  const end = start + page.length;
  return { page, next: end < rows.length ? encodeCursor(scope, end) : "" };
}

export function repositoryWorkbenchResponse(
  path: string,
  params: URLSearchParams,
  repositories: readonly WireRow[],
): WorkbenchDoubleResult | null {
  if (path === "/api/v0/repositories") {
    const limit = intParam(params, "limit", 100, 1, 500);
    const offset = intParam(params, "offset", 0, 0, LIST_OFFSET_MAX);
    if (typeof limit === "string") return bad("repositories.list", limit);
    if (typeof offset === "string") return bad("repositories.list", offset);
    const { rows, ...page } = offsetPage(repositories, limit, offset);
    return ok("repositories.list", {
      ...page,
      count: rows.length,
      repositories: rows,
      total: repositories.length,
      partial_reasons: [],
    });
  }
  if (path === "/api/v0/repositories/language-inventory") {
    const limit = intParam(params, "limit", 100, 1, 500);
    const offset = intParam(params, "offset", 0, 0, LIST_OFFSET_MAX);
    if (typeof limit === "string") return bad("repositories.language_inventory", limit);
    if (typeof offset === "string") return bad("repositories.language_inventory", offset);
    const { rows, ...page } = offsetPage(languageInventoryRows(), limit, offset);
    return ok("repositories.language_inventory", { ...page, languages: rows });
  }
  if (
    path === "/api/v0/repositories/by-language" ||
    path === "/api/v0/repositories/by-language/count"
  ) {
    const language = (params.get("language") ?? "").trim().toLowerCase();
    if (language === "") return bad("repositories.by_language", "language is required");
    const matches = repositoriesForLanguage(repositories, language);
    const aggregate = {
      language,
      normalized_languages: languageFamily(language),
      repository_count: matches.length,
      file_count: matches.reduce((sum, row) => sum + Number(row.file_count ?? 0), 0),
    };
    if (path.endsWith("/count")) return ok("repositories.by_language.count", aggregate);
    const limit = intParam(params, "limit", 100, 1, 500);
    const offset = intParam(params, "offset", 0, 0, LIST_OFFSET_MAX);
    if (typeof limit === "string") return bad("repositories.by_language", limit);
    if (typeof offset === "string") return bad("repositories.by_language", offset);
    const { rows, ...page } = offsetPage(matches, limit, offset);
    return ok("repositories.by_language", { ...aggregate, ...page, repositories: rows });
  }
  if (path === "/api/v0/repository/manifest-dependencies") {
    return manifestResponse(params);
  }
  const match = REPO_PATH.exec(path);
  if (!match) return null;
  const repoId = decodeURIComponent(match[1] ?? "");
  const leaf = match[2] ?? "";
  // Unknown repositories fall through to the caller's other fixtures (other
  // pages mock their own repository ids) instead of a fabricated 404.
  if (!repositories.some((repo) => repo.id === repoId)) return null;
  return repoLeafResponse(repoId, leaf, params);
}

// PARSE_BOOL mirrors Go strconv.ParseBool, which the manifest handler uses for
// include_dev_dependencies: these spellings parse, anything else is a 400.
const PARSE_BOOL: ReadonlyMap<string, boolean> = new Map([
  ...["1", "t", "T", "TRUE", "true", "True"].map((v) => [v, true] as const),
  ...["0", "f", "F", "FALSE", "false", "False"].map((v) => [v, false] as const),
]);

// RFC3339 matches what Go time.Parse(time.RFC3339Nano, ...) accepts: a full
// date and time with an optional fraction and a Z or +hh:mm offset. A bare
// date such as 2026-06-01 (which Date.parse would accept) is rejected.
const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

// manifestResponse mirrors go/internal/query/manifest/handler.go: validation
// runs in the handler's order (limit, repository_id, cursor pair, cursor
// timestamp, include_dev_dependencies), every value is trimmed like
// querycontract.QueryParam, and the keyset cursor compares instants, not text.
function manifestResponse(params: URLSearchParams): WorkbenchDoubleResult {
  const capability = "repositories.manifest_dependencies";
  const limit = intParam(params, "limit", 50, 1, 200);
  if (typeof limit === "string") return bad(capability, limit);
  const repositoryId = (params.get("repository_id") ?? "").trim();
  if (repositoryId === "") return bad(capability, "repository_id is required");
  const afterObservedAt = (params.get("after_observed_at") ?? "").trim();
  const afterFactId = (params.get("after_fact_id") ?? "").trim();
  if ((afterObservedAt === "") !== (afterFactId === "")) {
    return bad(capability, "after_observed_at and after_fact_id must be provided together");
  }
  const afterInstant = afterObservedAt === "" ? null : Date.parse(afterObservedAt);
  if (afterInstant !== null && (!RFC3339.test(afterObservedAt) || Number.isNaN(afterInstant))) {
    return bad(capability, "after_observed_at must be RFC 3339");
  }
  const rawIncludeDev = (params.get("include_dev_dependencies") ?? "").trim();
  const includeDev = rawIncludeDev === "" ? false : PARSE_BOOL.get(rawIncludeDev);
  if (includeDev === undefined) {
    return bad(capability, "include_dev_dependencies must be true or false");
  }
  const all = manifestRows(repositoryId).filter((row) => includeDev || row.scope === "runtime");
  // Keyset order is (observed_at DESC, fact_id DESC); resume strictly after.
  const start =
    afterInstant === null
      ? 0
      : all.findIndex((row) => {
          const observed = Date.parse(String(row.observed_at));
          return (
            observed < afterInstant ||
            (observed === afterInstant && String(row.fact_id) < afterFactId)
          );
        });
  const rows = start < 0 ? [] : all.slice(start, start + limit);
  const truncated = start >= 0 && start + rows.length < all.length;
  const last = rows[rows.length - 1];
  return ok(capability, {
    repository_id: repositoryId,
    dependencies: rows,
    count: rows.length,
    limit,
    truncated,
    include_dev_dependencies: includeDev,
    ...(truncated && last
      ? { next_cursor: { after_observed_at: last.observed_at, after_fact_id: last.fact_id } }
      : {}),
    freshness: { scope_found: true, freshness_state: "fresh" },
  });
}

function repoLeafResponse(
  repoId: string,
  leaf: string,
  params: URLSearchParams,
): WorkbenchDoubleResult {
  const capability = `repositories.${leaf.replace(/-/g, "_")}`;
  if (leaf === "tree") {
    const limit = intParam(params, "limit", 200, 1, 1000);
    if (typeof limit === "string") return bad(capability, limit);
    const dir = (params.get("path") ?? "").replace(/^\/+|\/+$/g, "");
    const language = (params.get("language") ?? "").trim().toLowerCase();
    const family = language === "" ? null : languageFamily(language);
    const entries = treeEntries(dir).filter(
      (entry) => family === null || entry.type === "dir" || family.includes(entry.language ?? ""),
    );
    const paged = cursorPage(
      entries as unknown as WireRow[],
      limit,
      params.get("cursor") ?? "",
      `${repoId}|tree|${dir}|${language}`,
    );
    if (typeof paged === "string") return bad(capability, paged);
    return ok(capability, {
      ref: DEMO_BRANCHES[0]?.head_sha ?? "",
      path: dir,
      entries: paged.page,
      limit,
      truncated: paged.next !== "",
      ...(paged.next !== "" ? { next_cursor: paged.next } : {}),
    });
  }
  if (leaf === "content") {
    const filePath = params.get("path") ?? "";
    const content = treeFileContent(filePath);
    if (content === null) return bad(capability, "file not found", 404);
    return ok(capability, {
      path: filePath,
      ref: DEMO_BRANCHES[0]?.head_sha ?? "",
      encoding: "utf-8",
      content,
      size: content.length,
      language: filePath.endsWith(".go") ? "go" : null,
      truncated: false,
    });
  }
  if (leaf === "branches") {
    const limit = intParam(params, "limit", 100, 1, 500);
    if (typeof limit === "string") return bad(capability, limit);
    const paged = cursorPage(DEMO_BRANCHES, limit, params.get("cursor") ?? "", `${repoId}|refs`);
    if (typeof paged === "string") return bad(capability, paged);
    return ok(capability, {
      default_branch: "main",
      branches: paged.page,
      tags: [],
      truncated: paged.next !== "",
      ...(paged.next !== "" ? { next_cursor: paged.next } : {}),
    });
  }
  if (leaf === "deployed-infrastructure") {
    const limit = intParam(params, "limit", 50, 1, 200);
    if (typeof limit === "string") return bad(capability, limit);
    const items = deployedInfraItems(repoId);
    const paged = cursorPage(items, limit, params.get("cursor") ?? "", `${repoId}|infra`);
    if (typeof paged === "string") return bad(capability, paged);
    return ok(capability, {
      repository_id: repoId,
      repository_name: repoId.replace(/^repository:/, ""),
      items: paged.page,
      summary: {
        total_items: items.length,
        cloud_resource_count: items.filter((i) => i.kind === "cloud_resource").length,
        terraform_state_resource_count: items.filter((i) => i.kind === "terraform_state_resource")
          .length,
        dns_record_count: items.filter((i) => i.kind === "dns_record").length,
        truncated: paged.next !== "",
      },
      limit,
      truncated: paged.next !== "",
      ...(paged.next !== "" ? { next_cursor: paged.next } : {}),
      partial_reasons: [],
    });
  }
  if (leaf === "coverage") {
    return ok(capability, {
      repo_id: repoId,
      completeness_state: "complete",
      graph_available: true,
      server_content_available: true,
      graph_gap_count: 0,
      content_gap_count: 0,
      file_count: 248,
      entity_count: 1312,
      content_last_indexed_at: "2026-06-01T11:55:00Z",
      languages_truncated: false,
      languages: [
        { language: "go", file_count: 243 },
        { language: "terraform", file_count: 2 },
        { language: "yaml", file_count: 1 },
      ],
    });
  }
  return ok(capability, {
    repository: { id: repoId, name: repoId.replace(/^repository:/, "") },
    file_count: 248,
    workload_count: 1,
    platform_count: 1,
    dependency_count: 3,
    relationships: [{ type: "DEPENDS_ON" }, { type: "DEPLOYS_FROM" }],
    consumers: [{ type: "DEPENDS_ON" }],
    language_breakdown: { go: 243, terraform: 2, yaml: 1 },
    partial_reasons: [],
  });
}
