import { describe, expect, it } from "vitest";

import { cloudDriftMockResponse } from "./mockApiCloudDrift.ts";
import { MOCK_AWS_ACCOUNT, MOCK_AWS_REGION, MOCK_AWS_SCOPE } from "./mockApiCloudDriftFixtures.ts";
import { EshuApiClient, EshuApiHttpError } from "../src/api/client";
import {
  loadAwsRuntimeDriftFindings,
  loadCloudRuntimeDriftFindings,
  loadIaCManagementExplanation,
  loadTerraformImportPlanCandidates,
  loadUnmanagedCloudResources,
} from "../src/api/cloudDrift";
import { loadCloudRuntimeDriftPacket } from "../src/api/investigationPacket";
import { loadTerraformConfigStateDriftFindings } from "../src/api/terraformConfigStateDrift";

// mockClient is a real EshuApiClient whose fetcher answers from the e2e mock
// bodies, so status codes, plain error bodies, and envelopes take the same
// parse path a live server response does.
function mockClient(): EshuApiClient {
  return new EshuApiClient({
    baseUrl: "http://mock.test",
    fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const url = new URL(new Request(input).url);
      const raw = typeof init?.body === "string" ? init.body : undefined;
      const body: unknown = raw === undefined ? undefined : JSON.parse(raw);
      const response = cloudDriftMockResponse(
        url.pathname,
        init?.method ?? "GET",
        url.searchParams,
        body,
      );
      if (response === null) throw new Error(`unmocked ${url.pathname}`);
      return Response.json(response.body, { status: response.status });
    },
  });
}

function post(path: string, body: unknown): { readonly status: number; readonly body: unknown } {
  const response = cloudDriftMockResponse(path, "POST", new URLSearchParams(), body);
  if (response === null) throw new Error(`unmocked ${path}`);
  return response;
}

const AWS_QUERY = { accountId: MOCK_AWS_ACCOUNT, limit: 50, offset: 0, provider: "aws" as const };

describe("cloudDriftMockResponse: routing", () => {
  it("ignores other paths and methods", () => {
    const params = new URLSearchParams();
    expect(cloudDriftMockResponse("/api/v0/repositories", "GET", params, null)).toBeNull();
    expect(
      cloudDriftMockResponse("/api/v0/aws/runtime-drift/findings", "GET", params, null),
    ).toBeNull();
    expect(
      cloudDriftMockResponse("/api/v0/investigations/drift/packet", "POST", params, {}),
    ).toBeNull();
  });
});

describe("cloudDriftMockResponse: multi-cloud readback", () => {
  it("matches scope_id exactly and pages with next_offset", async () => {
    const client = mockClient();
    const first = await loadCloudRuntimeDriftFindings(client, {
      limit: 3,
      offset: 0,
      scopeId: MOCK_AWS_SCOPE,
    });
    expect(first.findings.map((row) => row.findingKind)).toEqual([
      "unmanaged_cloud_resource",
      "orphaned_cloud_resource",
      "ambiguous_cloud_resource",
    ]);
    expect(first).toMatchObject({ nextOffset: 3, totalFindingsCount: 4, truncated: true });
    expect(first.truth.capability).toBe("cloud_runtime_drift.readback.list");

    const second = await loadCloudRuntimeDriftFindings(client, {
      limit: 3,
      offset: 3,
      scopeId: MOCK_AWS_SCOPE,
    });
    expect(second.findings.map((row) => row.findingKind)).toEqual(["image_version_drift"]);
    expect(second).toMatchObject({ nextOffset: null, truncated: false });

    // account_id is an alias for the canonical scope, so a bare account id
    // names no AWS scope (aws:<account>:<region>) and matches nothing.
    const bareAccount = await loadCloudRuntimeDriftFindings(client, AWS_QUERY);
    expect(bareAccount.totalFindingsCount).toBe(0);
  });

  it("filters by provider and resolves GCP project and Azure subscription aliases", async () => {
    const client = mockClient();
    const gcp = await loadCloudRuntimeDriftFindings(client, {
      limit: 50,
      offset: 0,
      projectId: "gcp:demo-project",
    });
    expect(gcp.findings.map((row) => row.provider)).toEqual(["gcp"]);
    const azure = await loadCloudRuntimeDriftFindings(client, {
      limit: 50,
      offset: 0,
      provider: "azure",
      subscriptionId: "azure:demo-subscription",
    });
    expect(azure.findings[0]?.matchedTerraformStateAddress).toBe("azurerm_storage_account.logs");
    const wrongProvider = await loadCloudRuntimeDriftFindings(client, {
      limit: 50,
      offset: 0,
      provider: "gcp",
      subscriptionId: "azure:demo-subscription",
    });
    expect(wrongProvider.findings).toEqual([]);
  });

  it("answers invalid input with the contract-error envelope", async () => {
    await expect(
      loadCloudRuntimeDriftFindings(mockClient(), { limit: 50, offset: 0 }),
    ).rejects.toMatchObject({
      status: 400,
    });
    const unknown = post("/api/v0/cloud/runtime-drift/findings", {
      region: "us-east-1",
      scope_id: "x",
    });
    expect(unknown).toMatchObject({
      body: {
        data: null,
        error: { code: "invalid_argument", message: 'invalid JSON: json: unknown field "region"' },
      },
      status: 400,
    });
    expect(
      post("/api/v0/cloud/runtime-drift/findings", { provider: "oci", scope_id: "x" }).body,
    ).toMatchObject({
      error: { message: "provider must be one of aws, gcp, or azure" },
    });
    expect(
      post("/api/v0/cloud/runtime-drift/findings", { finding_kinds: ["Bogus"], scope_id: "x" })
        .body,
    ).toMatchObject({ error: { message: 'unsupported finding_kind "bogus"' } });
  });
});

