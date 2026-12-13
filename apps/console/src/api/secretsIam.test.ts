import { EshuApiClient, type EshuFetcher } from "./client";
import {
  loadSecretsIamPostureGapsPage,
  loadSecretsIamPostureSummary,
  loadSecretsIamPrivilegeObservationsPage,
  loadSecretsIamSecretAccessPathsPage,
  loadSecretsIamTrustChainsPage,
} from "./secretsIam";

function routeResponse(
  path: string,
  options?: { readonly withGrants?: boolean; readonly failChains?: boolean },
) {
  if (path.includes("/identity-trust-chains") && options?.failChains) {
    return {
      data: null,
      error: {
        code: "unsupported_capability",
        message: "identity trust chains require local-authoritative profile",
      },
      truth: null,
    };
  }
  if (path.includes("/posture-summary")) {
    return {
      data: summaryPayload(options?.withGrants === true),
      error: null,
      truth: truthEnvelope(
        "secrets_iam.posture_summary.read",
        options?.withGrants ? "hybrid" : "semantic_facts",
      ),
    };
  }
  if (path.includes("/identity-trust-chains")) {
    return {
      data: trustChainsPayload(),
      error: null,
      truth: truthEnvelope("secrets_iam.identity_trust_chains.list"),
    };
  }
  if (path.includes("/privilege-posture-observations")) {
    return {
      data: privilegePayload(),
      error: null,
      truth: truthEnvelope("secrets_iam.privilege_posture_observations.list"),
    };
  }
  if (path.includes("/secret-access-paths")) {
    return {
      data: accessPathsPayload(),
      error: null,
      truth: truthEnvelope("secrets_iam.secret_access_paths.list"),
    };
  }
  return {
    data: gapsPayload(),
    error: null,
    truth: truthEnvelope("secrets_iam.posture_gaps.list"),
  };
}

