// api/codeWorkbenchNormalize.ts
// Defensive wire-to-UI normalizers for the /code-graph workbench (#12805).

import { EshuApiHttpError } from "./client";
import type {
  CallChainNode,
  CallChainPage,
  CodeFlowPage,
  CodeFlowRow,
  CodePageMeta,
  ComparePathsPage,
  DivergenceFinding,
  DivergenceFindingsPage,
  DivergenceInvestigation,
  DivergenceMember,
  DivergenceReport,
  RouteCallerRow,
  RouteCallersPage,
  SemanticCodeHintRow,
  SemanticCodeHintsPage,
} from "./codeWorkbenchTypes";
import { EshuEnvelopeError } from "./envelope";

export function asRecord(v: unknown): Record<string, unknown> | null {
  return v !== null && typeof v === "object" && !Array.isArray(v)
    ? (v as Record<string, unknown>)
    : null;
}
export function asArray(v: unknown): readonly unknown[] {
  return Array.isArray(v) ? v : [];
}
export function str(v: unknown): string {
  return typeof v === "string" ? v.trim() : "";
}
export function num(v: unknown, fallback = 0): number {
  return typeof v === "number" && Number.isFinite(v) ? v : fallback;
}
export function optNum(v: unknown): number | null {
  return typeof v === "number" && Number.isFinite(v) ? v : null;
}
export function nonEmpty(v: string | undefined): string {
  return v ? v.trim() : "";
}
export function clampInt(
  v: number | undefined,
  fallback: number,
  min: number,
  max: number,
): number {
  if (typeof v !== "number" || !Number.isFinite(v)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(v)));
}
export function positiveOrDefault(v: number | undefined, fallback: number, max: number): number {
  if (typeof v !== "number" || !Number.isFinite(v)) return fallback;
  const truncated = Math.trunc(v);
  if (truncated <= 0) return fallback;
  return Math.min(max, truncated);
}
export function isCallerAbort(err: unknown, signal?: AbortSignal): boolean {
  return signal?.aborted === true && err instanceof Error && err.name === "AbortError";
}
export function extractCodeError(err: unknown, fallback: string): string {
  if (err instanceof EshuEnvelopeError) return err.message || fallback;
  if (err instanceof EshuApiHttpError) return err.message || fallback;
  if (err instanceof Error && err.message.trim() !== "") return err.message;
  return fallback;
}
function countRecord(v: unknown): Readonly<Record<string, number>> {
  const rec = asRecord(v);
  if (!rec) return {};
  const out: Record<string, number> = {};
  for (const [k, raw] of Object.entries(rec)) {
    if (typeof raw === "number" && Number.isFinite(raw)) out[k] = raw;
  }
  return out;
}
function boolRecord(v: unknown): Readonly<Record<string, boolean>> {
  const rec = asRecord(v);
  if (!rec) return {};
  const out: Record<string, boolean> = {};
  for (const [k, raw] of Object.entries(rec)) {
    if (typeof raw === "boolean") out[k] = raw;
  }
  return out;
}
function isTruncated(v: unknown): boolean {
  if (typeof v === "boolean") return v;
  const rec = asRecord(v);
  if (!rec) return false;
  return Object.values(rec).some((flag) => flag === true);
}
function pageMeta(rec: Record<string, unknown>, fallbackLimit: number): CodePageMeta {
  return {
    limit: num(rec["limit"], fallbackLimit),
    nextOffset: optNum(rec["next_offset"]),
    offset: num(rec["offset"], 0),
    truncated: isTruncated(rec["truncated"]),
  };
}
function nodes(v: unknown): readonly CallChainNode[] {
  return asArray(v).map((raw) => {
    if (typeof raw === "string") return { id: raw, name: raw };
    const r = asRecord(raw) ?? {};
    const id = str(r["id"]) || str(r["entity_id"]) || str(r["uid"]);
    return { id, name: str(r["name"]) || id };
  });
}

export function normalizeCallChainPage(raw: unknown): CallChainPage {
  const rec = asRecord(raw) ?? {};
  const chains = asArray(rec["chains"]).map((item) => {
    const r = asRecord(item) ?? {};
    return { chain: nodes(r["chain"]), depth: num(r["depth"]) };
  });
  return {
    chains,
    count: num(rec["count"], chains.length),
    end: str(rec["end"]),
    page: pageMeta(rec, 5),
    repoId: str(rec["repo_id"]),
    start: str(rec["start"]),
  };
}

