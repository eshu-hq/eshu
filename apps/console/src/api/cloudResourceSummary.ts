// api/cloudResourceSummary.ts
// Grouped fleet counts from GET /api/v0/cloud/resources/summary (#12705). The
// summary runs against the same tenant-grant-enforced owner ledger as the list
// endpoint and accepts the same filters, so the Cloud page can show real fleet
// totals for the active scope instead of page-1-only counts. Wire fields mirror
// writeCloudResourceSummaryResponse in go/internal/query/cloud_resources_metrics.go.

import type { EshuApiClient } from "./client";
import { appendCloudResourceFilters } from "./cloudResources";
import type { CloudResourceFilter, CloudResourcePageTruth } from "./cloudResources";
import { EshuEnvelopeError } from "./envelope";

// CloudResourceSummaryGroupBy is the closed set the server accepts for group_by.
export type CloudResourceSummaryGroupBy =
  | "resource_type"
  | "provider"
  | "account_id"
  | "region"
  | "management_origin";

export interface CloudResourceSummaryQuery extends CloudResourceFilter {
  readonly groupBy: CloudResourceSummaryGroupBy;
  readonly limit?: number;
}

// CloudResourceSummaryGroup is one grouped count bucket. The server buckets
// empty values under the key "unknown".
export interface CloudResourceSummaryGroup {
  readonly key: string;
  readonly count: number;
}

// CloudResourceSummary holds the grouped counts. total is the full scope
// count; when truncated is true only the top `limit` groups are listed, so
// groups.length is a lower bound on the number of distinct keys.
export interface CloudResourceSummary {
  readonly groupBy: CloudResourceSummaryGroupBy;
  readonly total: number;
  readonly groups: readonly CloudResourceSummaryGroup[];
  readonly count: number;
  readonly limit: number;
  readonly truncated: boolean;
  readonly scope: Readonly<Record<string, string>>;
  readonly truth: CloudResourcePageTruth;
}

interface SummaryResponse {
  readonly group_by?: string;
  readonly total?: number;
  readonly groups?: readonly { readonly key?: unknown; readonly count?: unknown }[];
  readonly count?: number;
  readonly limit?: number;
  readonly truncated?: boolean;
  readonly scope?: Readonly<Record<string, unknown>>;
}

const GROUP_BY_VALUES: readonly CloudResourceSummaryGroupBy[] = [
  "resource_type",
  "provider",
  "account_id",
  "region",
  "management_origin",
];

function scopeRecord(value: unknown): Readonly<Record<string, string>> {
  if (typeof value !== "object" || value === null) return {};
  const out: Record<string, string> = {};
  for (const [key, raw] of Object.entries(value)) {
    if (typeof raw === "string" && raw !== "") out[key] = raw;
  }
  return out;
}

function buildPath(query: CloudResourceSummaryQuery): string {
  const params = new URLSearchParams();
  params.set("group_by", query.groupBy);
  appendCloudResourceFilters(params, query);
  if (typeof query.limit === "number") params.set("limit", String(query.limit));
  return `/api/v0/cloud/resources/summary?${params.toString()}`;
}

// loadCloudResourceSummary fetches one grouped summary for the filter scope.
// It throws on an envelope error or transport failure so callers can show an
// honest "summary unavailable" note rather than invented totals.
export async function loadCloudResourceSummary(
  client: EshuApiClient,
  query: CloudResourceSummaryQuery,
): Promise<CloudResourceSummary> {
  const env = await client.get<SummaryResponse>(buildPath(query));
  if (env.error) throw new EshuEnvelopeError(env.error);
  const data = env.data ?? {};
  const groups = (data.groups ?? [])
    .map((group) => ({
      key: typeof group.key === "string" && group.key !== "" ? group.key : "unknown",
      count: typeof group.count === "number" && group.count >= 0 ? group.count : 0,
    }))
    .filter((group) => group.count > 0);
  const groupBy = GROUP_BY_VALUES.find((value) => value === data.group_by) ?? query.groupBy;
  return {
    groupBy,
    total:
      typeof data.total === "number"
        ? data.total
        : groups.reduce((sum, group) => sum + group.count, 0),
    groups,
    count: typeof data.count === "number" ? data.count : groups.length,
    limit: typeof data.limit === "number" ? data.limit : (query.limit ?? groups.length),
    truncated: data.truncated === true,
    scope: scopeRecord(data.scope),
    truth: {
      level: env.truth?.level ?? "exact",
      freshness: env.truth?.freshness.state ?? "fresh",
      profile: env.truth?.profile ?? "unknown",
    },
  };
}
