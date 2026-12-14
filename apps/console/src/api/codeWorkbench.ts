// api/codeWorkbench.ts
// AbortSignal-aware loaders for the /code-graph workbench (#12805). Each
// loader issues exactly one bounded request; validation messages that the
// UI checks client-side live in codeGraphTabState, while these loaders only
// clamp pagination into the Go handlers' accepted ranges.

import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import {
  clampInt,
  extractCodeError,
  isCallerAbort,
  nonEmpty,
  normalizeCallChainPage,
  normalizeCodeFlowPage,
  normalizeComparePathsPage,
  normalizeDivergenceFindingsPage,
  normalizeDivergenceInvestigation,
  normalizeDivergenceReport,
  normalizeRouteCallersPage,
  normalizeSemanticCodeHintsPage,
  positiveOrDefault,
} from "./codeWorkbenchNormalize";
import type {
  CallChainPage,
  CallChainQuery,
  CodeFlowKind,
  CodeFlowPage,
  CodeFlowQuery,
  ComparePathsPage,
  ComparePathsQuery,
  DivergenceFindingsPage,
  DivergenceFindingsQuery,
  DivergenceInvestigateQuery,
  DivergenceInvestigation,
  DivergenceReport,
  DivergenceReportQuery,
  RouteCallersPage,
  RouteCallersQuery,
  SemanticCodeHintsPage,
  SemanticCodeHintsQuery,
} from "./codeWorkbenchTypes";
import { EshuEnvelopeError } from "./envelope";

export { CODE_FLOW_KINDS, DIVERGENCE_KINDS } from "./codeWorkbenchTypes";
export type {
  CallChainPage,
  CallChainQuery,
  CodeFlowKind,
  CodeFlowPage,
  CodeFlowQuery,
  ComparePathsPage,
  ComparePathsQuery,
  DivergenceFindingsPage,
  DivergenceFindingsQuery,
  DivergenceInvestigateQuery,
  DivergenceInvestigation,
  DivergenceReport,
  DivergenceReportQuery,
  RouteCallersPage,
  RouteCallersQuery,
  SemanticCodeHintsPage,
  SemanticCodeHintsQuery,
};

export const codeWorkbenchPaths = {
  callChain: "/api/v0/code/call-chain",
  compare: "/api/v0/code/call-chain/compare",
  divergenceFindings: "/api/v0/code/divergence/findings",
  divergenceInvestigate: "/api/v0/code/divergence/investigate",
  divergenceReport: "/api/v0/code/divergence/report",
  flowCfg: "/api/v0/code/flow/cfg-summary",
  flowPdg: "/api/v0/code/flow/pdg-summary",
  flowReaching: "/api/v0/code/flow/reaching-def",
  flowTaint: "/api/v0/code/flow/taint-path",
  routeCallers: "/api/v0/code/routes/callers",
  semanticHints: "/api/v0/semantic/code-hints",
} as const;

async function postSingle<TData>(
  client: EshuApiClient,
  path: string,
  body: Record<string, unknown>,
  normalize: (raw: unknown) => TData,
  fallback: string,
  options?: EshuApiRequestOptions,
): Promise<TData> {
  try {
    const envelope =
      options?.signal !== undefined
        ? await client.post<unknown>(path, body, { signal: options.signal })
        : await client.post<unknown>(path, body);
    if (envelope.error !== null) throw new EshuEnvelopeError(envelope.error);
    if (envelope.data === null) throw new Error("Eshu envelope success response is missing data");
    return normalize(envelope.data);
  } catch (err: unknown) {
    if (isCallerAbort(err, options?.signal)) throw err;
    throw new Error(extractCodeError(err, fallback));
  }
}

function setStr(body: Record<string, unknown>, key: string, value: string | undefined): void {
  const v = nonEmpty(value);
  if (v !== "") body[key] = v;
}

export async function loadCallChain(
  client: EshuApiClient,
  query: CallChainQuery,
  options?: EshuApiRequestOptions,
): Promise<CallChainPage> {
  const body: Record<string, unknown> = {
    limit: positiveOrDefault(query.limit, 5, 50),
    offset: clampInt(query.offset, 0, 0, 1000),
  };
  setStr(body, "start", query.start);
  setStr(body, "end", query.end);
  setStr(body, "start_entity_id", query.startEntityId);
  setStr(body, "end_entity_id", query.endEntityId);
  setStr(body, "repo_id", query.repoId);
  if (query.crossRepo === true) {
    body["cross_repo"] = true;
    setStr(body, "start_repo_id", query.startRepoId);
    setStr(body, "end_repo_id", query.endRepoId);
  }
  if (typeof query.maxDepth === "number")
    body["max_depth"] = positiveOrDefault(query.maxDepth, 5, 10);
  return postSingle(
    client,
    codeWorkbenchPaths.callChain,
    body,
    normalizeCallChainPage,
    "failed to load call chain",
    options,
  );
}

export async function loadComparePaths(
  client: EshuApiClient,
  query: ComparePathsQuery,
  options?: EshuApiRequestOptions,
): Promise<ComparePathsPage> {
  const limit = positiveOrDefault(query.limit, 5, 20);
  const body: Record<string, unknown> = {
    limit,
    max_paths: limit,
    offset: clampInt(query.offset, 0, 0, 1000),
    repo_id: nonEmpty(query.repoId),
  };
  setStr(body, "start", query.start);
  setStr(body, "end", query.end);
  setStr(body, "start_entity_id", query.startEntityId);
  setStr(body, "end_entity_id", query.endEntityId);
  if (typeof query.maxDepth === "number")
    body["max_depth"] = positiveOrDefault(query.maxDepth, 4, 6);
  return postSingle(
    client,
    codeWorkbenchPaths.compare,
    body,
    normalizeComparePathsPage,
    "failed to compare call paths",
    options,
  );
}

