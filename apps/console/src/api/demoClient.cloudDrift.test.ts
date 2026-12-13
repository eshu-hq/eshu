import { describe, expect, it } from "vitest";

import { createDemoApiClient } from "./demoClient";
import { driftPacketModel } from "./demoDriftPacketFixture";
import { demoDefaults } from "./demoFixtures";
import {
  DEMO_TERRAFORM_DRIFT_AMBIGUOUS_SCOPE,
  DEMO_TERRAFORM_DRIFT_SCOPE,
  DEMO_TERRAFORM_DRIFT_UNRESOLVED_SCOPE,
  terraformConfigStateDriftModel,
} from "./demoTerraformDriftFixtures";
import { loadCloudRuntimeDriftPacket } from "./investigationPacket";
import { loadTerraformConfigStateDriftFindings } from "./terraformConfigStateDrift";

describe("demoClient: Terraform config-vs-state drift", () => {
  it("defaults demo mode to the fixture state snapshot", () => {
    expect(demoDefaults.cloudDrift.terraformScopeId).toBe(DEMO_TERRAFORM_DRIFT_SCOPE);
  });

  it("serves exact and derived findings with evidence atoms through the real loader", async () => {
    const page = await loadTerraformConfigStateDriftFindings(createDemoApiClient(), {
      scopeId: DEMO_TERRAFORM_DRIFT_SCOPE,
    });

    expect(page.totalFindingsCount).toBe(6);
    expect(page.findings).toHaveLength(6);
    expect(page.nextOffset).toBeNull();
    expect(page.truncated).toBe(false);
    expect(page.outcomeGroups).toEqual([
      { count: 2, outcome: "derived" },
      { count: 4, outcome: "exact" },
    ]);
    expect(page.limitations).toHaveLength(4);
    expect(page.truth.capability).toBe("terraform_config_state_drift.findings.list");
    const drift = page.findings.find((finding) => finding.address === "aws_instance.api");
    expect(drift?.evidence.map((atom) => atom.evidenceType)).toEqual([
      "terraform_drift_address",
      "terraform_drift_kind",
      "terraform_config_resource",
      "terraform_state_resource",
      "terraform_state_resource_prior_generation",
    ]);
    const derived = page.findings.filter((finding) => finding.outcome === "derived");
    expect(
      derived.every((finding) =>
        finding.evidence.some((atom) => atom.key === "module_resolution_reason"),
      ),
    ).toBe(true);
  });

  it("filters by outcome, drift kind, and address, and pages by offset like Go", async () => {
    const client = createDemoApiClient();
    const derived = await loadTerraformConfigStateDriftFindings(client, {
      outcome: "derived",
      scopeId: DEMO_TERRAFORM_DRIFT_SCOPE,
    });
    expect(derived.findings.map((finding) => finding.outcome)).toEqual(["derived", "derived"]);

    const added = await loadTerraformConfigStateDriftFindings(client, {
      driftKinds: ["added_in_state"],
      scopeId: DEMO_TERRAFORM_DRIFT_SCOPE,
    });
    expect(added.findings.map((finding) => finding.address)).toEqual([
      "aws_s3_bucket.audit_logs",
      "module.network.aws_subnet.private",
    ]);

    const one = await loadTerraformConfigStateDriftFindings(client, {
      address: "aws_security_group.edge",
      scopeId: DEMO_TERRAFORM_DRIFT_SCOPE,
    });
    expect(one.findings.map((finding) => finding.driftKind)).toEqual(["removed_from_state"]);

    const first = await loadTerraformConfigStateDriftFindings(client, {
      limit: 4,
      scopeId: DEMO_TERRAFORM_DRIFT_SCOPE,
    });
    expect(first.findings).toHaveLength(4);
    expect(first.truncated).toBe(true);
    expect(first.nextOffset).toBe(4);
    const second = await loadTerraformConfigStateDriftFindings(client, {
      limit: 4,
      offset: 4,
      scopeId: DEMO_TERRAFORM_DRIFT_SCOPE,
    });
    expect(second.findings).toHaveLength(2);
    expect(second.nextOffset).toBeNull();
    expect(second.offset).toBe(4);
  });

  it("serves the ambiguous and unresolved scopes as one finding with no address", async () => {
    const client = createDemoApiClient();
    const ambiguous = await loadTerraformConfigStateDriftFindings(client, {
      scopeId: DEMO_TERRAFORM_DRIFT_AMBIGUOUS_SCOPE,
    });
    expect(ambiguous.findings).toHaveLength(1);
    expect(ambiguous.findings[0]?.address).toBe("");
    expect(ambiguous.findings[0]?.ambiguousOwnerCandidates.map((c) => c.repoId)).toEqual([
      "repository:demo-infra-live",
      "repository:demo-platform-stacks",
    ]);
    const unresolved = await loadTerraformConfigStateDriftFindings(client, {
      scopeId: DEMO_TERRAFORM_DRIFT_UNRESOLVED_SCOPE,
    });
    expect(unresolved.findings.map((finding) => finding.outcome)).toEqual(["unresolved"]);
  });

  it("rejects the requests the Go handler answers with 400", async () => {
    const client = createDemoApiClient();
    await expect(loadTerraformConfigStateDriftFindings(client, { scopeId: "" })).rejects.toThrow(
      "invalid_argument: scope_id is required",
    );
    await expect(
      loadTerraformConfigStateDriftFindings(client, { scopeId: "aws:demo-account" }),
    ).rejects.toThrow("scope_id must be a state_snapshot scope");
  });
});