describe("cloudDriftMockResponse: AWS management routes", () => {
  it("serves account-wide AWS drift with image_version_drift on the default page", async () => {
    const page = await loadAwsRuntimeDriftFindings(mockClient(), AWS_QUERY);
    expect(page.findings.map((row) => row.findingKind)).toEqual([
      "unmanaged_cloud_resource",
      "orphaned_cloud_resource",
      "ambiguous_cloud_resource",
      "image_version_drift",
    ]);
    expect(page.findings[0]).toMatchObject({
      accountId: MOCK_AWS_ACCOUNT,
      outcome: "exact",
      region: MOCK_AWS_REGION,
    });
    expect(page.truth.capability).toBe("aws_runtime_drift.findings.list");
  });

  it("narrows by account and region and by an exact scope", async () => {
    const client = mockClient();
    const region = await loadAwsRuntimeDriftFindings(client, {
      ...AWS_QUERY,
      region: MOCK_AWS_REGION,
    });
    expect(region.totalFindingsCount).toBe(4);
    const otherRegion = await loadAwsRuntimeDriftFindings(client, {
      ...AWS_QUERY,
      region: "eu-west-1",
    });
    expect(otherRegion.totalFindingsCount).toBe(0);
    const otherScope = await loadAwsRuntimeDriftFindings(client, {
      limit: 50,
      offset: 0,
      scopeId: "aws:123456789012",
    });
    expect(otherScope.totalFindingsCount).toBe(0);
  });

  it("keeps unmanaged resources and import candidates to the existence kinds", async () => {
    const client = mockClient();
    const unmanaged = await loadUnmanagedCloudResources(client, { ...AWS_QUERY, limit: 2 });
    expect(unmanaged.findings.map((row) => row.resourceType)).toEqual([
      "aws_iam_role",
      "aws_s3_bucket",
    ]);
    expect(unmanaged).toMatchObject({ nextOffset: 2, totalFindingsCount: 3, truncated: true });

    const plan = await loadTerraformImportPlanCandidates(client, AWS_QUERY);
    expect(plan.candidates.map((row) => row.status)).toEqual(["ready", "refused", "refused"]);
    expect(plan).toMatchObject({ readyCount: 1, refusedCount: 2, totalFindingsCount: 3 });
    expect(plan.candidates[0]?.suggestedResourceAddress).toBe("aws_iam_role.demo_batch_runner");
  });

  it("explains one exact finding with evidence grouped by layer", async () => {
    const arn = `arn:aws:iam::${MOCK_AWS_ACCOUNT}:role/demo-batch-runner`;
    const explanation = await loadIaCManagementExplanation(mockClient(), {
      accountId: MOCK_AWS_ACCOUNT,
      arn,
    });
    expect(explanation.arn).toBe(arn);
    expect(explanation.safetyOutcome).toBe("approved");
    // managementEvidenceLayer checks the terraform_state prefix before the
    // coverage_gap substring, so a state coverage gap lands in terraform_state.
    expect(explanation.evidenceGroups.map((group) => group.layer)).toEqual([
      "cloud",
      "raw_tags",
      "terraform_state",
    ]);
    const missing = await loadIaCManagementExplanation(mockClient(), {
      accountId: MOCK_AWS_ACCOUNT,
      arn: "arn:aws:iam::123456789012:role/absent",
    });
    expect(missing.evidenceGroups).toEqual([]);
  });

  it("validates management requests like normalizeIaCManagementRequest", async () => {
    const path = "/api/v0/aws/runtime-drift/findings";
    await expect(
      loadAwsRuntimeDriftFindings(mockClient(), { limit: 50, offset: 0 }),
    ).rejects.toBeInstanceOf(EshuApiHttpError);
    expect(post(path, {})).toEqual({
      body: { detail: "scope_id or account_id is required", error: "Bad Request" },
      status: 400,
    });
    expect(post(path, { account_id: "demo-account" }).body).toMatchObject({
      detail: "account_id must be a 12-digit AWS account ID",
    });
    expect(post(path, { account_id: MOCK_AWS_ACCOUNT, region: "US-EAST-1" }).body).toMatchObject({
      detail: "region must contain only lowercase letters, digits, and hyphens",
    });
    expect(post(path, { account_id: MOCK_AWS_ACCOUNT, project_id: "x" }).body).toMatchObject({
      detail: 'invalid JSON: json: unknown field "project_id"',
    });
    expect(post(path, { account_id: MOCK_AWS_ACCOUNT, limit: "10" }).body).toMatchObject({
      detail:
        "invalid JSON: json: cannot unmarshal string into Go struct field iac.managementRequest.limit of type int",
    });
    expect(post(path, undefined).body).toMatchObject({ detail: "invalid JSON: EOF" });
    expect(
      post("/api/v0/iac/management-status/explain", { account_id: MOCK_AWS_ACCOUNT }).body,
    ).toMatchObject({
      detail: "arn or resource_id is required",
    });
    expect(
      post("/api/v0/iac/terraform-import-plan/candidates", {
        account_id: MOCK_AWS_ACCOUNT,
        resource_id: "demo",
      }).body,
    ).toMatchObject({
      detail: "resource_id must be the full AWS ARN for Terraform import-plan candidates",
    });
  });

  it("clamps limit and offset instead of rejecting them", () => {
    const response = post("/api/v0/iac/unmanaged-resources", {
      account_id: MOCK_AWS_ACCOUNT,
      limit: 9000,
      offset: -4,
    });
    expect(response.status).toBe(200);
    expect(response.body).toMatchObject({ data: { limit: 500, offset: 0 } });
  });
});

