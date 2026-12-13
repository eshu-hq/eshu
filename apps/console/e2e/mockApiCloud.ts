// mockApiCloud.ts — Playwright mock handlers for the Cloud workbench: the
// keyset-paged cloud resource list, its grouped summary, and the canonical
// inventory readback. Bodies use the real wire fields (see
// go/internal/query/cloud_resources.go and cloud_resources_metrics.go) so the
// console loaders map them exactly as they map a live response, and they honor
// the same filters the server applies.
//
// cloudMockBody is pure (path + params -> envelope or null) so the shapes are
// unit-tested; handleCloudRoute fulfils a Playwright route.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";

interface MockCloudResource {
  readonly id: string;
  readonly resource_type: string;
  readonly name: string;
  readonly provider: string;
  readonly region: string;
  readonly account_id: string;
  readonly arn: string;
  readonly service_name: string;
  readonly service_kind: string;
  readonly state: string;
  readonly management_origin: string;
  readonly owning_repo_id?: string;
  readonly terraform_state_address?: string;
  readonly attributes?: Readonly<Record<string, unknown>>;
}

function resource(
  slug: string,
  resourceType: string,
  name: string,
  serviceKind: string,
  origin: string,
  region = "us-east-1",
  owner = "",
): MockCloudResource {
  return {
    id: `cloud:aws:demo-account:${region}:${slug}`,
    resource_type: resourceType,
    name,
    provider: "aws",
    region,
    account_id: "demo-account",
    arn: `arn:aws:${serviceKind}:${region}:123456789012:${slug}`,
    service_name: serviceKind,
    service_kind: serviceKind,
    state: "active",
    management_origin: origin,
    ...(owner !== ""
      ? {
          owning_repo_id: `repository:${owner}`,
          terraform_state_address: `module.${owner.replace(/-/g, "_")}.${resourceType}.${slug.replace(/-/g, "_")}`,
        }
      : {}),
    attributes: { tier: "demo" },
  };
}

// Sorted by (resource_type, id), matching the server's keyset ORDER BY.
export const MOCK_CLOUD_RESOURCES: readonly MockCloudResource[] = [
  resource("checkout-task", "aws_iam_role", "checkout-task", "iam", "observed"),
  resource(
    "payments-runtime",
    "aws_iam_role",
    "payments-runtime",
    "iam",
    "declared",
    "us-east-1",
    "payments-api",
  ),
  resource(
    "frontend",
    "aws_lb",
    "frontend",
    "elasticloadbalancing",
    "applied",
    "us-east-1",
    "checkout-service",
  ),
  resource(
    "checkout-assets",
    "aws_s3_bucket",
    "checkout-assets",
    "s3",
    "declared",
    "us-east-1",
    "checkout-service",
  ),
  resource(
    "ledger-archive",
    "aws_s3_bucket",
    "ledger-archive",
    "s3",
    "declared",
    "us-west-2",
    "ledger-service",
  ),
].sort((a, b) =>
  a.resource_type === b.resource_type
    ? a.id.localeCompare(b.id)
    : a.resource_type.localeCompare(b.resource_type),
);

const FILTER_FIELDS: ReadonlyArray<readonly [string, keyof MockCloudResource]> = [
  ["provider", "provider"],
  ["resource_type", "resource_type"],
  ["region", "region"],
  ["account_id", "account_id"],
  ["service_kind", "service_kind"],
  ["state", "state"],
  ["management_origin", "management_origin"],
  ["owning_repo_id", "owning_repo_id"],
];

// filterCloudMock applies the server's exact-match filters and its q search
// over the fields CloudResourceOwnerSearchTextSQL concatenates.
export function filterCloudMock(params: URLSearchParams): readonly MockCloudResource[] {
  const q = (params.get("q") ?? "").trim().toLowerCase();
  return MOCK_CLOUD_RESOURCES.filter((row) => {
    for (const [param, field] of FILTER_FIELDS) {
      const want = (params.get(param) ?? "").trim();
      if (want !== "" && String(row[field] ?? "") !== want) return false;
    }
    if (q === "") return true;
    return [
      row.name,
      row.id,
      row.arn,
      row.resource_type,
      row.service_name,
      row.service_kind,
      row.region,
      row.account_id,
      row.state,
    ]
      .join(" ")
      .toLowerCase()
      .includes(q);
  });
}

function badRequest(message: string) {
  return envelope(null, "platform_impact.cloud_resource_list", { code: "bad_request", message });
}

function validate(params: URLSearchParams): string | null {
  const q = (params.get("q") ?? "").trim();
  if (q !== "" && Array.from(q).length < 3) return "q must be at least 3 characters";
  const origin = (params.get("management_origin") ?? "").trim();
  if (origin !== "" && !["declared", "applied", "observed"].includes(origin))
    return "management_origin must be one of: declared, applied, observed";
  return null;
}

