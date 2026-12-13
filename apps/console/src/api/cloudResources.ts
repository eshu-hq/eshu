// api/cloudResources.ts
// Cloud inventory loader. Browses cloud-provider resources from the bounded,
// keyset-paged GET /api/v0/cloud/resources endpoint (see #1643, #12705). The
// graph holds ~17k CloudResource nodes, so this never loads the whole set: each
// call returns one bounded page plus a next_cursor the page component pages
// through. Field names mirror the real API wire contract (see
// go/internal/query/cloud_resources.go and cloud_resources_params.go); nothing
// here fabricates values.

import type { EshuApiClient } from "./client";
import type { TruthLevel, FreshnessState } from "./envelope";
import { EshuEnvelopeError } from "./envelope";

// CloudResourceRow is one cloud-provider resource projected from a CloudResource
// graph node, plus the bounded Postgres enrichment (IaC ownership and
// allowlisted attributes). Optional fields are empty strings when the server
// omits them; attributes is empty when the resource has no allowlisted keys.
export interface CloudResourceRow {
  readonly id: string;
  readonly resourceType: string;
  readonly name: string;
  readonly provider: string;
  readonly region: string;
  readonly accountId: string;
  readonly arn: string;
  readonly serviceName: string;
  readonly serviceKind: string;
  readonly state: string;
  readonly managementOrigin: string;
  readonly owningRepoId: string;
  readonly terraformStateAddress: string;
  readonly attributes: Readonly<Record<string, string>>;
}

// CloudResourceCursor is the keyset continuation anchor returned by the API. Both
// halves must be passed back together to resume the next page deterministically.
export interface CloudResourceCursor {
  readonly afterResourceType: string;
  readonly afterId: string;
}

// CloudManagementOrigin is the closed set the server accepts for
// management_origin; any other value is rejected with HTTP 400.
export type CloudManagementOrigin = "declared" | "applied" | "observed";

export const CLOUD_MANAGEMENT_ORIGINS: readonly CloudManagementOrigin[] = [
  "declared",
  "applied",
  "observed",
];

// CLOUD_RESOURCE_QUERY_MIN_LENGTH mirrors cloudResourceQueryMinLength: the
// server rejects a non-empty q shorter than three characters (runes).
export const CLOUD_RESOURCE_QUERY_MIN_LENGTH = 3;

// CloudResourceFilter holds the server-side filters shared by the list and
// summary endpoints. Empty values are omitted so the server applies no filter.
export interface CloudResourceFilter {
  readonly provider?: string;
  readonly resourceType?: string;
  readonly region?: string;
  readonly accountId?: string;
  readonly serviceKind?: string;
  readonly state?: string;
  readonly managementOrigin?: CloudManagementOrigin;
  readonly owningRepoId?: string;
  readonly q?: string;
}

// CloudResourceQuery adds page controls to the shared filters.
export interface CloudResourceQuery extends CloudResourceFilter {
  readonly limit: number;
  readonly cursor?: CloudResourceCursor;
}

// CloudResourcePageTruth carries the truth-envelope signals the page renders as
// chips, normalized to the fields the console UI consumes.
export interface CloudResourcePageTruth {
  readonly level: TruthLevel;
  readonly freshness: FreshnessState;
  readonly profile: string;
}

// CloudResourcePage is one bounded page of cloud resources plus the pagination
// and truth metadata needed to fetch the next page and render freshness.
export interface CloudResourcePage {
  readonly rows: readonly CloudResourceRow[];
  readonly count: number;
  readonly limit: number;
  readonly truncated: boolean;
  readonly nextCursor: CloudResourceCursor | null;
  readonly truth: CloudResourcePageTruth;
}

// ---- wire shapes (see go/internal/query/cloud_resources.go) ----
interface CloudResourceRecord {
  readonly id?: string;
  readonly resource_type?: string;
  readonly name?: string;
  readonly provider?: string;
  readonly region?: string;
  readonly account_id?: string;
  readonly arn?: string;
  readonly service_name?: string;
  readonly service_kind?: string;
  readonly state?: string;
  readonly management_origin?: string;
  readonly owning_repo_id?: string;
  readonly terraform_state_address?: string;
  readonly attributes?: unknown;
}
interface CloudResourceListResponse {
  readonly resources?: readonly CloudResourceRecord[];
  readonly count?: number;
  readonly limit?: number;
  readonly truncated?: boolean;
  readonly next_cursor?: { readonly after_resource_type?: string; readonly after_id?: string };
}

// Attribute bounds: the server already allowlists keys, but the console still
// caps what it renders so one odd payload cannot flood the inspector.
const MAX_ATTRIBUTES = 50;
const MAX_ATTRIBUTE_VALUE_LENGTH = 240;

function str(value: unknown): string {
  return typeof value === "string" ? value : "";
}

// runeLength counts code points the way the server's utf8.RuneCountInString
// does, so a two-emoji query is not mistaken for a valid three-unit one.
export function runeLength(value: string): number {
  return Array.from(value).length;
}

// isSendableCloudQuery reports whether q may be sent to the server: empty
// means "no search"; 1-2 characters would be rejected with HTTP 400.
export function isSendableCloudQuery(q: string | undefined): q is string {
  const trimmed = q?.trim() ?? "";
  return runeLength(trimmed) >= CLOUD_RESOURCE_QUERY_MIN_LENGTH;
}