describe("terraformConfigStateDriftModel: Go request decoding", () => {
  it("rejects unknown fields, wrong types, and bad outcomes, and clamps limit/offset", () => {
    expect(
      terraformConfigStateDriftModel({ scope_id: DEMO_TERRAFORM_DRIFT_SCOPE, tab: "x" }),
    ).toEqual({ detail: 'invalid JSON: json: unknown field "tab"', ok: false });
    expect(terraformConfigStateDriftModel({ scope_id: 7 })).toMatchObject({ ok: false });
    expect(
      terraformConfigStateDriftModel({ drift_kinds: "attribute_drift", scope_id: "s" }),
    ).toMatchObject({ ok: false });
    expect(terraformConfigStateDriftModel(undefined)).toEqual({
      detail: "invalid JSON: EOF",
      ok: false,
    });
    expect(
      terraformConfigStateDriftModel({ outcome: "stale", scope_id: DEMO_TERRAFORM_DRIFT_SCOPE }),
    ).toEqual({ detail: "outcome must be exact, derived, ambiguous, or unresolved", ok: false });

    const clamped = terraformConfigStateDriftModel({
      limit: 9000,
      offset: -3,
      scope_id: `  ${DEMO_TERRAFORM_DRIFT_SCOPE}  `,
    });
    expect(clamped.ok && clamped.data).toMatchObject({
      drift_kinds: null,
      limit: 500,
      offset: 0,
      scope_id: DEMO_TERRAFORM_DRIFT_SCOPE,
    });
    const unknownKind = terraformConfigStateDriftModel({
      drift_kinds: ["drifted"],
      scope_id: DEMO_TERRAFORM_DRIFT_SCOPE,
    });
    expect(unknownKind.ok && unknownKind.data.drift_findings).toEqual([]);
  });
});

describe("demoClient: drift evidence packet", () => {
  it("serves a v2 packet bounded by max_source_facts through the real loader", async () => {
    const result = await loadCloudRuntimeDriftPacket(createDemoApiClient(), {
      accountId: "demo-account",
      maxSourceFacts: 2,
      provider: "aws",
    });
    expect(result.packet.schema).toBe("investigation_evidence_packet.v2");
    expect(result.packet.sourceFacts).toHaveLength(2);
    expect(result.packet.bounds).toEqual({ max_source_facts: 2, truncated: true });
    expect(result.packet.identity).toEqual({
      family: "drift",
      scope: { provider: "aws", scope_id: "demo-account" },
    });
    expect(result.truth.capability).toBe("cloud_runtime_drift.readback.list");
  });

  it("rejects a packet request without a scope or with an unknown provider", async () => {
    const client = createDemoApiClient();
    await expect(loadCloudRuntimeDriftPacket(client, { provider: "aws" })).rejects.toThrow(
      "scope_id, account_id, project_id, or subscription_id is required",
    );
    expect(driftPacketModel(new URLSearchParams("scope_id=s&provider=oracle"))).toEqual({
      detail: "provider must be one of aws, gcp, or azure",
      ok: false,
    });
  });
});
