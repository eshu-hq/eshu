// pages/impact/impactQueryState.ts
// URL contract for the /impact workbench (#12722). The URL owns three
// independent pieces of state: the impact query (kind, target, repoId,
// environment, depth, limit), the deployable-unit packet query (scope_id,
// generation_id, repository_id with the legacy repo_id alias), and the evidence
// tab. Each submit rewrites only its own keys, so one form can never wipe the
// other's deep link.
import type { ImpactReviewInput, ImpactTargetKind } from "../../api/impactReviewTypes";

export const IMPACT_DEPTH = { defaultValue: 4, max: 8, min: 1 } as const;
export const IMPACT_LIMIT = { defaultValue: 25, max: 100, min: 1 } as const;

export const IMPACT_TARGET_KINDS: readonly {
  readonly label: string;
  readonly value: ImpactTargetKind;
}[] = [
  { label: "Service", value: "service" },
  { label: "Workload", value: "workload" },
  { label: "Repository", value: "repository" },
  { label: "Cloud resource", value: "resource" },
  { label: "Terraform module", value: "terraform_module" },
  { label: "Code topic", value: "code_topic" },
  { label: "SQL table", value: "sql_table" },
  { label: "Crossplane XRD", value: "crossplane_xrd" },
];

export type ImpactTab = "affected" | "deployment" | "packet";

export const IMPACT_TABS: readonly { readonly id: ImpactTab; readonly label: string }[] = [
  { id: "affected", label: "Affected entities" },
  { id: "deployment", label: "Deployment chain" },
  { id: "packet", label: "Deployable-unit packet" },
];

export interface ImpactQuery {
  readonly depth: number;
  readonly environment: string;
  readonly kind: ImpactTargetKind;
  readonly limit: number;
  readonly repoId: string;
  readonly target: string;
}

export interface PacketQuery {
  readonly generationId: string;
  readonly repositoryId: string;
  readonly scopeId: string;
}

export interface ImpactQueryDefaults {
  readonly environment: string;
  readonly kind: ImpactTargetKind | null;
  readonly target: string;
}

const IMPACT_KEYS = ["kind", "target", "repoId", "environment", "depth", "limit"] as const;
const PACKET_KEYS = ["scope_id", "generation_id", "repository_id", "repo_id"] as const;

/** Reads the impact query, applying demo/live defaults only for absent keys. */
export function impactQueryFromSearch(
  params: URLSearchParams,
  defaults: ImpactQueryDefaults,
): ImpactQuery {
  const kind = params.get("kind");
  return {
    depth: clampParam(params.get("depth"), IMPACT_DEPTH),
    environment: params.get("environment") ?? defaults.environment,
    kind: kind === null && defaults.kind !== null ? defaults.kind : parseTargetKind(kind),
    limit: clampParam(params.get("limit"), IMPACT_LIMIT),
    repoId: params.get("repoId") ?? "",
    target: params.get("target") ?? defaults.target,
  };
}

/** Review input for a query, or null when there is no target to review. */
export function impactReviewInput(query: ImpactQuery): ImpactReviewInput | null {
  const target = query.target.trim();
  if (target.length === 0) return null;
  return {
    environment: query.environment,
    limit: query.limit,
    maxDepth: query.depth,
    repoId: query.repoId,
    target,
    targetKind: query.kind,
  };
}

/** Stable identity of the review-affecting query keys (not tab or packet). */
export function impactQueryKey(query: ImpactQuery): string {
  return JSON.stringify([
    query.kind,
    query.target,
    query.repoId,
    query.environment,
    query.depth,
    query.limit,
  ]);
}

/** Rewrites only the impact keys; packet params and the tab are preserved. */
export function impactSearchWithQuery(
  current: URLSearchParams,
  query: ImpactQuery,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of IMPACT_KEYS) next.delete(key);
  next.set("kind", query.kind);
  next.set("target", query.target.trim());
  setIfPresent(next, "repoId", query.repoId);
  setIfPresent(next, "environment", query.environment);
  if (query.depth !== IMPACT_DEPTH.defaultValue) next.set("depth", String(query.depth));
  if (query.limit !== IMPACT_LIMIT.defaultValue) next.set("limit", String(query.limit));
  return next;
}

export function packetQueryFromSearch(params: URLSearchParams): PacketQuery {
  return {
    generationId: params.get("generation_id") ?? "",
    repositoryId: params.get("repository_id") ?? params.get("repo_id") ?? "",
    scopeId: params.get("scope_id") ?? "",
  };
}

export function packetQueryKey(query: PacketQuery): string {
  return JSON.stringify([query.scopeId, query.generationId, query.repositoryId]);
}

/** Rewrites only the packet keys; impact params and the tab are preserved. */
export function impactSearchWithPacket(
  current: URLSearchParams,
  query: PacketQuery,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of PACKET_KEYS) next.delete(key);
  setIfPresent(next, "scope_id", query.scopeId);
  setIfPresent(next, "generation_id", query.generationId);
  setIfPresent(next, "repository_id", query.repositoryId);
  return next;
}

/** Explicit ?tab= wins; a packet deep link without one opens the packet tab. */
export function activeImpactTab(params: URLSearchParams): ImpactTab {
  const raw = params.get("tab");
  const explicit = IMPACT_TABS.find((tab) => tab.id === raw);
  if (explicit !== undefined) return explicit.id;
  const packet = packetQueryFromSearch(params);
  return packet.scopeId.trim().length > 0 && packet.generationId.trim().length > 0
    ? "packet"
    : "affected";
}

export function impactSearchWithTab(current: URLSearchParams, tab: ImpactTab): URLSearchParams {
  const next = new URLSearchParams(current);
  next.set("tab", tab);
  return next;
}

export function parseTargetKind(raw: string | null): ImpactTargetKind {
  const match = IMPACT_TARGET_KINDS.find((kind) => kind.value === raw);
  return match?.value ?? "service";
}

/** Clamps an integer URL/form value into its bounds; junk falls back to default. */
export function clampParam(
  raw: string | null,
  bounds: { readonly defaultValue: number; readonly max: number; readonly min: number },
): number {
  if (raw === null || raw.trim().length === 0) return bounds.defaultValue;
  const parsed = Number(raw);
  if (!Number.isFinite(parsed)) return bounds.defaultValue;
  return Math.max(bounds.min, Math.min(bounds.max, Math.trunc(parsed)));
}

function setIfPresent(params: URLSearchParams, key: string, value: string): void {
  const trimmed = value.trim();
  if (trimmed.length > 0) params.set(key, trimmed);
}
