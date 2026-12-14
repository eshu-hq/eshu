// api/demoDeadCodeFixtures.ts
// Router entry point and shared helpers for demo dead-code endpoints (#12806).

import { DEAD_CODE_MAX_LIMIT, DEAD_CODE_MAX_OFFSET } from "./deadCode";
import {
  DEMO_DEAD_CODE_CANDIDATES,
  DEMO_EXACTNESS_BLOCKERS,
  DEMO_LANGUAGE_MATURITY,
  type DemoDeadCodeCandidateWire,
} from "./demoDeadCodeData";
import { handleDemoCrossRepo, handleDemoInvestigate } from "./demoDeadCodeHandlers";

export type DemoDeadCodeOutcome =
  | { readonly capability: string; readonly data: unknown; readonly ok: true }
  | { readonly capability: string; readonly detail: string; readonly ok: false };

const VALID_CANDIDATE_KINDS: ReadonlySet<string> = new Set([
  "Function",
  "Class",
  "Struct",
  "Interface",
  "Trait",
  "SqlFunction",
]);

export function demoDeadCodeResponse(path: string, body: unknown): DemoDeadCodeOutcome | null {
  const req =
    body !== null && typeof body === "object" && !Array.isArray(body)
      ? (body as Readonly<Record<string, unknown>>)
      : {};
  if (path === "/api/v0/code/dead-code") return handleDemoScan(req);
  if (path === "/api/v0/code/dead-code/cross-repo") return handleDemoCrossRepo(req);
  if (path === "/api/v0/code/dead-code/investigate") return handleDemoInvestigate(req);
  return null;
}

function handleDemoScan(req: Readonly<Record<string, unknown>>): DemoDeadCodeOutcome {
  const capability = "code_quality.dead_code";
  const offset = readOptionalInt(req.offset, 0);
  if (offset < 0) return fail(capability, "offset must be >= 0");
  if (offset > DEAD_CODE_MAX_OFFSET) {
    return fail(capability, `offset must be <= ${DEAD_CODE_MAX_OFFSET}`);
  }
  const limitRes = parseLimit(req.limit);
  if (!limitRes.ok) return fail(capability, limitRes.detail);
  const limit = limitRes.value;

  const candidateKind = readString(req.candidate_kind);
  if (candidateKind && !VALID_CANDIDATE_KINDS.has(candidateKind)) {
    return fail(capability, "unsupported candidate_kind");
  }
  const repoId = readString(req.repo_id);
  const language = normalizeLanguage(readString(req.language));
  const excludedDecorators = readLowerStringSet(req.exclude_decorated_with);

  const matched = DEMO_DEAD_CODE_CANDIDATES.filter((row) =>
    matchesCommonFilters(row, { candidateKind, excludedDecorators, language, repoId }),
  );
  const page = matched.slice(offset, offset + limit);
  const displayTruncated = offset + page.length < matched.length;
  const nextOffset =
    displayTruncated && offset + page.length <= DEAD_CODE_MAX_OFFSET ? offset + page.length : null;
  const clippedRows = page.filter((row) => row.docstring_clipped === true).length;

  return {
    capability,
    data: {
      analysis: buildDemoAnalysis(language, excludedDecorators.size > 0),
      candidate_kind: candidateKind,
      candidate_scan_limit: 2500,
      candidate_scan_limit_per_label: 2500,
      candidate_scan_pages: 1,
      candidate_scan_rows: matched.length,
      candidate_scan_truncated: false,
      display_truncated: displayTruncated,
      docstring_clip_bytes: 512,
      docstring_clipped_rows: clippedRows,
      language,
      limit,
      next_offset: nextOffset,
      offset,
      pagination: {
        has_more: nextOffset !== null,
        limit,
        next_args: nextOffset !== null ? { offset: nextOffset } : null,
        offset,
        returned: page.length,
        total: offset + page.length,
        total_kind: "lower_bound",
      },
      repo_id: repoId,
      results: page.map(stripInternalFields),
      truncated: displayTruncated,
    },
    ok: true,
  };
}

export function buildDemoAnalysis(
  language: string,
  userOverridesApplied: boolean,
): Record<string, unknown> {
  return {
    dead_code_language_exactness_blockers: filterLanguageMap(language, DEMO_EXACTNESS_BLOCKERS),
    dead_code_language_maturity: filterLanguageMap(language, DEMO_LANGUAGE_MATURITY),
    dead_code_observed_exactness_blockers: filterLanguageMap(language, DEMO_EXACTNESS_BLOCKERS),
    generated_code_excluded: true,
    modeled_entrypoints: ["go:main", "go:init"],
    modeled_public_api: ["go_exported_package_symbols"],
    root_categories_used: ["entrypoints", "framework_roots", "public_api"],
    tests_excluded: true,
    user_overrides_applied: userOverridesApplied,
  };
}

export function matchesCommonFilters(
  row: DemoDeadCodeCandidateWire,
  filters: {
    readonly candidateKind: string;
    readonly excludedDecorators: ReadonlySet<string>;
    readonly language: string;
    readonly repoId: string;
  },
): boolean {
  if (filters.repoId && row.repo_id !== filters.repoId && row.repo_name !== filters.repoId) {
    return false;
  }
  if (filters.language && row.language.toLowerCase() !== filters.language) return false;
  if (filters.candidateKind && !row.labels.includes(filters.candidateKind)) return false;
  if (filters.excludedDecorators.size > 0 && row.decorators) {
    for (const dec of row.decorators) {
      if (filters.excludedDecorators.has(dec.toLowerCase())) return false;
    }
  }
  return true;
}

export function filterLanguageMap<T>(
  language: string,
  source: Readonly<Record<string, T>>,
): Record<string, T> {
  if (!language) return { ...source };
  if (language in source) {
    const val = source[language];
    return val !== undefined ? { [language]: val } : {};
  }
  return {};
}

export function stripInternalFields(row: DemoDeadCodeCandidateWire): Record<string, unknown> {
  const { decorators: _decorators, ...rest } = row;
  return { ...rest };
}

export function parseLimit(
  raw: unknown,
): { readonly ok: true; readonly value: number } | { readonly detail: string; readonly ok: false } {
  if (raw === undefined || raw === null) return { ok: true, value: 100 };
  if (typeof raw !== "number" || !Number.isFinite(raw)) {
    return { detail: "limit must be >= 1", ok: false };
  }
  const n = Math.trunc(raw);
  if (n < 1) return { detail: "limit must be >= 1", ok: false };
  return { ok: true, value: Math.min(n, DEAD_CODE_MAX_LIMIT) };
}

export function fail(capability: string, detail: string): DemoDeadCodeOutcome {
  return { capability, detail, ok: false };
}

export function readString(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

export function readOptionalInt(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isFinite(value) ? Math.trunc(value) : fallback;
}

export function readStringList(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  return value
    .filter((item): item is string => typeof item === "string")
    .map((item) => item.trim())
    .filter((item) => item.length > 0);
}

export function readLowerStringSet(value: unknown): ReadonlySet<string> {
  return new Set(readStringList(value).map((item) => item.replace(/^@/, "").toLowerCase()));
}

export function normalizeLanguage(language: string): string {
  const lower = language.trim().toLowerCase();
  return lower === "c#" || lower === "csharp" ? "c_sharp" : lower;
}
