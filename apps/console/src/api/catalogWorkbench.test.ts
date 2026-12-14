// api/catalogWorkbench.test.ts
import { describe, expect, it, vi } from "vitest";

import {
  loadCatalogCorrelationsPage,
  loadCodeownersBulkPage,
  loadCodeownersRepoRulesPage,
  normalizeCatalogCorrelationsPage,
  normalizeCodeownersBulkPage,
  normalizeCodeownersRepoRulesPage,
} from "./catalogWorkbench";
import { EshuApiHttpError, type EshuApiClient } from "./client";
import type { EshuEnvelope } from "./envelope";

function okEnvelope<T>(data: T): EshuEnvelope<T> {
  return {
    data,
    error: null,
    truth: {
      basis: "test",
      capability: "test",
      freshness: { state: "fresh" },
      level: "exact",
      profile: "production",
    },
  };
}

function makeClient(getImpl: EshuApiClient["get"]): EshuApiClient {
  return {
    baseUrl: "/eshu-api/",
    get: getImpl,
    post: vi.fn(),
    request: vi.fn(),
  } as unknown as EshuApiClient;
}

describe("catalogWorkbench API loaders", () => {
  it("loads and normalizes GET /api/v0/service-catalog/correlations with all filters and bounds", async () => {
    const get = vi.fn().mockResolvedValue(
      okEnvelope({
        correlations: [
          {
            candidate_repository_ids: ["repository:ledger-service", "repository:payments-api"],
            correlation_id: "corr:1",
            display_name: "Ledger Settlement",
            drift_kind: "ambiguous_repository",
            drift_status: "ambiguous",
            entity_ref: "component:default/ledger-settlement",
            entity_type: "service",
            evidence_fact_ids: ["fact:1"],
            lifecycle: "production",
            outcome: "ambiguous",
            owner_ref: "group:default/finance",
            provenance_only: true,
            provider: "backstage",
            reason: "multiple candidates",
            repository_id: "repository:ledger-service",
            required_anchor_keys: ["repository_url"],
            service_id: "service:ledger-service",
            tier: "tier-2",
            workload_id: "workload:ledger-service",
          },
        ],
        count: 1,
        evidence_summary: {
          external_catalog_confirmation: { count: 0, reason: "ambiguous", state: "missing" },
          local_descriptors: {
            count: 1,
            facts: [
              {
                entity_ref: "component:default/ledger-settlement",
                fact_id: "fact:1",
                fact_kind: "service_catalog_descriptor",
                provider: "backstage",
                source_uri: "catalog-info.yaml",
              },
            ],
            providers: ["backstage"],
            source_uris: ["catalog-info.yaml"],
            state: "present",
          },
        },
        limit: 200,
        missing_evidence: [{ class: "external_catalog", reason: "not synced" }],
        next_cursor: { after_correlation_id: "corr:1" },
        truncated: true,
      }),
    );

    const ac = new AbortController();
    const res = await loadCatalogCorrelationsPage(
      makeClient(get),
      {
        afterCorrelationId: "corr:0",
        driftStatus: "ambiguous",
        entityRef: "component:default/ledger-settlement",
        limit: 999,
        outcome: "ambiguous",
        ownerRef: "group:default/finance",
        provider: "backstage",
        repositoryId: "repository:ledger-service",
        scopeId: "git:repository:ledger-service",
        serviceId: "service:ledger-service",
        workloadId: "workload:ledger-service",
      },
      { signal: ac.signal },
    );

    const calledPath = get.mock.calls[0]?.[0] as string;
    const url = new URL(calledPath, "http://localhost");
    expect(url.pathname).toBe("/api/v0/service-catalog/correlations");
    expect(url.searchParams.get("limit")).toBe("200");
    expect(url.searchParams.get("repository_id")).toBe("repository:ledger-service");
    expect(url.searchParams.get("after_correlation_id")).toBe("corr:0");
    expect(url.searchParams.get("drift_status")).toBe("ambiguous");
    expect(get.mock.calls[0]?.[1]).toEqual({ signal: ac.signal });

    expect(res.data.correlations).toHaveLength(1);
    expect(res.data.correlations[0]?.provenanceOnly).toBe(true);
    expect(res.data.correlations[0]?.candidateRepositoryIds).toEqual([
      "repository:ledger-service",
      "repository:payments-api",
    ]);
    expect(res.data.nextAfterCorrelationId).toBe("corr:1");
    expect(res.data.evidenceSummary?.localDescriptors.state).toBe("present");
    expect(res.data.missingEvidence).toEqual([{ class: "external_catalog", reason: "not synced" }]);
  });

  it("loads bulk GET /api/v0/codeowners/ownership and forwards all repository_ids without silent truncation", async () => {
    const get = vi.fn().mockResolvedValue(
      okEnvelope({
        count: 1,
        limit: 50,
        next_cursor: { after_repository_id: "repository:checkout-service" },
        repositories: [
          {
            default_owners: ["@example-org/payments-core"],
            has_codeowners: true,
            path_override_owners: [
              {
                order_index: 1,
                owners: ["@example-org/sec"],
                pattern: "/infra/**",
                source_path: ".github/CODEOWNERS",
              },
            ],
            repository_id: "repository:checkout-service",
            repository_name: "checkout-service",
            rule_count: 3,
          },
        ],
        truncated: true,
      }),
    );

    const ids = Array.from({ length: 101 }, (_, i) => `repository:r-${i}`);
    const res = await loadCodeownersBulkPage(makeClient(get), {
      afterRepositoryId: "repository:a",
      limit: 0,
      ownerRef: "@example-org/payments-core",
      repositoryIds: ids,
    });

    const url = new URL(get.mock.calls[0]?.[0] as string, "http://localhost");
    expect(url.pathname).toBe("/api/v0/codeowners/ownership");
    expect(url.searchParams.get("limit")).toBe("1");
    expect(url.searchParams.get("owner_ref")).toBe("@example-org/payments-core");
    expect(url.searchParams.get("after_repository_id")).toBe("repository:a");
    expect(url.searchParams.get("repository_ids")?.split(",")).toHaveLength(101);

    expect(res.data.repositories[0]?.pathOverrideOwners).toHaveLength(1);
    expect(res.data.nextAfterRepositoryId).toBe("repository:checkout-service");
  });

  it("loads single-repo CODEOWNERS rules with 3-part keyset cursor and effective_owner precedence", async () => {
    const get = vi.fn().mockResolvedValue(
      okEnvelope({
        count: 1,
        default_owners: ["@example-org/payments-core"],
        effective_owner: { owner_ref: "group:default/payments-core", source: "service_catalog" },
        limit: 2,
        next_cursor: {
          after_order_index: 1,
          after_pattern: "/infra/**",
          after_ref: "@example-org/sec",
        },
        ownership: [
          {
            order_index: 1,
            owner_ref: "@example-org/sec",
            pattern: "/infra/**",
            source_path: ".github/CODEOWNERS",
          },
        ],
        repository_id: "repository:checkout-service",
        truncated: true,
      }),
    );

    const res = await loadCodeownersRepoRulesPage(makeClient(get), {
      cursor: {
        afterOrderIndex: 0,
        afterPattern: "*",
        afterRef: "@example-org/payments-core",
      },
      limit: 2,
      repositoryId: "repository:checkout-service",
    });

    const url = new URL(get.mock.calls[0]?.[0] as string, "http://localhost");
    expect(url.searchParams.get("repository_id")).toBe("repository:checkout-service");
    expect(url.searchParams.get("after_order_index")).toBe("0");
    expect(url.searchParams.get("after_pattern")).toBe("*");
    expect(url.searchParams.get("after_ref")).toBe("@example-org/payments-core");
    expect(res.data.effectiveOwner).toEqual({
      ownerRef: "group:default/payments-core",
      source: "service_catalog",
    });
    expect(res.data.nextCursor).toEqual({
      afterOrderIndex: 1,
      afterPattern: "/infra/**",
      afterRef: "@example-org/sec",
    });
  });

  it("rethrows AbortError verbatim and unwraps envelope/HTTP errors", async () => {
    const ac = new AbortController();
    const abortErr = new DOMException("Aborted", "AbortError");
    ac.abort();
    const abortGet = vi.fn().mockRejectedValue(abortErr);
    await expect(
      loadCodeownersBulkPage(makeClient(abortGet), {}, { signal: ac.signal }),
    ).rejects.toBe(abortErr);

    const envGet = vi.fn().mockResolvedValue({
      data: null,
      error: { code: "INVALID_REQUEST", message: "limit is required" },
      truth: null,
    });
    await expect(
      loadCatalogCorrelationsPage(makeClient(envGet), { repositoryId: "repository:x" }),
    ).rejects.toThrow("limit is required");

    const httpGet = vi
      .fn()
      .mockRejectedValue(
        new EshuApiHttpError(400, { code: "INVALID_REQUEST", message: "bad scope" }),
      );
    await expect(loadCodeownersBulkPage(makeClient(httpGet))).rejects.toThrow("bad scope");
  });

  it("clears next cursors when truncated is false", () => {
    expect(
      normalizeCatalogCorrelationsPage({
        correlations: [],
        next_cursor: { after_correlation_id: "stale" },
        truncated: false,
      }).nextAfterCorrelationId,
    ).toBeNull();
    expect(
      normalizeCodeownersBulkPage({
        next_cursor: { after_repository_id: "stale" },
        repositories: [],
        truncated: false,
      }).nextAfterRepositoryId,
    ).toBeNull();
    expect(
      normalizeCodeownersRepoRulesPage({
        next_cursor: { after_order_index: 0, after_pattern: "*", after_ref: "@a" },
        ownership: [],
        truncated: false,
      }).nextCursor,
    ).toBeNull();
  });
});