function scopeOf(params: URLSearchParams): Record<string, string> {
  const scope: Record<string, string> = {};
  for (const [param] of FILTER_FIELDS) {
    const value = (params.get(param) ?? "").trim();
    if (value !== "") scope[param] = value;
  }
  return scope;
}

function cloudResourceList(params: URLSearchParams) {
  const limit = Number(params.get("limit") ?? "50") || 50;
  const afterType = params.get("after_resource_type");
  const afterId = params.get("after_id");
  const rows = filterCloudMock(params).filter(
    (row) =>
      afterType === null ||
      afterId === null ||
      row.resource_type > afterType ||
      (row.resource_type === afterType && row.id > afterId),
  );
  const page = rows.slice(0, limit);
  const truncated = rows.length > limit;
  const last = page[page.length - 1];
  return {
    resources: page,
    count: page.length,
    limit,
    truncated,
    scope: scopeOf(params),
    ...(truncated && last
      ? { next_cursor: { after_resource_type: last.resource_type, after_id: last.id } }
      : {}),
  };
}

const GROUP_FIELDS: Readonly<Record<string, keyof MockCloudResource>> = {
  resource_type: "resource_type",
  provider: "provider",
  account_id: "account_id",
  region: "region",
  management_origin: "management_origin",
};

function cloudResourceSummary(params: URLSearchParams) {
  const groupBy = (params.get("group_by") ?? "resource_type").trim() || "resource_type";
  if (!Object.hasOwn(GROUP_FIELDS, groupBy)) return null;
  const field = GROUP_FIELDS[groupBy];
  const limit = Number(params.get("limit") ?? "100") || 100;
  const rows = filterCloudMock(params);
  const counts = new Map<string, number>();
  for (const row of rows) {
    const key = String(row[field] ?? "").trim() || "unknown";
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  const all = [...counts.entries()]
    .map(([key, count]) => ({ key, count }))
    .sort((a, b) => b.count - a.count || a.key.localeCompare(b.key));
  const groups = all.slice(0, limit);
  return {
    group_by: groupBy,
    total: rows.length,
    groups,
    count: groups.length,
    limit,
    truncated: all.length > limit,
    scope: scopeOf(params),
  };
}

function cloudInventory(params: URLSearchParams) {
  const limit = Number(params.get("limit") ?? "50") || 50;
  const offset = Number(params.get("cursor") ?? "0") || 0;
  const rows = MOCK_CLOUD_RESOURCES.filter((row) => {
    const provider = (params.get("provider") ?? "").trim();
    const account = (params.get("account_id") ?? "").trim();
    const origin = (params.get("management_origin") ?? "").trim();
    return (
      (provider === "" || row.provider === provider) &&
      (account === "" || row.account_id === account) &&
      (origin === "" || row.management_origin === origin)
    );
  }).map((row) => ({
    cloud_resource_uid: row.id,
    provider: row.provider,
    resource_type: row.resource_type,
    management_origin: row.management_origin,
    scope_id: `aws:${row.account_id}`,
    generation_id: "generation:e2e-mock",
    source_state: row.management_origin === "observed" ? "observed_only" : "exact",
    evidence: {
      declared: row.management_origin === "declared",
      applied: row.management_origin !== "observed",
      observed: true,
    },
  }));
  const page = rows.slice(offset, offset + limit);
  const truncated = offset + limit < rows.length;
  return {
    resources: page,
    count: page.length,
    limit,
    truncated,
    ...(truncated ? { next_cursor: String(offset + limit) } : {}),
  };
}

// cloudMockBody returns the envelope for a Cloud workbench route, or null when
// the path is not one of them.
export function cloudMockBody(path: string, method: string, params: URLSearchParams) {
  if (method !== "GET") return null;
  if (path === "/api/v0/cloud/resources" || path === "/api/v0/cloud/resources/summary") {
    const problem = validate(params);
    if (problem !== null) return badRequest(problem);
    if (path === "/api/v0/cloud/resources") {
      return envelope(cloudResourceList(params), "platform_impact.cloud_resource_list");
    }
    const summary = cloudResourceSummary(params);
    return summary === null
      ? badRequest(
          "group_by must be one of: resource_type, provider, account_id, region, management_origin",
        )
      : envelope(summary, "platform_impact.cloud_resource_list");
  }
  if (path === "/api/v0/cloud/inventory") {
    return envelope(cloudInventory(params), "cloud_inventory.readback.list");
  }
  return null;
}

export async function handleCloudRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  const body = cloudMockBody(path, method, params);
  if (body === null) return false;
  const status = body.error === null ? 200 : 400;
  await route.fulfill({ status, contentType: "application/json", body: JSON.stringify(body) });
  return true;
}