export async function loadRouteCallers(
  client: EshuApiClient,
  query: RouteCallersQuery,
  options?: EshuApiRequestOptions,
): Promise<RouteCallersPage> {
  const body: Record<string, unknown> = {
    limit: positiveOrDefault(query.limit, 25, 100),
    offset: clampInt(query.offset, 0, 0, 10000),
    path: nonEmpty(query.path),
  };
  setStr(body, "repo_id", query.repoId);
  setStr(body, "service_id", query.serviceId);
  setStr(body, "service_name", query.serviceName);
  setStr(body, "method", query.method);
  if (typeof query.maxDepth === "number")
    body["max_depth"] = positiveOrDefault(query.maxDepth, 2, 5);
  return postSingle(
    client,
    codeWorkbenchPaths.routeCallers,
    body,
    normalizeRouteCallersPage,
    "failed to load route callers",
    options,
  );
}

export async function loadDivergenceFindings(
  client: EshuApiClient,
  query: DivergenceFindingsQuery,
  options?: EshuApiRequestOptions,
): Promise<DivergenceFindingsPage> {
  const body: Record<string, unknown> = {
    limit: positiveOrDefault(query.limit, 25, 100),
    offset: clampInt(query.offset, 0, 0, 10000),
    repo_id: nonEmpty(query.repoId),
  };
  setStr(body, "kind", query.kind);
  if (typeof query.includeTests === "boolean") body["include_tests"] = query.includeTests;
  return postSingle(
    client,
    codeWorkbenchPaths.divergenceFindings,
    body,
    normalizeDivergenceFindingsPage,
    "failed to load divergence findings",
    options,
  );
}

export async function loadDivergenceReport(
  client: EshuApiClient,
  query: DivergenceReportQuery,
  options?: EshuApiRequestOptions,
): Promise<DivergenceReport> {
  const top = positiveOrDefault(query.topPerKind, 3, 10);
  const body: Record<string, unknown> = {
    limit: top,
    offset: clampInt(query.offset, 0, 0, 10000),
    repo_id: nonEmpty(query.repoId),
    top_per_kind: top,
  };
  if (typeof query.includeTests === "boolean") body["include_tests"] = query.includeTests;
  return postSingle(
    client,
    codeWorkbenchPaths.divergenceReport,
    body,
    normalizeDivergenceReport,
    "failed to load divergence report",
    options,
  );
}

export async function loadDivergenceInvestigation(
  client: EshuApiClient,
  query: DivergenceInvestigateQuery,
  options?: EshuApiRequestOptions,
): Promise<DivergenceInvestigation> {
  const body: Record<string, unknown> = {
    fingerprint: nonEmpty(query.fingerprint),
    kind: nonEmpty(query.kind),
    repo_id: nonEmpty(query.repoId),
  };
  if (typeof query.includeTests === "boolean") body["include_tests"] = query.includeTests;
  return postSingle(
    client,
    codeWorkbenchPaths.divergenceInvestigate,
    body,
    normalizeDivergenceInvestigation,
    "failed to investigate divergence finding",
    options,
  );
}

const flowPath: Record<CodeFlowKind, string> = {
  "cfg-summary": codeWorkbenchPaths.flowCfg,
  "pdg-summary": codeWorkbenchPaths.flowPdg,
  "reaching-def": codeWorkbenchPaths.flowReaching,
  "taint-path": codeWorkbenchPaths.flowTaint,
};

export async function loadCodeFlow(
  client: EshuApiClient,
  kind: CodeFlowKind,
  query: CodeFlowQuery,
  options?: EshuApiRequestOptions,
): Promise<CodeFlowPage> {
  const body: Record<string, unknown> = {
    limit: positiveOrDefault(query.limit, 25, 100),
    offset: clampInt(query.offset, 0, 0, 10000),
    repo_id: nonEmpty(query.repoId),
  };
  setStr(body, "language", query.language);
  setStr(body, "symbol", query.symbol);
  setStr(body, "file_path", query.filePath);
  if (typeof query.line === "number" && query.line > 0) body["line"] = Math.trunc(query.line);
  return postSingle(
    client,
    flowPath[kind],
    body,
    (raw) => normalizeCodeFlowPage(raw, kind),
    "failed to load code flow",
    options,
  );
}

export async function loadSemanticCodeHints(
  client: EshuApiClient,
  query: SemanticCodeHintsQuery,
  options?: EshuApiRequestOptions,
): Promise<SemanticCodeHintsPage> {
  const params = new URLSearchParams();
  params.set("limit", String(positiveOrDefault(query.limit, 25, 200)));
  const set = (key: string, value: string | undefined): void => {
    const v = nonEmpty(value);
    if (v !== "") params.set(key, v);
  };
  set("repo", query.repo);
  set("scope_id", query.scopeId);
  set("entity_id", query.entityId);
  set("target_id", query.targetId);
  set("service_id", query.serviceId);
  set("relative_path", query.relativePath);
  set("hint_type", query.hintType);
  set("q", query.query);
  set("cursor", query.cursor);
  const path = `${codeWorkbenchPaths.semanticHints}?${params.toString()}`;
  try {
    const envelope =
      options?.signal !== undefined
        ? await client.get<unknown>(path, { signal: options.signal })
        : await client.get<unknown>(path);
    if (envelope.error !== null) throw new EshuEnvelopeError(envelope.error);
    if (envelope.data === null) throw new Error("Eshu envelope success response is missing data");
    return normalizeSemanticCodeHintsPage(envelope.data);
  } catch (err: unknown) {
    if (isCallerAbort(err, options?.signal)) throw err;
    throw new Error(extractCodeError(err, "failed to load semantic code hints"));
  }
}
