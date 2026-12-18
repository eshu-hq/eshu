import { runCoalescedAbortable, type CoalescedEntry } from "./abortableCoalesce";
import type { EshuApiClient } from "./client";
import { EshuEnvelopeError } from "./envelope";
import { codeRelationshipStoryToGraph } from "./eshuGraph";
import type { CodeRelationshipStoryCoverage, CodeRelationshipStoryResponse } from "./eshuGraph";
import type { FindingRow, GraphModel } from "../console/types";

const CODE_RELATIONSHIP_TYPES = [
  "CALLS",
  "IMPORTS",
  "REFERENCES",
  "INHERITS",
  "OVERRIDES",
  "TAINT_FLOWS_TO",
] as const;

const pendingGraphLoads = new WeakMap<object, Map<string, CoalescedEntry<LoadedCodeGraph>>>();

export interface CodeGraphTarget {
  readonly entityId: string;
  readonly id: string;
  readonly name: string;
  readonly repoId?: string;
}

export interface LoadedCodeGraph {
  readonly coverage?: CodeRelationshipStoryCoverage;
  readonly graph: GraphModel;
}

export interface CodeGraphRelationshipStory extends CodeRelationshipStoryResponse {
  readonly scope?: { readonly repo_id?: string };
  readonly target_resolution?: {
    readonly status?: string;
    readonly entity_id?: string;
    readonly name?: string;
    readonly repo_id?: string;
  };
}

interface CodeStructureInventoryRecord {
  readonly end_line?: number;
  readonly entity_id?: string;
  readonly entity_name?: string;
  readonly entity_type?: string;
  readonly file_path?: string;
  readonly language?: string;
  readonly name?: string;
  readonly repo_id?: string;
  readonly start_line?: number;
}

interface CodeStructureInventoryResponse {
  readonly next_offset?: number | null;
  readonly results?: readonly CodeStructureInventoryRecord[];
  readonly truncated?: boolean;
}

export interface CodeGraphHubFunction {
  readonly endLine?: number;
  readonly entityId: string;
  readonly filePath?: string;
  readonly incomingCalls: number;
  readonly language?: string;
  readonly name: string;
  readonly outgoingCalls: number;
  readonly startLine?: number;
  readonly totalDegree: number;
}

interface CallGraphMetricsRecord {
  readonly end_line?: number;
  readonly file_path?: string;
  readonly function_id?: string;
  readonly function_name?: string;
  readonly incoming_calls?: number;
  readonly language?: string;
  readonly outgoing_calls?: number;
  readonly repo_id?: string;
  readonly start_line?: number;
  readonly total_degree?: number;
}

interface CallGraphMetricsResponse {
  readonly functions?: readonly CallGraphMetricsRecord[];
}

export interface CodeGraphInventory {
  readonly nextOffset: number | null;
  readonly symbols: readonly FindingRow[];
  readonly truncated: boolean;
}

export function loadCodeGraph(
  client: EshuApiClient,
  target: CodeGraphTarget,
  signal?: AbortSignal,
): Promise<LoadedCodeGraph> {
  return runCoalescedAbortable(
    pendingGraphLoads,
    client,
    graphLoadKey(target),
    (sharedSignal) => fetchCodeGraph(client, target, sharedSignal),
    signal,
  );
}

async function fetchCodeGraph(
  client: EshuApiClient,
  target: CodeGraphTarget,
  signal?: AbortSignal,
): Promise<LoadedCodeGraph> {
  const body = {
    direction: "both",
    entity_id: target.entityId,
    limit: 50,
    relationship_types: [...CODE_RELATIONSHIP_TYPES],
    ...(target.repoId ? { repo_id: target.repoId } : {}),
  };
  const storyPromise =
    signal !== undefined
      ? client.post<CodeGraphRelationshipStory>("/api/v0/code/relationships/story", body, {
          signal,
        })
      : client.post<CodeGraphRelationshipStory>("/api/v0/code/relationships/story", body);
  const storyEnvelope = await storyPromise;
  if (storyEnvelope.error) throw new EshuEnvelopeError(storyEnvelope.error);
  const story = validatedRelationshipStory(storyEnvelope.data ?? {}, target);
  return codeRelationshipStoryToGraph(story, {
    id: target.entityId || target.id,
    name: target.name,
  });
}

