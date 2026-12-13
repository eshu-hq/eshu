// mockApiCloudDrift.ts — Wire-faithful Playwright mocks for /cloud-drift (#12733).
//
// Seven routes, each mirroring its Go handler:
//   POST /api/v0/cloud/runtime-drift/findings      query/cloud_runtime_drift.go
//   POST /api/v0/aws/runtime-drift/findings        query/iac/aws_runtime_drift.go
//   POST /api/v0/iac/unmanaged-resources           query/iac/management.go
//   POST /api/v0/iac/terraform-import-plan/candidates  query/iac/import_plan.go
//   POST /api/v0/iac/management-status/explain     query/iac/management_surface.go
//   POST /api/v0/terraform/config-state-drift/findings query/terraform/drift
//   GET  /api/v0/investigations/drift/packet       query/investigation_packet_api_drift.go
//
// Request bodies decode strictly (querycontract.ReadJSON: unknown fields and
// type mismatches are a 400). Validation and paging clamps follow the Go
// normalizers. The multi-cloud aggregate matches scope_id exactly, while the
// AWS management store matches an exact scope_id or, for an account-only
// filter, every scope under aws:<account>: (narrowed to one region when region
// is set). The IaC routes answer validation failures with the plain
// querycontract.WriteError body; the multi-cloud readback and the drift packet
// answer with the contract-error envelope. Static prose and artifact keys no
// console loader reads (limitations, graph_projection_note, safety_summary,
// pagination, terraform_import_plan) are omitted. mockApiCloudDrift.test.ts
// drives every body through the real console loaders.

import type { Route } from "playwright";
import {
  MOCK_AWS_FINDINGS,
  MOCK_MULTI_CLOUD_FINDINGS,
  type MockAwsFinding,
} from "./mockApiCloudDriftFixtures.ts";
import {
  badRequest,
  bounds,
  contractError,
  decodeStrict,
  evidenceGroups,
  fail,
  findingGroups,
  groupBy,
  nextOffset,
  normalizeKinds,
  ok,
  text,
  type CloudDriftMockResponse,
  type FieldType,
  type Wire,
} from "./mockApiCloudDriftWire.ts";
import { driftPacketModel } from "../src/api/demoDriftPacketFixture.ts";
import { terraformConfigStateDriftModel } from "../src/api/demoTerraformDriftFixtures.ts";

export type { CloudDriftMockResponse };

const MULTI_CAPABILITY = "cloud_runtime_drift.readback.list";
const AWS_CAPABILITY = "aws_runtime_drift.findings.list";
const UNMANAGED_CAPABILITY = "iac_management.find_unmanaged_resources";
const IMPORT_CAPABILITY = "iac_management.propose_terraform_import_plan";
const EXPLAIN_CAPABILITY = "iac_management.explain_status";
const TERRAFORM_CAPABILITY = "terraform_config_state_drift.findings.list";

const EXISTENCE_KINDS = [
  "ambiguous_cloud_resource",
  "orphaned_cloud_resource",
  "unmanaged_cloud_resource",
  "unknown_cloud_resource",
];
const PROVIDERS = new Set(["aws", "gcp", "azure"]);

const MANAGEMENT_FIELDS: Readonly<Record<string, FieldType>> = {
  account_id: "string",
  arn: "string",
  finding_kinds: "[]string",
  limit: "int",
  offset: "int",
  region: "string",
  resource_id: "string",
  scope_id: "string",
};
const MULTI_FIELDS: Readonly<Record<string, FieldType>> = {
  account_id: "string",
  cloud_resource_uid: "string",
  finding_kinds: "[]string",
  limit: "int",
  offset: "int",
  project_id: "string",
  provider: "string",
  scope_id: "string",
  subscription_id: "string",
};

/** Mock response for a /cloud-drift request, or null for other routes. */
export function cloudDriftMockResponse(
  path: string,
  method: string,
  params: URLSearchParams,
  body: unknown,
): CloudDriftMockResponse | null {
  if (method === "GET" && path === "/api/v0/investigations/drift/packet") {
    const packet = driftPacketModel(params);
    return packet.ok
      ? ok(packet.data, MULTI_CAPABILITY)
      : contractError(packet.detail, MULTI_CAPABILITY);
  }
  if (method !== "POST") return null;
  switch (path) {
    case "/api/v0/cloud/runtime-drift/findings":
      return multiCloudFindings(body);
    case "/api/v0/aws/runtime-drift/findings":
      return awsDriftFindings(body);
    case "/api/v0/iac/unmanaged-resources":
      return unmanagedResources(body);
    case "/api/v0/iac/terraform-import-plan/candidates":
      return importPlanCandidates(body);
    case "/api/v0/iac/management-status/explain":
      return managementExplain(body);
    case "/api/v0/terraform/config-state-drift/findings": {
      const result = terraformConfigStateDriftModel(body);
      return result.ok ? ok(result.data, TERRAFORM_CAPABILITY) : badRequest(result.detail);
    }
    default:
      return null;
  }
}

