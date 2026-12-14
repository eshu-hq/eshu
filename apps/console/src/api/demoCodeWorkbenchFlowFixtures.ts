// api/demoCodeWorkbenchFlowFixtures.ts
// Flow and semantic-hint demo doubles for /code-graph (#12805).

import type { DemoCodeResult } from "./demoCodeWorkbenchFixtures";

function s(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}
function n(v: unknown, fallback: number): number {
  return typeof v === "number" && Number.isFinite(v) ? Math.trunc(v) : fallback;
}
function invalid(capability: string, message: string): DemoCodeResult {
  return { capability, data: null, error: { code: "invalid_argument", message } };
}
function pageMeta(count: number, limit: number, offset: number, truncated: boolean) {
  return {
    count_basis: "lower_bound",
    has_more: truncated,
    limit,
    next_args: truncated ? { offset: offset + count } : null,
    offset,
    returned: count,
    truncated,
  };
}
function slicePage<T>(rows: readonly T[], limit: number, offset: number) {
  const page = rows.slice(offset, offset + limit);
  const truncated = offset + page.length < rows.length;
  return {
    next_offset: truncated && page.length > 0 ? offset + page.length : null,
    page,
    truncated,
  };
}

export function demoCodeFlow(
  capability: string,
  path: string,
  b: Record<string, unknown>,
): DemoCodeResult {
  const offset = n(b["offset"], 0);
  if (offset < 0) return invalid(capability, "offset must be >= 0");
  if (offset > 10000) return invalid(capability, "offset must be <= 10000");
  if (s(b["repo_id"]) === "") return invalid(capability, "repo_id is required");
  const limitRaw = n(b["limit"], 0);
  const limit = limitRaw <= 0 ? 25 : Math.min(limitRaw, 100);
  const kind =
    path === "/api/v0/code/flow/taint-path"
      ? "taint_path"
      : path === "/api/v0/code/flow/reaching-def"
        ? "reaching_def"
        : path === "/api/v0/code/flow/pdg-summary"
          ? "pdg_summary"
          : "cfg_summary";
  const languageRaw = s(b["language"]).toLowerCase();
  const language = languageRaw === "c#" || languageRaw === "cs" ? "csharp" : languageRaw;
  const supported = ["csharp", "go", "javascript", "python", "typescript"];
  const query = {
    file_path: s(b["file_path"]),
    kind,
    language,
    line: n(b["line"], 0),
    repo_id: s(b["repo_id"]),
    symbol: s(b["symbol"]),
  };
  if (language !== "" && !supported.includes(language)) {
    return {
      capability,
      data: {
        ambiguity: { ambiguous: false, candidates: [] },
        bounds: { count: 0, limit, next_offset: null, offset, truncated: false },
        coverage: {
          language,
          reason: "no fixture-backed value-flow parser support is claimed for this language",
          state: "unsupported",
          supported_languages: supported,
        },
        definitions: [],
        functions: [],
        next_offset: null,
        offset,
        pagination: pageMeta(0, limit, offset, false),
        paths: [],
        query,
        summaries: [],
      },
    };
  }
  const functions = Array.from({ length: 30 }, (_, i) => ({
    evidence_handle: `evidence:demo:flow-${i + 1}`,
    function_name: `flowFn${i + 1}`,
    function_uid: `uid:demo:flow-${i + 1}`,
    language: language || "typescript",
    line_number: 10 + i,
    relative_path: `src/flow/fn${i + 1}.ts`,
    repo_id: s(b["repo_id"]),
  }));
  const symbol = s(b["symbol"]);
  const filtered = symbol
    ? functions.filter((row) => row.function_name.includes(symbol))
    : functions;
  const { page, truncated, next_offset } = slicePage(filtered, limit, offset);
  const base: Record<string, unknown> = {
    ambiguity: { ambiguous: false, candidates: [] },
    bounds: { count: page.length, limit, next_offset, offset, truncated },
    coverage: {
      language,
      reason:
        kind === "taint_path"
          ? "taint paths are reducer-owned evidence derived from parser value-flow facts"
          : "active parser dataflow facts matched the requested scope",
      state: kind === "taint_path" ? "derived" : "exact",
    },
    next_offset,
    offset,
    pagination: pageMeta(page.length, limit, offset, truncated),
    query,
  };
  if (kind === "taint_path") {
    base["paths"] = page.map((row, i) => ({
      confidence: 0.8,
      evidence_handle: row.evidence_handle,
      fact_label: "derived_reducer_evidence",
      function_name: row.function_name,
      language: row.language,
      relative_path: row.relative_path,
      repo_id: row.repo_id,
      sink_kind: "sql_query",
      sink_line: 20 + i,
      source_kind: "http_param",
      source_line: row.line_number,
    }));
  } else if (kind === "reaching_def") {
    base["definitions"] = page.map((row) => ({
      ...row,
      def_use: [{ def_line: row.line_number, use_line: row.line_number + 2, variable: "value" }],
      fact_label: "exact_parser_fact",
      overflow: false,
    }));
  } else if (kind === "pdg_summary") {
    base["summaries"] = page.map((row) => ({
      ...row,
      cfg_block_count: 3,
      cfg_edge_count: 2,
      control_dependence_count: 1,
      coverage_state: "derived",
      def_use_count: 2,
      fact_label: "partial_derived_summary",
    }));
  } else {
    base["functions"] = page.map((row) => ({
      ...row,
      cfg: { blocks: [{ id: "b0" }], edges: [{ from: "b0", to: "b1" }] },
      control_dependence_count: 1,
      def_use_count: 2,
      fact_label: "exact_parser_fact",
      overflow: false,
    }));
  }
  return { capability, data: base };
}