function validatedRelationshipStory(
  story: CodeGraphRelationshipStory,
  target: CodeGraphTarget,
): CodeRelationshipStoryResponse {
  const resolution = story.target_resolution;
  const status = resolution?.status?.trim().toLowerCase();
  if (status && status !== "resolved") {
    throw new Error(`code relationship target ${status} in the selected repository`);
  }
  const resolutionRepoId = clean(resolution?.repo_id);
  const scopeRepoId = clean(story.scope?.repo_id);
  if (
    target.repoId &&
    [resolutionRepoId, scopeRepoId].some((repoId) => repoId !== "" && repoId !== target.repoId)
  ) {
    throw new Error("code relationship target resolved outside the selected repository");
  }
  if (target.repoId && (resolutionRepoId === "" || scopeRepoId === "")) {
    throw new Error("code relationship story did not prove selected repository ownership");
  }
  if (!resolution) return story;
  return {
    ...story,
    entity_id: resolution.entity_id?.trim() || story.entity_id,
    name: resolution.name?.trim() || story.name,
  };
}

export async function loadCodeGraphInventory(
  client: EshuApiClient,
  repoId: string,
  repoName: string,
  signal?: AbortSignal,
  entityKind?: string,
): Promise<CodeGraphInventory> {
  const body = {
    inventory_kind: "entity",
    limit: 100,
    repo_id: repoId,
    ...(entityKind ? { entity_kind: entityKind } : {}),
  };
  const envelope =
    signal !== undefined
      ? await client.post<CodeStructureInventoryResponse>(
          "/api/v0/code/structure/inventory",
          body,
          { signal },
        )
      : await client.post<CodeStructureInventoryResponse>("/api/v0/code/structure/inventory", body);
  if (envelope.error) throw new EshuEnvelopeError(envelope.error);
  const truthLevel = envelope.truth?.level ?? "derived";
  const seenEntityIds = new Set<string>();
  const symbols = (envelope.data?.results ?? []).flatMap((record) => {
    const rowRepoId = clean(record.repo_id);
    if (rowRepoId && rowRepoId !== repoId) {
      throw new Error("structural inventory returned a cross-repository entity");
    }
    const entityId = clean(record.entity_id);
    const name = clean(record.entity_name) || clean(record.name) || entityId;
    if (!entityId || !name) return [];
    if (seenEntityIds.has(entityId)) {
      throw new Error("structural inventory returned a duplicate entity identity");
    }
    seenEntityIds.add(entityId);
    return [
      {
        classification: clean(record.entity_type) || "symbol",
        detail: clean(record.file_path) || "source path unavailable",
        endLine: finiteNumber(record.end_line),
        entity: repoName || repoId,
        entityId,
        filePath: clean(record.file_path) || undefined,
        id: entityId,
        language: clean(record.language) || undefined,
        repoId: rowRepoId || repoId,
        startLine: finiteNumber(record.start_line),
        title: name,
        truth: truthLevel,
        type: "Code symbol",
      },
    ];
  });
  return {
    nextOffset: typeof envelope.data?.next_offset === "number" ? envelope.data.next_offset : null,
    symbols,
    truncated: envelope.data?.truncated === true,
  };
}