export async function handleCloudDriftRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  let body: unknown;
  if (method === "POST") {
    // postDataJSON() throws on a non-JSON body; Go answers that as invalid JSON.
    try {
      body = route.request().postDataJSON() as unknown;
    } catch {
      body = undefined;
    }
  }
  const response = cloudDriftMockResponse(path, method, params, body);
  if (response === null) return false;
  await route.fulfill({
    body: JSON.stringify(response.body),
    contentType: "application/json",
    status: response.status,
  });
  return true;
}

// ── POST /api/v0/cloud/runtime-drift/findings ──

function multiCloudFindings(body: unknown): CloudDriftMockResponse {
  const decoded = decodeStrict(body, "query.cloudRuntimeDriftRequest", MULTI_FIELDS);
  if (!decoded.ok) return contractError(decoded.detail, MULTI_CAPABILITY);
  const req = decoded.record;
  const scope = ["scope_id", "account_id", "project_id", "subscription_id"]
    .map((key) => text(req, key))
    .find((value) => value !== "");
  if (scope === undefined) {
    return contractError(
      "scope_id, account_id, project_id, or subscription_id is required",
      MULTI_CAPABILITY,
    );
  }
  const provider = text(req, "provider").toLowerCase();
  if (provider !== "" && !PROVIDERS.has(provider)) {
    return contractError("provider must be one of aws, gcp, or azure", MULTI_CAPABILITY);
  }
  const kinds = normalizeKinds(req.finding_kinds);
  if (!kinds.ok) return contractError(kinds.detail, MULTI_CAPABILITY);
  const uid = text(req, "cloud_resource_uid");
  const { limit, offset } = bounds(req);
  const matched = MOCK_MULTI_CLOUD_FINDINGS.filter(
    (row) =>
      row.scope_id === scope &&
      (provider === "" || row.provider === provider) &&
      // cloud_resource_uid is a stored column only on gcp/azure findings.
      (uid === "" || (row.provider !== "aws" && row.cloud_resource_uid === uid)) &&
      (kinds.kinds.length === 0 || kinds.kinds.includes(String(row.finding_kind))),
  );
  const page = matched.slice(offset, offset + limit);
  return ok(
    {
      analysis_status: "materialized_multi_cloud_runtime_drift",
      cloud_resource_uid: uid,
      drift_findings: page,
      finding_kinds: kinds.kinds.length === 0 ? null : kinds.kinds,
      findings_count: page.length,
      limit,
      next_offset: nextOffset(offset, page.length, matched.length),
      offset,
      provider,
      scope_id: scope,
      source_state_groups: groupBy(
        page,
        "source_state",
        "cloud_resource_uid",
        "cloud_resource_uids",
      ),
      story: `${matched.length} active runtime drift findings matched ${scope}; ${page.length} returned in this page.`,
      total_findings_count: matched.length,
      truncated: offset + page.length < matched.length,
      truth_basis: "materialized_reducer_rows",
    },
    MULTI_CAPABILITY,
  );
}

// ── AWS management routes ──

interface ManagementFilter {
  readonly scopeId: string;
  readonly accountId: string;
  readonly region: string;
  readonly arn: string;
  readonly kinds: readonly string[];
  readonly limit: number;
  readonly offset: number;
}

function managementFilter(
  body: unknown,
  defaultKinds: readonly string[],
  precheck?: (req: Wire) => string,
):
  | { readonly ok: true; readonly filter: ManagementFilter }
  | { readonly ok: false; readonly detail: string } {
  const decoded = decodeStrict(body, "iac.managementRequest", MANAGEMENT_FIELDS);
  if (!decoded.ok) return decoded;
  const req = decoded.record;
  const refused = precheck?.(req) ?? "";
  if (refused !== "") return fail(refused);
  const kinds = normalizeKinds(req.finding_kinds);
  if (!kinds.ok) return kinds;
  const scopeId = text(req, "scope_id");
  const accountId = text(req, "account_id");
  const region = text(req, "region");
  if (scopeId === "" && accountId === "") return fail("scope_id or account_id is required");
  if (accountId !== "" && !/^\d{12}$/.test(accountId)) {
    return fail("account_id must be a 12-digit AWS account ID");
  }
  if (region !== "" && !/^[a-z0-9-]+$/.test(region)) {
    return fail("region must contain only lowercase letters, digits, and hyphens");
  }
  const { limit, offset } = bounds(req);
  return {
    filter: {
      accountId,
      arn: text(req, "arn") || text(req, "resource_id"),
      kinds: kinds.kinds.length === 0 ? defaultKinds : kinds.kinds,
      limit,
      offset,
      region,
      scopeId,
    },
    ok: true,
  };
}

function matchesAws(filter: ManagementFilter, row: Wire): boolean {
  const scope = String(row.scope_id);
  let scoped: boolean;
  if (filter.scopeId !== "") {
    scoped = scope === filter.scopeId;
  } else if (filter.region !== "") {
    const exact = `aws:${filter.accountId}:${filter.region}`;
    scoped = scope === exact || scope.startsWith(`${exact}:`);
  } else {
    scoped = scope.startsWith(`aws:${filter.accountId}:`);
  }
  return (
    scoped &&
    (filter.arn === "" || row.arn === filter.arn) &&
    filter.kinds.includes(String(row.finding_kind))
  );
}