describe("secrets IAM adapter", () => {
  it("normalizes summary S3 grants, trust chain vault_role_join_key, and clamps limit to 200", async () => {
    const get = vi.fn(async (path: string) => routeResponse(path, { withGrants: true }));
    const client = { get } as unknown as EshuApiClient;

    const summary = await loadSecretsIamPostureSummary(client, "scope-prod");
    expect(summary.truth?.basis).toBe("hybrid");
    expect(summary.data.s3ExternalPrincipalGrantPosture).toEqual({
      totalGrants: 4,
      publicGrants: 1,
      crossAccountGrants: 2,
      servicePrincipalGrants: 1,
      grantsByOutcome: [{ bucket: "allow_public", count: 1 }],
      grantsByResolutionMode: [{ bucket: "exact_bucket_policy", count: 4 }],
    });

    const chains = await loadSecretsIamTrustChainsPage(client, {
      limit: 500,
      scopeId: "scope-prod",
      state: "partial",
    });
    expect(get.mock.calls.map(([path]) => path)).toEqual([
      "/api/v0/secrets-iam/posture-summary?scope_id=scope-prod",
      "/api/v0/secrets-iam/identity-trust-chains?scope_id=scope-prod&limit=200&state=partial",
    ]);
    expect(chains.data.nextCursor?.afterChainId).toBe("chain-2");
    expect(chains.data.chains[0]?.vaultRoleJoinKey).toBe("vault:role/payments-prod");

    const paths = await loadSecretsIamSecretAccessPathsPage(client, { scopeId: "scope-prod" });
    expect(paths.data.paths[0]?.capabilities).toEqual(["read", "list"]);
  });

  it("omits s3ExternalPrincipalGrantPosture when backend leaves it unset", async () => {
    const client = {
      get: vi.fn(async (path: string) => routeResponse(path)),
    } as unknown as EshuApiClient;

    const page = await loadSecretsIamPostureSummary(client, "scope-prod");
    expect(page.data.s3ExternalPrincipalGrantPosture).toBeNull();
  });

  it("forwards all Go filters, keyset cursors, and AbortSignal on single-endpoint loaders", async () => {
    const calls: { readonly path: string; readonly hasSignal: boolean }[] = [];
    const get = vi.fn(async (path: string, opts?: { readonly signal?: AbortSignal }) => {
      calls.push({ path, hasSignal: opts?.signal !== undefined });
      return routeResponse(path);
    });
    const client = { get } as unknown as EshuApiClient;
    const ac = new AbortController();

    await loadSecretsIamTrustChainsPage(
      client,
      {
        scopeId: "scope-prod",
        limit: 10,
        state: "partial",
        chainId: "chain-1",
        workloadObjectId: "workload:payments-api",
        serviceAccountJoinKey: "sa:payments",
        iamRoleFingerprint: "iam:fp-1",
        afterChainId: "chain-0",
      },
      { signal: ac.signal },
    );
    await loadSecretsIamSecretAccessPathsPage(
      client,
      {
        scopeId: "scope-prod",
        limit: 15,
        state: "exact",
        pathId: "path-1",
        chainId: "chain-1",
        vaultMountJoinKey: "vault:auth/k8s",
        afterPathId: "path-0",
      },
      { signal: ac.signal },
    );
    await loadSecretsIamPrivilegeObservationsPage(
      client,
      {
        scopeId: "scope-prod",
        limit: 20,
        state: "partial",
        observationId: "obs-1",
        riskType: "broad_role",
        severity: "high",
        afterObservationId: "obs-0",
      },
      { signal: ac.signal },
    );
    await loadSecretsIamPostureGapsPage(
      client,
      {
        scopeId: "scope-prod",
        limit: 30,
        state: "unresolved",
        gapId: "gap-1",
        gapType: "missing_evidence",
        serviceAccountJoinKey: "sa:payments",
        afterGapId: "gap-0",
      },
      { signal: ac.signal },
    );

    expect(calls.every((c) => c.hasSignal)).toBe(true);
    expect(calls.map((c) => c.path)).toEqual([
      "/api/v0/secrets-iam/identity-trust-chains?scope_id=scope-prod&limit=10&state=partial&chain_id=chain-1&workload_object_id=workload%3Apayments-api&service_account_join_key=sa%3Apayments&iam_role_fingerprint=iam%3Afp-1&after_chain_id=chain-0",
      "/api/v0/secrets-iam/secret-access-paths?scope_id=scope-prod&limit=15&state=exact&path_id=path-1&chain_id=chain-1&vault_mount_join_key=vault%3Aauth%2Fk8s&after_path_id=path-0",
      "/api/v0/secrets-iam/privilege-posture-observations?scope_id=scope-prod&limit=20&state=partial&observation_id=obs-1&risk_type=broad_role&severity=high&after_observation_id=obs-0",
      "/api/v0/secrets-iam/posture-gaps?scope_id=scope-prod&limit=30&state=unresolved&gap_id=gap-1&gap_type=missing_evidence&service_account_join_key=sa%3Apayments&after_gap_id=gap-0",
    ]);
  });

  it("rethrows caller AbortError raw but converts TimeoutError to an Error message", async () => {
    const ac = new AbortController();
    const abortErr = new DOMException("aborted", "AbortError");
    ac.abort(abortErr);
    const abortClient = {
      get: vi.fn(async () => {
        throw abortErr;
      }),
    } as unknown as EshuApiClient;

    await expect(
      loadSecretsIamPostureSummary(abortClient, "scope-prod", { signal: ac.signal }),
    ).rejects.toBe(abortErr);

    const timeoutClient = {
      get: vi.fn(async () => {
        throw new DOMException("signal timed out", "TimeoutError");
      }),
    } as unknown as EshuApiClient;

    await expect(
      loadSecretsIamPostureSummary(timeoutClient, "scope-prod", {
        signal: new AbortController().signal,
      }),
    ).rejects.toThrow("signal timed out");
  });

  it("preserves structured non-2xx contract errors from the real API client", async () => {
    const fetcher: EshuFetcher = async (input: RequestInfo | URL): Promise<Response> => {
      const path = new URL(new Request(input).url).pathname;
      const body = routeResponse(path, { failChains: true });
      return Response.json(body, { status: path.includes("/identity-trust-chains") ? 501 : 200 });
    };
    const client = new EshuApiClient({ baseUrl: "/eshu-api/", fetcher });

    await expect(loadSecretsIamTrustChainsPage(client, { scopeId: "scope-prod" })).rejects.toThrow(
      "unsupported_capability: identity trust chains require local-authoritative profile",
    );
  });
});

