import { describe, expect, it, vi } from "vitest";

import type { EshuApiClient } from "./client";
import {
  isTerraformDriftKind,
  isTerraformDriftOutcome,
  loadTerraformConfigStateDriftFindings,
  terraformConfigStateDriftRequest,
} from "./terraformConfigStateDrift";

function envelope(data: unknown) {
  return {
    data,
    error: null,
    truth: {
      capability: "terraform_config_state_drift.findings.list",
      freshness: { state: "fresh" },
      level: "derived",
      profile: "production",
    },
  };
}

function wirePage(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    address: "",
    analysis_status: "materialized_terraform_config_state_drift",
    drift_findings: [
      {
        ambiguous_owner_candidates: undefined,
        backend_kind: "s3",
        candidate_id: "candidate:1",
        candidate_kind: "terraform_config_state_drift",
        canonical_id: "canonical:1",
        confidence: 0.9,
        drift_kind: "attribute_drift",
        evidence: [
          {
            confidence: 0.9,
            evidence_type: "state",
            id: "atom:state:1",
            key: "instance_type",
            scope_id: "state_snapshot:s3:demo-prod",
            source_system: "terraform_state",
            value: "t3.large",
          },
          { evidence_type: "config", id: "atom:config:1", key: "instance_type", value: "t3.small" },
        ],
        fact_id: "fact:1",
        generation_id: "gen-1",
        locator_hash: "hash-1",
        outcome: "exact",
        scope_id: "state_snapshot:s3:demo-prod",
        source_system: "reducer",
        address: "aws_instance.api",
      },
      {
        ambiguous_owner_candidates: [
          { repo_id: "repository:infra-a", path: "envs/prod" },
          { repo_id: "repository:infra-b" },
        ],
        ambiguous_owner_candidates_withheld_count: 2,
        backend_kind: "s3",
        candidate_id: "candidate:2",
        candidate_kind: "terraform_config_state_drift",
        canonical_id: "canonical:2",
        confidence: 0.4,
        fact_id: "fact:2",
        generation_id: "gen-1",
        locator_hash: "hash-1",
        outcome: "ambiguous",
        scope_id: "state_snapshot:s3:demo-prod",
        source_system: "reducer",
      },
    ],
    drift_kinds: null,
    findings_count: 2,
    graph_projection_note: "read-model-backed drift surface; graph projection remains deferred",
    limit: 100,
    limitations: ["bounded to active findings", ""],
    next_offset: null,
    offset: 0,
    outcome: "",
    outcome_groups: [
      { count: 1, outcome: "ambiguous" },
      { count: 1, outcome: "exact" },
    ],
    scope_id: "state_snapshot:s3:demo-prod",
    story: "2 active Terraform config-vs-state drift findings matched state_snapshot:s3:demo-prod.",
    total_findings_count: 2,
    truncated: false,
    truth_basis: "materialized_reducer_rows",
    ...overrides,
  };
}

describe("terraformConfigStateDriftRequest", () => {
  it("sends only the bounded Go request keys and omits empty optional filters", () => {
    expect(terraformConfigStateDriftRequest({ scopeId: "  state_snapshot:s3:a  " })).toEqual({
      limit: 100,
      offset: 0,
      scope_id: "state_snapshot:s3:a",
    });
  });

  it("forwards address, outcome, drift kinds, and clamps limit and offset to Go bounds", () => {
    expect(
      terraformConfigStateDriftRequest({
        address: " aws_instance.api ",
        driftKinds: ["attribute_drift", "added_in_state"],
        limit: 9000,
        offset: -4,
        outcome: "derived",
        scopeId: "state_snapshot:s3:a",
      }),
    ).toEqual({
      address: "aws_instance.api",
      drift_kinds: ["attribute_drift", "added_in_state"],
      limit: 500,
      offset: 0,
      outcome: "derived",
      scope_id: "state_snapshot:s3:a",
    });
    expect(terraformConfigStateDriftRequest({ limit: 0, scopeId: "s" }).limit).toBe(100);
  });
});

