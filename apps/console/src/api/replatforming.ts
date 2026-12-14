// api/replatforming.ts
// Console adapter for the Go replatforming read routes (#12820). Each loader
// posts one bounded, strictly-decoded body (Go ReadJSON disallows unknown
// fields) to one route, forwards the caller's AbortSignal, and throws the Go
// envelope error so the workbench can clear stale rows and offer Retry:
//   POST /api/v0/replatforming/rollups           (managementRequest)
//   POST /api/v0/replatforming/plans             (replatformingPlanRequest)
//   POST /api/v0/replatforming/ownership-packets (managementRequest)
import type { EshuApiClient, EshuApiRequestOptions } from "./client";
import { EshuEnvelopeError, type EshuEnvelope, type EshuTruth } from "./envelope";
import { normalizeOwnership, normalizePlan, normalizeRollups, str } from "./replatformingNormalize";
import type {
  ReplatformingOwnershipWire,
  ReplatformingPlanWire,
  ReplatformingRollupsWire,
} from "./replatformingWireTypes";

// Go managementDefaultLimit / managementMaxLimit (go/internal/query/iac/handler.go).
export const REPLATFORMING_DEFAULT_LIMIT = 100;
export const REPLATFORMING_MAX_LIMIT = 500;
// Console-side offset ceiling; Go clamps a negative offset to 0 and sets no cap.
export const REPLATFORMING_MAX_OFFSET = 100000;

export const REPLATFORMING_PATHS = {
  ownership: "/api/v0/replatforming/ownership-packets",
  plan: "/api/v0/replatforming/plans",
  rollups: "/api/v0/replatforming/rollups",
} as const;

export type ReplatformingScopeKind =
  | "account"
  | "region"
  | "service"
  | "workload"
  | "repository"
  | "environment"
  | "resource";

export interface ReplatformingInput {
  readonly accountId?: string;
  readonly arn?: string;
  readonly environment?: string;
  readonly findingKinds?: readonly string[];
  readonly limit?: number;
  readonly offset?: number;
  readonly region?: string;
  readonly repoId?: string;
  readonly resourceId?: string;
  readonly scopeId?: string;
  readonly scopeKind?: ReplatformingScopeKind;
  readonly serviceName?: string;
  readonly workloadId?: string;
}

export interface ReplatformingReadiness {
  readonly importReady: number;
  readonly needsReview: number;
  readonly refused: number;
}

export interface ReplatformingRollups {
  readonly dimensions: {
    readonly account: readonly ReplatformingRollupBucket[];
    readonly environment: readonly ReplatformingRollupBucket[];
    readonly service: readonly ReplatformingRollupBucket[];
  };
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly readinessTotals: ReplatformingReadiness;
  readonly rollupFindingsCount: number;
  readonly sourceStateTotals: Record<string, number>;
  readonly story: string;
  readonly totalFindingsCount: number;
  readonly truncated: boolean;
}

export interface ReplatformingRollupBucket {
  readonly key: string;
  readonly readiness: ReplatformingReadiness;
  readonly sourceStateCounts: Record<string, number>;
  readonly total: number;
}

export interface ReplatformingPlan {
  readonly blastRadiusSummaries: readonly ReplatformingBlastRadiusSummary[];
  readonly items: readonly ReplatformingPlanItem[];
  readonly itemsCount: number;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly nonGoals: readonly string[];
  readonly offset: number;
  readonly readyImportCount: number;
  readonly refusedImportCount: number;
  readonly story: string;
  readonly totalFindingsCount: number;
  readonly truncated: boolean;
  readonly waveSummaries: readonly ReplatformingWaveSummary[];
}

export interface ReplatformingPlanItem {
  readonly blastRadiusGroup: string;
  readonly importCandidate: ReplatformingImportCandidate;
  readonly itemId: string;
  readonly ownerCandidates: readonly ReplatformingOwnerCandidate[];
  readonly provider: string;
  readonly resourceType: string;
  readonly safetyGate: ReplatformingSafetyGate;
  readonly sourceState: string;
  readonly stableId: string;
  readonly waveId: string;
}

export interface ReplatformingImportCandidate {
  readonly refusalReasons: readonly string[];
  readonly status: string;
}

export interface ReplatformingOwnerCandidate {
  readonly ambiguityReasons: readonly string[];
  readonly confidence: string;
  readonly kind: string;
  readonly value: string;
}

export interface ReplatformingSafetyGate {
  readonly outcome: string;
  readonly refusedActions: readonly string[];
  readonly reviewRequired: boolean;
}

export interface ReplatformingWaveSummary {
  readonly itemCount: number;
  readonly order: number;
  readonly waveId: string;
}

export interface ReplatformingBlastRadiusSummary {
  readonly groupId: string;
  readonly itemCount: number;
  readonly severity: string;
}

export interface ReplatformingOwnership {
  readonly ambiguousCount: number;
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly packets: readonly ReplatformingOwnershipPacket[];
  readonly packetsCount: number;
  readonly rejectedCount: number;
  readonly story: string;
  readonly totalFindingsCount: number;
  readonly truncated: boolean;
  readonly unattributedCount: number;
}