function truthEnvelope(capability: string, basis = "semantic_facts") {
  return {
    basis,
    capability,
    freshness: { state: "fresh" },
    level: "exact",
    profile: "local_authoritative",
  };
}

function summaryPayload(withGrants: boolean): Record<string, unknown> {
  return {
    scope_id: "scope-prod",
    summary: {
      identity_trust_chains_by_state: [
        { bucket: "exact", count: 3 },
        { bucket: "partial", count: 1 },
      ],
      posture_gaps_by_gap_type: [{ bucket: "missing_evidence", count: 2 }],
      privilege_observations_by_risk_type: [{ bucket: "broad_role", count: 2 }],
      privilege_observations_by_severity: [{ bucket: "high", count: 1 }],
      secret_access_paths_by_state: [{ bucket: "exact", count: 2 }],
      ...(withGrants
        ? {
            s3_external_principal_grant_posture: {
              total_grants: 4,
              public_grants: 1,
              cross_account_grants: 2,
              service_principal_grants: 1,
              grants_by_outcome: [{ bucket: "allow_public", count: 1 }],
              grants_by_resolution_mode: [{ bucket: "exact_bucket_policy", count: 4 }],
            },
          }
        : {}),
    },
  };
}

function trustChainsPayload(): Record<string, unknown> {
  return {
    count: 2,
    identity_trust_chains: [
      {
        chain_id: "chain-1",
        confidence: "high",
        iam_role_fingerprint: "iam-role:fingerprint-1",
        missing_evidence: ["external_id"],
        service_account_join_key: "service-account:join-1",
        source_generations: ["generation:41"],
        source_scopes: ["scope-prod"],
        state: "partial",
        vault_mount_join_key: "vault-mount:join-1",
        vault_policy_join_keys: ["vault-policy:join-1"],
        vault_role_join_key: "vault:role/payments-prod",
        workload_kind: "kubernetes",
        workload_object_id: "workload:payments-api",
      },
    ],
    limit: 200,
    next_cursor: { after_chain_id: "chain-2" },
    truncated: true,
  };
}

function privilegePayload(): Record<string, unknown> {
  return {
    count: 1,
    limit: 200,
    privilege_posture_observations: [
      {
        confidence: "medium",
        evidence_fact_ids: ["fact:privilege-1"],
        observation_id: "observation-1",
        reason: "broad role grant requires owner review",
        risk_type: "broad_role",
        severity: "high",
        state: "partial",
        subject_fingerprint: "subject:fingerprint-1",
      },
    ],
    truncated: false,
  };
}

function accessPathsPayload(): Record<string, unknown> {
  return {
    count: 1,
    limit: 200,
    secret_access_paths: [
      {
        capabilities: ["read", "list"],
        chain_id: "chain-1",
        confidence: "high",
        evidence_fact_ids: ["fact:path-1"],
        kv_path_fingerprint: "kv:fingerprint-1",
        path_id: "path-1",
        state: "exact",
        vault_mount_join_key: "vault-mount:join-1",
        vault_policy_join_key: "vault-policy:join-1",
      },
    ],
    truncated: false,
  };
}

function gapsPayload(): Record<string, unknown> {
  return {
    count: 1,
    limit: 200,
    posture_gaps: [
      {
        evidence_fact_ids: ["fact:gap-1"],
        gap_id: "gap-1",
        gap_type: "missing_evidence",
        missing_evidence: ["external_id"],
        reason: "external trust evidence missing",
        service_account_join_key: "service-account:join-1",
        state: "unresolved",
        unsupported_layers: [],
      },
    ],
    truncated: false,
  };
}