export function demoSemanticHints(capability: string, params: URLSearchParams): DemoCodeResult {
  const limitRaw = params.get("limit");
  let limit = 50;
  if (limitRaw !== null && limitRaw !== "") {
    const parsed = Number(limitRaw);
    if (!Number.isInteger(parsed) || parsed < 1 || parsed > 200) {
      return invalid(capability, "limit must be an integer between 1 and 200");
    }
    limit = parsed;
  }
  const cursor = params.get("cursor") ?? "";
  let offset = 0;
  if (cursor !== "") {
    const parsed = Number(cursor);
    if (!Number.isInteger(parsed) || parsed < 0) {
      return invalid(capability, "cursor must be a non-negative integer offset");
    }
    offset = parsed;
  }
  const updatedSince = params.get("updated_since") ?? "";
  if (updatedSince !== "" && Number.isNaN(Date.parse(updatedSince))) {
    return invalid(capability, "updated_since must be an RFC3339 timestamp");
  }
  const filterKeys = [
    "fact_id",
    "scope_id",
    "generation_id",
    "repo",
    "target_id",
    "service_id",
    "source_class",
    "source_id",
    "document_id",
    "section_id",
    "relative_path",
    "entity_id",
    "provider_profile_id",
    "provider_kind",
    "prompt_version",
    "redaction_version",
    "extraction_mode",
    "policy_state",
    "redaction_state",
    "freshness_state",
    "admission_state",
    "corroboration_state",
    "observation_type",
    "hint_type",
    "relationship_kind",
    "q",
  ];
  const hasFilter =
    updatedSince !== "" || filterKeys.some((key) => (params.get(key) ?? "").trim() !== "");
  if (!hasFilter) {
    return invalid(
      capability,
      "semantic evidence reads require scope_id, repo, provider_profile_id, source, subject, status, freshness, or fact_id filter",
    );
  }
  const repo = params.get("repo") ?? "repository:checkout-service";
  const query = (params.get("q") ?? "").toLowerCase();
  const hintType = params.get("hint_type") ?? "";
  const all = Array.from({ length: 30 }, (_, i) => ({
    fact_id: `fact:demo:hint-${i + 1}`,
    fact_kind: "semantic_code_hint",
    generation_id: "generation:demo:1",
    hint_id: `hint:demo:${i + 1}`,
    hint_text: `Consider caching checkout helper ${i + 1}.`,
    hint_type: i % 2 === 0 ? "performance" : "maintainability",
    observed_at: "2026-01-01T00:00:00Z",
    relationship_kind: "calls",
    scope_id: repo,
    source: { relative_path: `src/hints/helper${i + 1}.ts`, repository_id: repo },
    source_system: "demo",
    subject: {
      entity_id: `content-entity:demo:hint-${i + 1}`,
      entity_kind: "Function",
      relative_path: `src/hints/helper${i + 1}.ts`,
      repository_id: repo,
    },
    truth_basis: "semantic_evidence",
  }));
  const filtered = all.filter(
    (row) =>
      (hintType === "" || row.hint_type === hintType) &&
      (query === "" || row.hint_text.toLowerCase().includes(query)),
  );
  const page = filtered.slice(offset, offset + limit);
  const hasMore = offset + page.length < filtered.length;
  const data: Record<string, unknown> = {
    code_hints: page,
    count: page.length,
    generation_binding: {},
    limit,
    pagination: { has_more: hasMore, limit, returned: page.length },
    states: {},
    truncated: hasMore,
  };
  if (hasMore) data["next_cursor"] = String(offset + page.length);
  return { capability, data };
}