describe("cloudDriftMockResponse: Terraform config-state drift and the drift packet", () => {
  it("serves config-vs-state findings through the shared demo model", async () => {
    const page = await loadTerraformConfigStateDriftFindings(mockClient(), {
      limit: 2,
      scopeId: "state_snapshot:s3:demo-prod",
    });
    expect(page.findings).toHaveLength(2);
    expect(page.nextOffset).toBe(2);
    expect(page.truth.capability).toBe("terraform_config_state_drift.findings.list");
    await expect(
      loadTerraformConfigStateDriftFindings(mockClient(), { scopeId: "aws:123456789012" }),
    ).rejects.toMatchObject({ status: 400 });
  });

  it("serves a bounded drift packet and refuses an unscoped one with the envelope", async () => {
    const result = await loadCloudRuntimeDriftPacket(mockClient(), {
      maxSourceFacts: 2,
      provider: "aws",
      scopeId: MOCK_AWS_SCOPE,
    });
    expect(result.packet.sourceFacts).toHaveLength(2);
    expect(result.packet.identity).toMatchObject({ family: "drift" });

    await expect(loadCloudRuntimeDriftPacket(mockClient(), {})).rejects.toMatchObject({
      status: 400,
    });
    const refused = cloudDriftMockResponse(
      "/api/v0/investigations/drift/packet",
      "GET",
      new URLSearchParams("scope_id=x&provider=oci"),
      undefined,
    );
    expect(refused?.body).toMatchObject({
      error: { code: "invalid_argument", message: "provider must be one of aws, gcp, or azure" },
    });
  });
});
