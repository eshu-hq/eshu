// pages/codeGraph/codeGraphTabState.ts
// Tab definitions and Go-exact client validation for /code-graph (#12805).

export type CodeGraphTabId = "call-graph" | "route-callers" | "divergence" | "flow" | "hints";

export interface CodeGraphTabDef {
  readonly description: string;
  readonly id: CodeGraphTabId;
  readonly label: string;
}

export const CODE_GRAPH_TABS: readonly CodeGraphTabDef[] = [
  {
    description: "Relationship graph, call chains, and path comparison",
    id: "call-graph",
    label: "Call Graph & Compare",
  },
  {
    description: "Callers and callees of an exact route handler",
    id: "route-callers",
    label: "Route Callers",
  },
  {
    description: "Parallel implementations and divergence findings",
    id: "divergence",
    label: "Code Divergence",
  },
  {
    description: "CFG, PDG, reaching-definition, and taint-path evidence",
    id: "flow",
    label: "Control/Data Flow",
  },
  {
    description: "Opt-in non-canonical semantic code hints",
    id: "hints",
    label: "Semantic Code Hints",
  },
];

export function parseCodeGraphTab(value: string | null): CodeGraphTabId {
  return CODE_GRAPH_TABS.some((tab) => tab.id === value) ? (value as CodeGraphTabId) : "call-graph";
}

export function buildCodeGraphTabSearch(
  current: URLSearchParams,
  tab: CodeGraphTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  if (tab === "call-graph") next.delete("tab");
  else next.set("tab", tab);
  return next;
}

export const DIVERGENCE_KIND_OPTIONS: readonly { readonly id: string; readonly label: string }[] = [
  { id: "", label: "All kinds" },
  { id: "exact", label: "Exact" },
  { id: "renamed", label: "Renamed" },
  { id: "drifted", label: "Drifted" },
  { id: "wrapper_bypass", label: "Wrapper bypass" },
  { id: "convention_outlier", label: "Convention outlier" },
];

export const FLOW_KIND_OPTIONS: readonly { readonly id: string; readonly label: string }[] = [
  { id: "cfg-summary", label: "CFG summary" },
  { id: "pdg-summary", label: "PDG summary" },
  { id: "reaching-def", label: "Reaching definitions" },
  { id: "taint-path", label: "Taint paths" },
];

export function validateCallChain(input: {
  readonly crossRepo: boolean;
  readonly end: string;
  readonly endEntityId: string;
  readonly endRepoId: string;
  readonly limit: number;
  readonly offset: number;
  readonly repoId: string;
  readonly start: string;
  readonly startEntityId: string;
  readonly startRepoId: string;
}): string {
  if (input.start.trim() === "" && input.startEntityId.trim() === "") {
    return "start or start_entity_id is required";
  }
  if (input.end.trim() === "" && input.endEntityId.trim() === "") {
    return "end or end_entity_id is required";
  }
  if (!Number.isFinite(input.limit) || input.limit < 0) return "limit must be >= 0";
  if (!Number.isFinite(input.offset) || input.offset < 0) return "offset must be >= 0";
  if (input.offset > 1000) return "offset must be <= 1000";
  if (!input.crossRepo && (input.startRepoId.trim() !== "" || input.endRepoId.trim() !== "")) {
    return "start_repo_id and end_repo_id require cross_repo";
  }
  if (input.crossRepo && input.startRepoId.trim() === "" && input.repoId.trim() === "") {
    return "cross_repo call-chain traversal requires start_repo_id or repo_id";
  }
  if (input.crossRepo && input.endRepoId.trim() === "" && input.repoId.trim() === "") {
    return "cross_repo call-chain traversal requires end_repo_id or repo_id";
  }
  return "";
}

export function validateCompare(input: {
  readonly limit: number;
  readonly offset: number;
  readonly repoId: string;
}): string {
  if (input.repoId.trim() === "") return "repo_id is required";
  if (!Number.isFinite(input.limit) || input.limit < 1) return "limit must be >= 1";
  if (input.limit > 20) return "limit must be between 1 and 20";
  if (!Number.isFinite(input.offset) || input.offset < 0) return "offset must be >= 0";
  if (input.offset > 1000) return "offset must be <= 1000";
  return "";
}

export function validateRouteCallers(input: {
  readonly offset: number;
  readonly path: string;
  readonly repoId: string;
  readonly serviceId: string;
  readonly serviceName: string;
}): string {
  if (!Number.isFinite(input.offset) || input.offset < 0) return "offset must be >= 0";
  if (input.offset > 10000) return "offset must be <= 10000";
  if (input.path.trim() === "") return "path is required";
  if (
    input.repoId.trim() === "" &&
    input.serviceId.trim() === "" &&
    input.serviceName.trim() === ""
  ) {
    return "repo_id, service_id, or service_name is required";
  }
  return "";
}

const DIVERGENCE_KINDS = new Set([
  "",
  "exact",
  "renamed",
  "drifted",
  "wrapper_bypass",
  "convention_outlier",
  "parallel_implementation.exact",
  "parallel_implementation.renamed",
  "parallel_implementation.drifted",
  "parallel_implementation.wrapper_bypass",
  "parallel_implementation.convention_outlier",
]);

export function validateDivergenceFindings(input: {
  readonly kind: string;
  readonly limit: number;
  readonly offset: number;
  readonly repoId: string;
}): string {
  if (input.repoId.trim() === "") return "repo_id is required";
  if (!DIVERGENCE_KINDS.has(input.kind)) {
    return 'kind must be one of: "", "exact", "renamed", "drifted", "wrapper_bypass", "convention_outlier" (qualified "parallel_implementation.*" spellings accepted)';
  }
  if (!Number.isFinite(input.limit) || input.limit < 1) return "limit must be >= 1";
  if (input.limit > 100) return "limit must be <= 100";
  if (!Number.isFinite(input.offset) || input.offset < 0) return "offset must be >= 0";
  if (input.offset > 10000) return "offset must be <= 10000";
  return "";
}

export function validateDivergenceInvestigate(input: {
  readonly fingerprint: string;
  readonly kind: string;
  readonly repoId: string;
}): string {
  if (input.repoId.trim() === "") return "repo_id is required";
  if (input.kind === "" || !DIVERGENCE_KINDS.has(input.kind)) {
    return 'kind must be one of: "exact", "renamed", "drifted", "wrapper_bypass", "convention_outlier" (qualified "parallel_implementation.*" spellings accepted)';
  }
  if (input.fingerprint.trim() === "") return "fingerprint is required";
  return "";
}

export function validateCodeFlow(input: {
  readonly offset: number;
  readonly repoId: string;
}): string {
  if (!Number.isFinite(input.offset) || input.offset < 0) return "offset must be >= 0";
  if (input.offset > 10000) return "offset must be <= 10000";
  if (input.repoId.trim() === "") return "repo_id is required";
  return "";
}

export function validateSemanticHints(input: {
  readonly cursor: string;
  readonly hasFilter: boolean;
  readonly limit: number;
}): string {
  if (!Number.isInteger(input.limit) || input.limit < 1 || input.limit > 200) {
    return "limit must be an integer between 1 and 200";
  }
  if (input.cursor.trim() !== "") {
    const parsed = Number(input.cursor);
    if (!Number.isInteger(parsed) || parsed < 0)
      return "cursor must be a non-negative integer offset";
  }
  if (!input.hasFilter) {
    return "semantic evidence reads require scope_id, repo, provider_profile_id, source, subject, status, freshness, or fact_id filter";
  }
  return "";
}