export function normalizeComparePathsPage(raw: unknown): ComparePathsPage {
  const rec = asRecord(raw) ?? {};
  const paths = asArray(rec["paths"]).map((item) => {
    const r = asRecord(item) ?? {};
    return { confidence: num(r["confidence"]), depth: num(r["depth"]), nodes: nodes(r["nodes"]) };
  });
  return {
    page: pageMeta(rec, 5),
    paths,
    repoId: str(rec["repo_id"]),
    visited: num(rec["visited"]),
  };
}

function routeRow(raw: unknown): RouteCallerRow {
  const r = asRecord(raw) ?? {};
  return {
    depth: num(r["depth"]),
    endLine: num(r["end_line"]),
    entityId: str(r["entity_id"]),
    filePath: str(r["file_path"]),
    language: str(r["language"]),
    name: str(r["name"]),
    repoId: str(r["repo_id"]),
    startLine: num(r["start_line"]),
  };
}

export function normalizeRouteCallersPage(raw: unknown): RouteCallersPage {
  const rec = asRecord(raw) ?? {};
  const route = asRecord(rec["route"]) ?? {};
  const handlerRaw = rec["handler"];
  return {
    callees: asArray(rec["callees"]).map(routeRow),
    callers: asArray(rec["callers"]).map(routeRow),
    handler: handlerRaw === null || handlerRaw === undefined ? null : routeRow(handlerRaw),
    page: pageMeta(rec, 25),
    partial: rec["partial"] === true,
    routeFramework: str(route["framework"]),
    routeMethod: str(route["method"]),
    routePath: str(route["path"]),
    status: str(rec["status"]),
    unsupported: asArray(rec["unsupported"])
      .filter((v): v is string => typeof v === "string")
      .map((v) => v.trim())
      .filter(Boolean),
  };
}

function member(raw: unknown): DivergenceMember {
  const r = asRecord(raw) ?? {};
  return {
    endLine: num(r["end_line"]),
    entityId: str(r["entity_id"]),
    entityName: str(r["entity_name"]),
    entityType: str(r["entity_type"]),
    filePath: str(r["file_path"]) || str(r["relative_path"]),
    language: str(r["language"]),
    startLine: num(r["start_line"]),
    tokenCount: num(r["token_count"]),
  };
}

export function normalizeDivergenceFinding(raw: unknown): DivergenceFinding {
  const r = asRecord(raw) ?? {};
  const members = asArray(r["members"]).map(member);
  return {
    confidence: optNum(r["confidence"]),
    fingerprint: str(r["fingerprint"]),
    id: str(r["finding_id"]) || str(r["id"]),
    kind: str(r["kind"]),
    members,
    membersTruncated: r["members_truncated"] === true,
    reasons: asArray(r["reasons"]).map((item) => {
      const rr = asRecord(item) ?? {};
      return { code: str(rr["code"]), sentence: str(rr["sentence"]) };
    }),
    score: num(r["score"]),
    totalMembers: num(r["total_members"], members.length),
  };
}

export function normalizeDivergenceFindingsPage(raw: unknown): DivergenceFindingsPage {
  const rec = asRecord(raw) ?? {};
  return {
    findings: asArray(rec["findings"]).map(normalizeDivergenceFinding),
    kind: str(rec["kind"]),
    page: pageMeta(rec, 25),
    repoId: str(rec["repo_id"]),
    suppressions: countRecord(rec["suppressions"]),
  };
}

export function normalizeDivergenceReport(raw: unknown): DivergenceReport {
  const rec = asRecord(raw) ?? {};
  const topRaw = asRecord(rec["top"]) ?? asRecord(rec["top_by_kind"]) ?? {};
  const top: Record<string, readonly DivergenceFinding[]> = {};
  for (const [k, v] of Object.entries(topRaw)) {
    top[k] = asArray(v).map(normalizeDivergenceFinding);
  }
  return {
    counts: countRecord(rec["counts"]),
    page: pageMeta(rec, 3),
    repoId: str(rec["repo_id"]),
    suppressions: countRecord(rec["suppressions"]),
    top,
    total: num(rec["total"]),
    truncatedByKind: boolRecord(rec["truncated_by_kind"] ?? rec["truncated"]),
  };
}