describe("loadTerraformConfigStateDriftFindings", () => {
  it("posts the request with the caller signal and maps every wire field", async () => {
    const post = vi.fn(async () => envelope(wirePage()));
    const client = { post } as unknown as EshuApiClient;
    const controller = new AbortController();

    const page = await loadTerraformConfigStateDriftFindings(
      client,
      { scopeId: "state_snapshot:s3:demo-prod" },
      { signal: controller.signal },
    );

    expect(post).toHaveBeenCalledWith(
      "/api/v0/terraform/config-state-drift/findings",
      { limit: 100, offset: 0, scope_id: "state_snapshot:s3:demo-prod" },
      { signal: controller.signal },
    );
    expect(page.scopeId).toBe("state_snapshot:s3:demo-prod");
    expect(page.driftKinds).toEqual([]);
    expect(page.nextOffset).toBeNull();
    expect(page.truncated).toBe(false);
    expect(page.findingsCount).toBe(2);
    expect(page.totalFindingsCount).toBe(2);
    expect(page.truthBasis).toBe("materialized_reducer_rows");
    expect(page.analysisStatus).toBe("materialized_terraform_config_state_drift");
    expect(page.graphProjectionNote).toMatch(/graph projection remains deferred/);
    expect(page.limitations).toEqual(["bounded to active findings"]);
    expect(page.outcomeGroups).toEqual([
      { count: 1, outcome: "ambiguous" },
      { count: 1, outcome: "exact" },
    ]);
    expect(page.truth).toEqual({
      capability: "terraform_config_state_drift.findings.list",
      freshness: "fresh",
      level: "derived",
      profile: "production",
    });

    const [exact, ambiguous] = page.findings;
    expect(exact).toMatchObject({
      address: "aws_instance.api",
      backendKind: "s3",
      candidateId: "candidate:1",
      candidateKind: "terraform_config_state_drift",
      canonicalId: "canonical:1",
      confidence: 0.9,
      driftKind: "attribute_drift",
      factId: "fact:1",
      generationId: "gen-1",
      locatorHash: "hash-1",
      outcome: "exact",
      scopeId: "state_snapshot:s3:demo-prod",
      sourceSystem: "reducer",
      ambiguousOwnerCandidates: [],
      ambiguousOwnerCandidatesWithheldCount: 0,
    });
    expect(exact?.evidence).toEqual([
      {
        confidence: 0.9,
        evidenceType: "state",
        id: "atom:state:1",
        key: "instance_type",
        scopeId: "state_snapshot:s3:demo-prod",
        sourceSystem: "terraform_state",
        value: "t3.large",
      },
      {
        confidence: null,
        evidenceType: "config",
        id: "atom:config:1",
        key: "instance_type",
        scopeId: "",
        sourceSystem: "",
        value: "t3.small",
      },
    ]);
    expect(ambiguous?.address).toBe("");
    expect(ambiguous?.driftKind).toBe("");
    expect(ambiguous?.evidence).toEqual([]);
    expect(ambiguous?.ambiguousOwnerCandidatesWithheldCount).toBe(2);
    expect(ambiguous?.ambiguousOwnerCandidates).toEqual([
      { fields: [["path", "envs/prod"]], repoId: "repository:infra-a" },
      { fields: [], repoId: "repository:infra-b" },
    ]);
  });

  it("keeps two-argument callers compatible and tolerates a null finding list", async () => {
    const post = vi.fn(async () =>
      envelope(wirePage({ drift_findings: null, next_offset: 100, truncated: true })),
    );
    const client = { post } as unknown as EshuApiClient;

    const page = await loadTerraformConfigStateDriftFindings(client, {
      scopeId: "state_snapshot:s3:demo-prod",
    });

    expect(post).toHaveBeenCalledWith("/api/v0/terraform/config-state-drift/findings", {
      limit: 100,
      offset: 0,
      scope_id: "state_snapshot:s3:demo-prod",
    });
    expect(page.findings).toEqual([]);
    expect(page.nextOffset).toBe(100);
    expect(page.truncated).toBe(true);
  });

  it("throws the envelope error instead of returning an empty page", async () => {
    const client = {
      post: vi.fn(async () => ({
        data: null,
        error: { code: "unsupported_capability", message: "requires reducer facts" },
        truth: null,
      })),
    } as unknown as EshuApiClient;

    await expect(
      loadTerraformConfigStateDriftFindings(client, { scopeId: "state_snapshot:s3:a" }),
    ).rejects.toThrow("requires reducer facts");
  });
});

describe("terraform drift enums", () => {
  it("recognises only the Go outcome and drift-kind values", () => {
    expect(["exact", "derived", "ambiguous", "unresolved"].every(isTerraformDriftOutcome)).toBe(
      true,
    );
    expect(isTerraformDriftOutcome("stale")).toBe(false);
    expect(
      [
        "added_in_state",
        "added_in_config",
        "attribute_drift",
        "removed_from_state",
        "removed_from_config",
      ].every(isTerraformDriftKind),
    ).toBe(true);
    expect(isTerraformDriftKind("drifted")).toBe(false);
  });
});
