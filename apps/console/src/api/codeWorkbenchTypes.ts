// api/codeWorkbenchTypes.ts
// Wire-to-UI types for the /code-graph workbench endpoints (#12805):
// call-chain, call-chain/compare, routes/callers, divergence
// findings/report/investigate, flow cfg/pdg/reaching-def/taint-path, and
// semantic code hints. Shapes mirror the Go handlers under
// go/internal/query/codequery and go/internal/query/semantic_evidence.go.

export interface CodePageMeta {
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly truncated: boolean;
}

export interface CallChainNode {
  readonly id: string;
  readonly name: string;
}

export interface CallChainRow {
  readonly chain: readonly CallChainNode[];
  readonly depth: number;
}

export interface CallChainPage {
  readonly chains: readonly CallChainRow[];
  readonly count: number;
  readonly end: string;
  readonly page: CodePageMeta;
  readonly repoId: string;
  readonly start: string;
}

export interface CallChainQuery {
  readonly crossRepo?: boolean;
  readonly end?: string;
  readonly endEntityId?: string;
  readonly endRepoId?: string;
  readonly limit?: number;
  readonly maxDepth?: number;
  readonly offset?: number;
  readonly repoId?: string;
  readonly start?: string;
  readonly startEntityId?: string;
  readonly startRepoId?: string;
}

export interface ComparePathRow {
  readonly confidence: number;
  readonly depth: number;
  readonly nodes: readonly CallChainNode[];
}

export interface ComparePathsPage {
  readonly page: CodePageMeta;
  readonly paths: readonly ComparePathRow[];
  readonly repoId: string;
  readonly visited: number;
}

export interface ComparePathsQuery {
  readonly end?: string;
  readonly endEntityId?: string;
  readonly limit?: number;
  readonly maxDepth?: number;
  readonly offset?: number;
  readonly repoId: string;
  readonly start?: string;
  readonly startEntityId?: string;
}

export interface RouteCallerRow {
  readonly depth: number;
  readonly endLine: number;
  readonly entityId: string;
  readonly filePath: string;
  readonly language: string;
  readonly name: string;
  readonly repoId: string;
  readonly startLine: number;
}

export interface RouteCallersPage {
  readonly callees: readonly RouteCallerRow[];
  readonly callers: readonly RouteCallerRow[];
  readonly handler: RouteCallerRow | null;
  readonly page: CodePageMeta;
  readonly partial: boolean;
  readonly routeFramework: string;
  readonly routeMethod: string;
  readonly routePath: string;
  readonly status: string;
  readonly unsupported: readonly string[];
}

export interface RouteCallersQuery {
  readonly limit?: number;
  readonly maxDepth?: number;
  readonly method?: string;
  readonly offset?: number;
  readonly path: string;
  readonly repoId?: string;
  readonly serviceId?: string;
  readonly serviceName?: string;
}

export const DIVERGENCE_KINDS = [
  "",
  "exact",
  "renamed",
  "drifted",
  "wrapper_bypass",
  "convention_outlier",
] as const;
export type DivergenceKind = (typeof DIVERGENCE_KINDS)[number];

export interface DivergenceMember {
  readonly endLine: number;
  readonly entityId: string;
  readonly entityName: string;
  readonly entityType: string;
  readonly filePath: string;
  readonly language: string;
  readonly startLine: number;
  readonly tokenCount: number;
}

export interface DivergenceFinding {
  readonly confidence: number | null;
  readonly fingerprint: string;
  readonly id: string;
  readonly kind: string;
  readonly members: readonly DivergenceMember[];
  readonly membersTruncated: boolean;
  readonly reasons: readonly { readonly code: string; readonly sentence: string }[];
  readonly score: number;
  readonly totalMembers: number;
}

export interface DivergenceFindingsPage {
  readonly findings: readonly DivergenceFinding[];
  readonly kind: string;
  readonly page: CodePageMeta;
  readonly repoId: string;
  readonly suppressions: Readonly<Record<string, number>>;
}

export interface DivergenceFindingsQuery {
  readonly includeTests?: boolean;
  readonly kind?: string;
  readonly limit?: number;
  readonly offset?: number;
  readonly repoId: string;
}

export interface DivergenceReport {
  readonly counts: Readonly<Record<string, number>>;
  readonly page: CodePageMeta;
  readonly repoId: string;
  readonly suppressions: Readonly<Record<string, number>>;
  readonly top: Readonly<Record<string, readonly DivergenceFinding[]>>;
  readonly total: number;
  readonly truncatedByKind: Readonly<Record<string, boolean>>;
}

export interface DivergenceReportQuery {
  readonly includeTests?: boolean;
  readonly offset?: number;
  readonly repoId: string;
  readonly topPerKind?: number;
}

export interface DivergenceInvestigation {
  readonly finding: DivergenceFinding | null;
  readonly nextSteps: readonly {
    readonly purpose: string;
    readonly tool: string;
  }[];
  readonly repoId: string;
  readonly truncated: boolean;
}

export interface DivergenceInvestigateQuery {
  readonly fingerprint: string;
  readonly includeTests?: boolean;
  readonly kind: string;
  readonly repoId: string;
}

export const CODE_FLOW_KINDS = [
  "cfg-summary",
  "pdg-summary",
  "reaching-def",
  "taint-path",
] as const;
export type CodeFlowKind = (typeof CODE_FLOW_KINDS)[number];

export interface CodeFlowRow {
  readonly factLabel: string;
  readonly filePath: string;
  readonly functionName: string;
  readonly functionUid: string;
  readonly language: string;
  readonly line: number;
  readonly summary: string;
}

export interface CodeFlowPage {
  readonly coverageReason: string;
  readonly coverageState: string;
  readonly kind: string;
  readonly page: CodePageMeta;
  readonly rows: readonly CodeFlowRow[];
}

export interface CodeFlowQuery {
  readonly filePath?: string;
  readonly language?: string;
  readonly limit?: number;
  readonly line?: number;
  readonly offset?: number;
  readonly repoId: string;
  readonly symbol?: string;
}

export interface SemanticCodeHintRow {
  readonly factId: string;
  readonly generationId: string;
  readonly hintText: string;
  readonly hintType: string;
  readonly observedAt: string;
  readonly relationshipKind: string;
  readonly scopeId: string;
  readonly target: string;
}

export interface SemanticCodeHintsPage {
  readonly count: number;
  readonly hints: readonly SemanticCodeHintRow[];
  readonly limit: number;
  readonly nextCursor: string;
  readonly truncated: boolean;
}

export interface SemanticCodeHintsQuery {
  readonly cursor?: string;
  readonly entityId?: string;
  readonly hintType?: string;
  readonly limit?: number;
  readonly query?: string;
  readonly relativePath?: string;
  readonly repo?: string;
  readonly scopeId?: string;
  readonly serviceId?: string;
  readonly targetId?: string;
}