export function normalizeDivergenceInvestigation(raw: unknown): DivergenceInvestigation {
  const rec = asRecord(raw) ?? {};
  const findingRaw = rec["finding"];
  return {
    finding:
      findingRaw === null || findingRaw === undefined
        ? null
        : normalizeDivergenceFinding(findingRaw),
    nextSteps: asArray(rec["next_steps"]).map((item) => {
      const r = asRecord(item) ?? {};
      return { purpose: str(r["purpose"]), tool: str(r["tool"]) };
    }),
    repoId: str(rec["repo_id"]),
    truncated: rec["truncated"] === true,
  };
}

function flowSummary(kind: string, r: Record<string, unknown>): string {
  if (kind === "taint-path" || kind === "taint_path") {
    return `${str(r["source_kind"]) || "source"} line ${num(r["source_line"])} to ${str(r["sink_kind"]) || "sink"} line ${num(r["sink_line"])}`;
  }
  if (kind === "cfg-summary" || kind === "cfg_summary") {
    const cfg = asRecord(r["cfg"]) ?? {};
    return `CFG blocks ${asArray(cfg["blocks"]).length}, edges ${asArray(cfg["edges"]).length}, def-use ${num(r["def_use_count"])}`;
  }
  if (kind === "pdg-summary" || kind === "pdg_summary") {
    return `CFG ${num(r["cfg_block_count"])}/${num(r["cfg_edge_count"])}, def-use ${num(r["def_use_count"])}, control ${num(r["control_dependence_count"])}`;
  }
  return `def-use entries ${asArray(r["def_use"]).length}`;
}

export function normalizeCodeFlowPage(raw: unknown, kind: string): CodeFlowPage {
  const rec = asRecord(raw) ?? {};
  const query = asRecord(rec["query"]) ?? {};
  const coverage = asRecord(rec["coverage"]) ?? {};
  const familyKey =
    kind === "taint-path"
      ? "paths"
      : kind === "reaching-def"
        ? "definitions"
        : kind === "pdg-summary"
          ? "summaries"
          : "functions";
  const rows: readonly CodeFlowRow[] = asArray(rec[familyKey]).map((item) => {
    const r = asRecord(item) ?? {};
    return {
      factLabel: str(r["fact_label"]),
      filePath: str(r["relative_path"]) || str(r["file_path"]),
      functionName: str(r["function_name"]),
      functionUid: str(r["function_uid"]),
      language: str(r["language"]),
      line: num(r["line_number"] ?? r["source_line"]),
      summary: flowSummary(kind, r),
    };
  });
  const bounds = asRecord(rec["bounds"]) ?? {};
  return {
    coverageReason: str(coverage["reason"]),
    coverageState: str(coverage["state"]),
    kind: str(query["kind"]) || kind,
    page: {
      limit: num(bounds["limit"] ?? rec["limit"], 25),
      nextOffset: optNum(rec["next_offset"] ?? bounds["next_offset"]),
      offset: num(rec["offset"] ?? bounds["offset"], 0),
      truncated: bounds["truncated"] === true || rec["truncated"] === true,
    },
    rows,
  };
}

function hintRow(raw: unknown): SemanticCodeHintRow {
  const r = asRecord(raw) ?? {};
  const subject = asRecord(r["subject"]) ?? {};
  return {
    factId: str(r["fact_id"]),
    generationId: str(r["generation_id"]),
    hintText: str(r["hint_text"]) || str(r["observation_text"]),
    hintType: str(r["hint_type"]),
    observedAt: str(r["observed_at"]),
    relationshipKind: str(r["relationship_kind"]),
    scopeId: str(r["scope_id"]),
    target: str(subject["entity_id"]),
  };
}

export function normalizeSemanticCodeHintsPage(raw: unknown): SemanticCodeHintsPage {
  const rec = asRecord(raw) ?? {};
  const hints = asArray(rec["code_hints"]).map(hintRow);
  return {
    count: num(rec["count"], hints.length),
    hints,
    limit: num(rec["limit"], 25),
    nextCursor: str(rec["next_cursor"]),
    truncated: rec["truncated"] === true,
  };
}