export interface ReplatformingOwnershipPacket {
  readonly freshnessState: string;
  readonly itemId: string;
  readonly missingEvidence: readonly string[];
  readonly ownerCandidates: readonly ReplatformingOwnerCandidate[];
  readonly provider: string;
  readonly safetyGate: ReplatformingSafetyGate;
  readonly sourceState: string;
  readonly stableId: string;
}

/** One loaded section page plus the truth envelope Go returned with it. */
export interface ReplatformingSectionPage<TData> {
  readonly data: TData;
  readonly truth: EshuTruth | null;
}

/**
 * Returns the reason a request would be refused by Go's
 * normalizeIaCManagementRequest anchor rule, or null when it is anchored.
 */
export function replatformingAnchorReason(input: ReplatformingInput): string | null {
  const scopeId = str(input.scopeId);
  const accountId = str(input.accountId);
  if (scopeId !== "" || accountId !== "") return null;
  if (str(input.region) !== "") return "region requires account_id or scope_id";
  return "scope_id or account_id is required";
}

export function loadReplatformingRollups(
  client: EshuApiClient,
  input: ReplatformingInput,
  options: EshuApiRequestOptions = {},
): Promise<ReplatformingSectionPage<ReplatformingRollups>> {
  return loadSection(
    input,
    (normalized) =>
      client.post<ReplatformingRollupsWire>(REPLATFORMING_PATHS.rollups, baseBody(normalized), {
        signal: options.signal,
      }),
    normalizeRollups,
  );
}

export function loadReplatformingPlan(
  client: EshuApiClient,
  input: ReplatformingInput,
  options: EshuApiRequestOptions = {},
): Promise<ReplatformingSectionPage<ReplatformingPlan>> {
  return loadSection(
    input,
    (normalized) =>
      client.post<ReplatformingPlanWire>(REPLATFORMING_PATHS.plan, planBody(normalized), {
        signal: options.signal,
      }),
    normalizePlan,
  );
}

export function loadReplatformingOwnership(
  client: EshuApiClient,
  input: ReplatformingInput,
  options: EshuApiRequestOptions = {},
): Promise<ReplatformingSectionPage<ReplatformingOwnership>> {
  return loadSection(
    input,
    (normalized) =>
      client.post<ReplatformingOwnershipWire>(REPLATFORMING_PATHS.ownership, baseBody(normalized), {
        signal: options.signal,
      }),
    normalizeOwnership,
  );
}

async function loadSection<TWire, TData>(
  rawInput: ReplatformingInput,
  load: (input: Required<ReplatformingInput>) => Promise<EshuEnvelope<TWire>>,
  normalize: (wire: TWire) => TData,
): Promise<ReplatformingSectionPage<TData>> {
  const anchorReason = replatformingAnchorReason(rawInput);
  if (anchorReason !== null) throw new Error(anchorReason);
  const envelope = await load(normalizeInput(rawInput));
  if (envelope.error !== null) throw new EshuEnvelopeError(envelope.error);
  if (envelope.data === null) throw new Error("Eshu envelope success response is missing data");
  return { data: normalize(envelope.data), truth: envelope.truth };
}

// baseBody carries exactly Go's managementRequest keys; rollups and ownership
// decode strictly, so a plan-only key here would answer HTTP 400.
function baseBody(input: Required<ReplatformingInput>): Record<string, unknown> {
  const body: Record<string, unknown> = {};
  add(body, "scope_id", input.scopeId);
  add(body, "account_id", input.accountId);
  add(body, "region", input.region);
  add(body, "arn", input.arn);
  add(body, "resource_id", input.resourceId);
  if (input.findingKinds.length > 0) body.finding_kinds = input.findingKinds;
  body.limit = input.limit;
  body.offset = input.offset;
  return body;
}

function planBody(input: Required<ReplatformingInput>): Record<string, unknown> {
  const body = baseBody(input);
  body.scope_kind = input.scopeKind;
  add(body, "service_name", input.serviceName);
  add(body, "workload_id", input.workloadId);
  add(body, "repo_id", input.repoId);
  add(body, "environment", input.environment);
  return body;
}

function add(body: Record<string, unknown>, key: string, value: string): void {
  if (value.length > 0) body[key] = value;
}

function normalizeInput(input: ReplatformingInput): Required<ReplatformingInput> {
  return {
    accountId: str(input.accountId),
    arn: str(input.arn),
    environment: str(input.environment),
    findingKinds: (input.findingKinds ?? [])
      .map((value) => str(value))
      .filter((value) => value.length > 0),
    limit: clampInt(input.limit, REPLATFORMING_DEFAULT_LIMIT, 1, REPLATFORMING_MAX_LIMIT),
    offset: clampInt(input.offset, 0, 0, REPLATFORMING_MAX_OFFSET),
    region: str(input.region),
    repoId: str(input.repoId),
    resourceId: str(input.resourceId),
    scopeId: str(input.scopeId),
    scopeKind: input.scopeKind ?? "account",
    serviceName: str(input.serviceName),
    workloadId: str(input.workloadId),
  };
}

function clampInt(value: number | undefined, fallback: number, min: number, max: number): number {
  if (value === undefined || !Number.isFinite(value)) return fallback;
  return Math.max(min, Math.min(max, Math.trunc(value)));
}
