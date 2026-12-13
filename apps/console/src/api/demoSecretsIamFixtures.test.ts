import { describe, expect, it } from "vitest";

import { createDemoApiClient } from "./demoClient";
import { demoSecretsIamResponse } from "./demoSecretsIamFixtures";
import {
  loadSecretsIamPostureGapsPage,
  loadSecretsIamPostureSummary,
  loadSecretsIamPrivilegeObservationsPage,
  loadSecretsIamSecretAccessPathsPage,
  loadSecretsIamTrustChainsPage,
} from "./secretsIam";

describe("demoSecretsIamFixtures", () => {
  it("serves posture summary with S3 grants for scope-prod and omits grants for other scopes", async () => {
    const client = createDemoApiClient();
    const prod = await loadSecretsIamPostureSummary(client, "scope-prod");
    expect(prod.data.scopeId).toBe("scope-prod");
    expect(prod.data.identityTrustChainsByState).toEqual([
      { bucket: "exact", count: 1 },
      { bucket: "partial", count: 1 },
      { bucket: "permission_hidden", count: 1 },
    ]);
    expect(prod.data.s3ExternalPrincipalGrantPosture?.totalGrants).toBe(4);
    expect(prod.data.s3ExternalPrincipalGrantPosture?.publicGrants).toBe(1);

    const other = await loadSecretsIamPostureSummary(client, "scope-empty");
    expect(other.data.identityTrustChainsByState).toEqual([]);
    expect(other.data.s3ExternalPrincipalGrantPosture).toBeNull();
  });

  it("pages trust chains, access paths, privilege observations, and posture gaps with exact filters", async () => {
    const client = createDemoApiClient();

    const chainsPage1 = await loadSecretsIamTrustChainsPage(client, {
      scopeId: "scope-prod",
      limit: 2,
    });
    expect(chainsPage1.data.chains.map((r) => r.chainId)).toEqual(["chain:001", "chain:002"]);
    expect(chainsPage1.data.truncated).toBe(true);
    expect(chainsPage1.data.nextCursor?.afterChainId).toBe("chain:002");

    const chainsPage2 = await loadSecretsIamTrustChainsPage(client, {
      scopeId: "scope-prod",
      limit: 2,
      afterChainId: chainsPage1.data.nextCursor?.afterChainId,
    });
    expect(chainsPage2.data.chains.map((r) => r.chainId)).toEqual(["chain:003"]);
    expect(chainsPage2.data.truncated).toBe(false);

    const paths = await loadSecretsIamSecretAccessPathsPage(client, {
      scopeId: "scope-prod",
      chainId: "chain:001",
      limit: 25,
    });
    expect(paths.data.paths.map((p) => p.pathId)).toEqual(["path:001", "path:002"]);

    const privs = await loadSecretsIamPrivilegeObservationsPage(client, {
      scopeId: "scope-prod",
      severity: "high",
      limit: 25,
    });
    expect(privs.data.observations.map((o) => o.observationId)).toEqual(["obs:001"]);

    const gaps = await loadSecretsIamPostureGapsPage(client, {
      scopeId: "scope-prod",
      serviceAccountJoinKey: "k8s:prod/ledger:ledger-sa",
      limit: 25,
    });
    expect(gaps.data.gaps.map((g) => g.gapId)).toEqual(["gap:002"]);
  });

  it("enforces Go required-parameter and limit validation messages", () => {
    expect(
      demoSecretsIamResponse("/api/v0/secrets-iam/posture-summary", new URLSearchParams()),
    ).toEqual({
      ok: false,
      capability: "secrets_iam.posture_summary.read",
      detail: "scope_id is required",
    });

    expect(
      demoSecretsIamResponse(
        "/api/v0/secrets-iam/identity-trust-chains",
        new URLSearchParams("scope_id=scope-prod"),
      ),
    ).toEqual({
      ok: false,
      capability: "secrets_iam.identity_trust_chains.list",
      detail: "limit is required",
    });

    expect(
      demoSecretsIamResponse(
        "/api/v0/secrets-iam/identity-trust-chains",
        new URLSearchParams("scope_id=scope-prod&limit=201"),
      ),
    ).toEqual({
      ok: false,
      capability: "secrets_iam.identity_trust_chains.list",
      detail: "limit must be between 1 and 200",
    });

    expect(
      demoSecretsIamResponse(
        "/api/v0/secrets-iam/secret-access-paths",
        new URLSearchParams("limit=25"),
      ),
    ).toEqual({
      ok: false,
      capability: "secrets_iam.secret_access_paths.list",
      detail: "scope_id, path_id, chain_id, or vault_mount_join_key is required",
    });

    expect(
      demoSecretsIamResponse(
        "/api/v0/secrets-iam/privilege-posture-observations",
        new URLSearchParams("limit=25"),
      ),
    ).toEqual({
      ok: false,
      capability: "secrets_iam.privilege_posture_observations.list",
      detail: "scope_id or observation_id is required",
    });

    expect(
      demoSecretsIamResponse("/api/v0/secrets-iam/posture-gaps", new URLSearchParams("limit=25")),
    ).toEqual({
      ok: false,
      capability: "secrets_iam.posture_gaps.list",
      detail: "scope_id, gap_id, or service_account_join_key is required",
    });

    expect(demoSecretsIamResponse("/api/v0/secrets-iam/unknown", new URLSearchParams())).toBeNull();
  });
});