function awsPage(filter: ManagementFilter): {
  readonly page: readonly MockAwsFinding[];
  readonly total: number;
} {
  const matched = MOCK_AWS_FINDINGS.filter((finding) => matchesAws(filter, finding.row));
  return {
    page: matched.slice(filter.offset, filter.offset + filter.limit),
    total: matched.length,
  };
}

function pageFields(filter: ManagementFilter, returned: number, total: number): Wire {
  return {
    account_id: filter.accountId,
    arn: filter.arn,
    finding_kinds: filter.kinds,
    limit: filter.limit,
    next_offset: nextOffset(filter.offset, returned, total),
    offset: filter.offset,
    region: filter.region,
    scope_id: filter.scopeId,
    total_findings_count: total,
    truncated: filter.offset + returned < total,
    truth_basis: "materialized_reducer_rows",
  };
}

function awsDriftFindings(body: unknown): CloudDriftMockResponse {
  const parsed = managementFilter(body, [
    ...EXISTENCE_KINDS,
    "image_version_drift",
    "value_comparison_inconclusive",
  ]);
  if (!parsed.ok) return badRequest(parsed.detail);
  const { page, total } = awsPage(parsed.filter);
  const rows = page.map((finding) => finding.row);
  return ok(
    {
      ...pageFields(parsed.filter, rows.length, total),
      analysis_status: "materialized_aws_runtime_drift",
      drift_findings: rows,
      findings_count: rows.length,
      outcome_groups: groupBy(rows, "outcome", "arn", "arns"),
      story: `${total} active AWS runtime drift findings matched ${scopeLabel(parsed.filter)}; ${rows.length} returned in this page.`,
    },
    AWS_CAPABILITY,
  );
}

function unmanagedResources(body: unknown): CloudDriftMockResponse {
  const parsed = managementFilter(body, EXISTENCE_KINDS);
  if (!parsed.ok) return badRequest(parsed.detail);
  const { page, total } = awsPage(parsed.filter);
  const rows = page.map((finding) => finding.row);
  return ok(
    {
      ...pageFields(parsed.filter, rows.length, total),
      analysis_status: "materialized_aws_runtime_drift",
      finding_groups: findingGroups(rows),
      findings: rows,
      findings_count: rows.length,
      story: `${total} active IaC management findings matched ${scopeLabel(parsed.filter)}; ${rows.length} returned in this page.`,
    },
    UNMANAGED_CAPABILITY,
  );
}

function importPlanCandidates(body: unknown): CloudDriftMockResponse {
  // import_plan.go refuses a non-ARN resource_id after decoding, before normalizing.
  const parsed = managementFilter(body, EXISTENCE_KINDS, (req) => {
    const resourceId = text(req, "resource_id");
    return resourceId !== "" && !resourceId.startsWith("arn:aws:")
      ? "resource_id must be the full AWS ARN for Terraform import-plan candidates"
      : "";
  });
  if (!parsed.ok) return badRequest(parsed.detail);
  const { page, total } = awsPage(parsed.filter);
  const candidates = page.map((finding) => finding.candidate);
  const ready = candidates.filter((candidate) => candidate.status === "ready").length;
  return ok(
    {
      ...pageFields(parsed.filter, page.length, total),
      analysis_status: "terraform_import_plan_candidates",
      candidates,
      candidates_count: candidates.length,
      ready_count: ready,
      refused_count: candidates.length - ready,
      story: `${ready} of ${candidates.length} Terraform import-plan candidates are ready; ${total} findings matched.`,
    },
    IMPORT_CAPABILITY,
  );
}

function managementExplain(body: unknown): CloudDriftMockResponse {
  const parsed = managementFilter(body, EXISTENCE_KINDS);
  if (!parsed.ok) return badRequest(parsed.detail);
  if (parsed.filter.arn === "") return badRequest("arn or resource_id is required");
  const filter = { ...parsed.filter, limit: 1, offset: 0 };
  const { page, total } = awsPage(filter);
  const finding = page[0]?.row ?? null;
  const evidence = Array.isArray(finding?.evidence) ? (finding.evidence as Wire[]) : [];
  return ok(
    {
      account_id: filter.accountId,
      arn: filter.arn,
      evidence_groups: evidenceGroups(evidence),
      finding,
      region: filter.region,
      safety_gate: finding?.safety_gate ?? { outcome: "no_finding", read_only: true },
      scope_id: filter.scopeId,
      story:
        finding === null
          ? `No active IaC management finding matched ${filter.arn}.`
          : `${filter.arn} is ${String(finding.management_status)} (${String(finding.finding_kind)}).`,
      total_findings_count: total,
    },
    EXPLAIN_CAPABILITY,
  );
}

function scopeLabel(filter: ManagementFilter): string {
  return filter.scopeId || filter.accountId || "requested AWS scope";
}