export async function loadCodeGraphHubFunctions(
  client: EshuApiClient,
  repoId: string,
  signal?: AbortSignal,
): Promise<readonly CodeGraphHubFunction[]> {
  if (!repoId.trim()) return [];
  const body = { limit: 25, metric_type: "hub_functions", repo_id: repoId };
  const envelope =
    signal !== undefined
      ? await client.post<CallGraphMetricsResponse>("/api/v0/code/call-graph/metrics", body, {
          signal,
        })
      : await client.post<CallGraphMetricsResponse>("/api/v0/code/call-graph/metrics", body);
  if (envelope.error) throw new EshuEnvelopeError(envelope.error);
  const seen = new Set<string>();
  const hubs: CodeGraphHubFunction[] = [];
  for (const row of envelope.data?.functions ?? []) {
    const rowRepoId = clean(row.repo_id);
    if (rowRepoId && rowRepoId !== repoId) continue;
    const entityId = clean(row.function_id);
    const name = clean(row.function_name) || entityId;
    if (!entityId || !name || seen.has(entityId)) continue;
    const incomingCalls = finiteNumber(row.incoming_calls) ?? 0;
    const outgoingCalls = finiteNumber(row.outgoing_calls) ?? 0;
    const totalDegree = finiteNumber(row.total_degree) ?? incomingCalls + outgoingCalls;
    if (totalDegree <= 0) continue;
    seen.add(entityId);
    hubs.push({
      endLine: finiteNumber(row.end_line),
      entityId,
      filePath: clean(row.file_path) || undefined,
      incomingCalls,
      language: clean(row.language) || undefined,
      name,
      outgoingCalls,
      startLine: finiteNumber(row.start_line),
      totalDegree,
    });
  }
  return hubs;
}

export function hubFunctionToFinding(
  hub: CodeGraphHubFunction,
  repoId: string,
  repoName: string,
): FindingRow {
  const callLabel = hub.totalDegree === 1 ? "1 call" : `${hub.totalDegree} calls`;
  return {
    classification: `Function · ${callLabel}`,
    detail: hub.filePath || "source path unavailable",
    endLine: hub.endLine,
    entity: repoName || repoId,
    entityId: hub.entityId,
    filePath: hub.filePath,
    id: hub.entityId,
    language: hub.language,
    repoId,
    startLine: hub.startLine,
    title: hub.name,
    truth: "derived",
    type: "Code symbol",
  };
}

export function isCallableSymbolKind(classification: string | undefined): boolean {
  const normalized = (classification ?? "").trim().toLowerCase();
  return (
    normalized.startsWith("function") ||
    normalized.startsWith("method") ||
    normalized.startsWith("handler") ||
    normalized.startsWith("endpoint")
  );
}

function symbolKindRank(classification: string | undefined): number {
  if (isCallableSymbolKind(classification)) {
    return 0;
  }
  const normalized = (classification ?? "").trim().toLowerCase();
  if (
    normalized.startsWith("class") ||
    normalized.startsWith("struct") ||
    normalized.startsWith("interface") ||
    normalized.startsWith("trait") ||
    normalized.startsWith("module")
  ) {
    return 1;
  }
  if (
    normalized.startsWith("variable") ||
    normalized.startsWith("constant") ||
    normalized.startsWith("property") ||
    normalized.startsWith("import")
  ) {
    return 3;
  }
  return 2;
}

export function prioritizeCodeGraphSymbols(
  hubs: readonly CodeGraphHubFunction[],
  inventorySymbols: readonly FindingRow[],
  repoId: string,
  repoName: string,
): readonly FindingRow[] {
  const hubIds = new Set<string>();
  const prioritizedHubs = hubs.map((hub) => {
    hubIds.add(hub.entityId);
    return hubFunctionToFinding(hub, repoId, repoName);
  });
  const rest = inventorySymbols
    .filter((symbol) => !hubIds.has(symbol.entityId ?? symbol.id))
    .map((symbol, index) => ({ index, rank: symbolKindRank(symbol.classification), symbol }))
    .sort((a, b) => a.rank - b.rank || a.index - b.index)
    .map((entry) => entry.symbol);
  return [...prioritizedHubs, ...rest];
}

function clean(value: string | undefined): string {
  return value?.trim() ?? "";
}

function finiteNumber(value: number | undefined): number | undefined {
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}

function graphLoadKey(target: CodeGraphTarget): string {
  return JSON.stringify({
    direction: "both",
    entity_id: target.entityId,
    fallback_id: target.id,
    limit: 50,
    name: target.name,
    repo_id: target.repoId,
    relationship_types: CODE_RELATIONSHIP_TYPES,
  });
}
