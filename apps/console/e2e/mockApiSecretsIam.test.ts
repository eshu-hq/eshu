import { describe, expect, it } from "vitest";

import { EshuApiClient } from "../src/api/client";
import {
  loadSecretsIamPostureGapsPage,
  loadSecretsIamPostureSummary,
  loadSecretsIamPrivilegeObservationsPage,
  loadSecretsIamSecretAccessPathsPage,
  loadSecretsIamTrustChainsPage,
} from "../src/api/secretsIam";
import { inspectionRequest } from "../src/test/inspectionRequest";
import { secretsIamMockResponse } from "./mockApiSecretsIam.ts";

function mockClient(): EshuApiClient {
  return new EshuApiClient({
    baseUrl: "http://mock.test",
    fetcher: async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
      const req = inspectionRequest(input, init);
      const url = new URL(req.url);
      const result = secretsIamMockResponse(url.pathname, req.method, url.searchParams);
      if (result === null) {
        return Response.json(
          { detail: `unmocked ${url.pathname}`, error: "Not Found" },
          { status: 404 },
        );
      }
      return Response.json(result.body, { status: result.status });
    },
  });
}

describe("secretsIamMockResponse", () => {
  it("ignores non-GET methods and unrelated paths", () => {
    expect(
      secretsIamMockResponse(
        "/api/v0/secrets-iam/posture-summary",
        "POST",
        new URLSearchParams("scope_id=scope-prod"),
      ),
    ).toBeNull();
    expect(secretsIamMockResponse("/api/v0/other/route", "GET", new URLSearchParams())).toBeNull();
  });

  it("serves posture-summary with hybrid truth when S3 grants exist and semantic_facts otherwise", async () => {
    const client = mockClient();
    const prod = await loadSecretsIamPostureSummary(client, "scope-prod");
    expect(prod.truth?.basis).toBe("hybrid");
    expect(prod.truth?.capability).toBe("secrets_iam.posture_summary.read");
    expect(prod.data.s3ExternalPrincipalGrantPosture?.totalGrants).toBe(4);
    expect(prod.data.s3ExternalPrincipalGrantPosture?.publicGrants).toBe(1);

    const other = await loadSecretsIamPostureSummary(client, "scope-other");
    expect(other.truth?.basis).toBe("semantic_facts");
    expect(other.data.s3ExternalPrincipalGrantPosture).toBeNull();
    expect(other.data.identityTrustChainsByState).toEqual([]);
  });

  it("pages trust chains, access paths, privilege observations, and posture gaps with exact case-sensitive filters", async () => {
    const client = mockClient();

    const p1 = await loadSecretsIamTrustChainsPage(client, { scopeId: "scope-prod", limit: 2 });
    expect(p1.data.chains.map((r) => r.chainId)).toEqual(["chain:001", "chain:002"]);
    expect(p1.data.chains[0]?.vaultRoleJoinKey).toBe("vault:role/checkout-prod");
    expect(p1.data.truncated).toBe(true);
    expect(p1.data.nextCursor?.afterChainId).toBe("chain:002");

    const p2 = await loadSecretsIamTrustChainsPage(client, {
      scopeId: "scope-prod",
      limit: 2,
      afterChainId: p1.data.nextCursor?.afterChainId,
    });
    expect(p2.data.chains.map((r) => r.chainId)).toEqual(["chain:003"]);
    expect(p2.data.truncated).toBe(false);

    const exactStateMiss = await loadSecretsIamTrustChainsPage(client, {
      scopeId: "scope-prod",
      state: "EXACT",
      limit: 25,
    });
    expect(exactStateMiss.data.chains).toEqual([]);

    const paths = await loadSecretsIamSecretAccessPathsPage(client, {
      scopeId: "scope-prod",
      chainId: "chain:001",
      limit: 25,
    });
    expect(paths.data.paths.map((r) => r.pathId)).toEqual(["path:001", "path:002"]);

    const privs = await loadSecretsIamPrivilegeObservationsPage(client, {
      scopeId: "scope-prod",
      riskType: "wildcard_action",
      limit: 25,
    });
    expect(privs.data.observations.map((r) => r.observationId)).toEqual(["obs:001"]);

    const gaps = await loadSecretsIamPostureGapsPage(client, {
      scopeId: "scope-prod",
      gapType: "permission_hidden",
      limit: 25,
    });
    expect(gaps.data.gaps.map((r) => r.gapId)).toEqual(["gap:002"]);
  });

  it("returns Go-parity plain 400 WriteError responses preserved by EshuApiClient", async () => {
    const client = mockClient();

    await expect(loadSecretsIamPostureSummary(client, "")).rejects.toThrow("scope_id is required");

    expect(
      secretsIamMockResponse(
        "/api/v0/secrets-iam/identity-trust-chains",
        "GET",
        new URLSearchParams("scope_id=scope-prod"),
      ),
    ).toEqual({
      status: 400,
      body: { error: "Bad Request", detail: "limit is required" },
    });

    expect(
      secretsIamMockResponse(
        "/api/v0/secrets-iam/identity-trust-chains",
        "GET",
        new URLSearchParams("scope_id=scope-prod&limit=0"),
      ),
    ).toEqual({
      status: 400,
      body: { error: "Bad Request", detail: "limit must be between 1 and 200" },
    });

    await expect(loadSecretsIamTrustChainsPage(client, { limit: 25 })).rejects.toThrow(
      "scope_id, chain_id, workload_object_id, service_account_join_key, or iam_role_fingerprint is required",
    );
    await expect(loadSecretsIamSecretAccessPathsPage(client, { limit: 25 })).rejects.toThrow(
      "scope_id, path_id, chain_id, or vault_mount_join_key is required",
    );
    await expect(loadSecretsIamPrivilegeObservationsPage(client, { limit: 25 })).rejects.toThrow(
      "scope_id or observation_id is required",
    );
    await expect(loadSecretsIamPostureGapsPage(client, { limit: 25 })).rejects.toThrow(
      "scope_id, gap_id, or service_account_join_key is required",
    );
  });
});