function attributeValue(raw: unknown): string | null {
  if (raw === null || raw === undefined) return null;
  let text: string;
  if (typeof raw === "string") text = raw;
  else if (typeof raw === "number" || typeof raw === "boolean") text = String(raw);
  else {
    try {
      text = JSON.stringify(raw) ?? "";
    } catch {
      return null;
    }
  }
  if (text === "") return null;
  return text.length > MAX_ATTRIBUTE_VALUE_LENGTH
    ? `${text.slice(0, MAX_ATTRIBUTE_VALUE_LENGTH - 1)}…`
    : text;
}

// boundedAttributes renders the allowlisted attribute map as printable,
// length-capped strings, sorted by key for a stable inspector table.
export function boundedAttributes(value: unknown): Readonly<Record<string, string>> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return {};
  const out: Record<string, string> = {};
  const keys = Object.keys(value as Record<string, unknown>)
    .filter((key) => key.trim() !== "")
    .sort();
  for (const key of keys) {
    if (Object.keys(out).length >= MAX_ATTRIBUTES) break;
    const text = attributeValue((value as Record<string, unknown>)[key]);
    if (text !== null) out[key] = text;
  }
  return out;
}

// appendCloudResourceFilters writes the shared filter params. It is used by
// both the list and summary loaders so they always describe the same scope.
export function appendCloudResourceFilters(
  params: URLSearchParams,
  filter: CloudResourceFilter,
): void {
  const set = (key: string, value: string | undefined): void => {
    const trimmed = value?.trim() ?? "";
    if (trimmed !== "") params.set(key, trimmed);
  };
  set("provider", filter.provider);
  set("resource_type", filter.resourceType);
  set("region", filter.region);
  set("account_id", filter.accountId);
  set("service_kind", filter.serviceKind);
  set("state", filter.state);
  if (filter.managementOrigin && CLOUD_MANAGEMENT_ORIGINS.includes(filter.managementOrigin)) {
    params.set("management_origin", filter.managementOrigin);
  }
  set("owning_repo_id", filter.owningRepoId);
  if (isSendableCloudQuery(filter.q)) params.set("q", filter.q.trim());
}

function buildPath(query: CloudResourceQuery): string {
  const params = new URLSearchParams();
  params.set("limit", String(query.limit));
  appendCloudResourceFilters(params, query);
  // Keyset pagination only: both cursor keys must be present together whenever
  // a cursor has a non-empty after_id (after_resource_type may be empty when
  // paging past resources without a resource_type).
  if (query.cursor && query.cursor.afterId) {
    params.set("after_resource_type", query.cursor.afterResourceType);
    params.set("after_id", query.cursor.afterId);
  }
  return `/api/v0/cloud/resources?${params.toString()}`;
}

function rowFromRecord(record: CloudResourceRecord): CloudResourceRow {
  return {
    id: str(record.id),
    resourceType: str(record.resource_type),
    name: str(record.name),
    provider: str(record.provider),
    region: str(record.region),
    accountId: str(record.account_id),
    arn: str(record.arn),
    serviceName: str(record.service_name),
    serviceKind: str(record.service_kind),
    state: str(record.state),
    managementOrigin: str(record.management_origin),
    owningRepoId: str(record.owning_repo_id),
    terraformStateAddress: str(record.terraform_state_address),
    attributes: boundedAttributes(record.attributes),
  };
}

// cloudResourceCursorKey is a stable string for a cursor (empty for page 1),
// suitable as a hook dependency.
export function cloudResourceCursorKey(cursor: CloudResourceCursor | null | undefined): string {
  return cursor ? `${cursor.afterResourceType}\u0000${cursor.afterId}` : "";
}

// loadCloudResources fetches one bounded page of cloud resources. It forwards the
// optional filters and keyset cursor, maps the enveloped response into typed
// rows, and captures truth/freshness. It does not swallow failures: a missing or
// erroring endpoint throws so the page can show an explicit error state instead
// of a fabricated empty list.
export async function loadCloudResources(
  client: EshuApiClient,
  query: CloudResourceQuery,
): Promise<CloudResourcePage> {
  const env = await client.get<CloudResourceListResponse>(buildPath(query));
  if (env.error) throw new EshuEnvelopeError(env.error);
  const data = env.data ?? {};
  const rows = (data.resources ?? []).map(rowFromRecord).filter((row) => row.id !== "");
  const next = data.next_cursor;
  const nextCursor: CloudResourceCursor | null =
    data.truncated && next && str(next.after_id) !== ""
      ? { afterResourceType: str(next.after_resource_type), afterId: str(next.after_id) }
      : null;
  return {
    rows,
    count: typeof data.count === "number" ? data.count : rows.length,
    limit: typeof data.limit === "number" ? data.limit : query.limit,
    truncated: data.truncated === true,
    nextCursor,
    truth: {
      level: env.truth?.level ?? "exact",
      freshness: env.truth?.freshness.state ?? "fresh",
      profile: env.truth?.profile ?? "unknown",
    },
  };
}
