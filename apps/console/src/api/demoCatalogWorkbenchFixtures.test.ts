// api/demoCatalogWorkbenchFixtures.test.ts
import { describe, expect, it } from "vitest";

import {
  demoCatalogCorrelationsResponse,
  demoCodeownersOwnershipResponse,
} from "./demoCatalogWorkbenchFixtures";
import { demoResponse } from "./demoRouter";

describe("demoCatalogWorkbenchFixtures", () => {
  it("enforces Go-exact validation errors for /api/v0/service-catalog/correlations", () => {
    expect(demoCatalogCorrelationsResponse(new URLSearchParams())).toEqual({
      capability: "service_catalog.correlations.list",
      detail: "limit is required",
      ok: false,
    });

    expect(
      demoCatalogCorrelationsResponse(new URLSearchParams({ limit: "201", repository_id: "x" })),
    ).toEqual({
      capability: "service_catalog.correlations.list",
      detail: "limit must be between 1 and 200",
      ok: false,
    });

    expect(demoCatalogCorrelationsResponse(new URLSearchParams({ limit: "25" }))).toEqual({
      capability: "service_catalog.correlations.list",
      detail:
        "scope_id, entity_ref, repository_id, service_id, workload_id, or owner_ref is required",
      ok: false,
    });
  });

  it("supports keyset cursor pagination and repository vs owner evidence_summary states", () => {
    const page1 = demoCatalogCorrelationsResponse(
      new URLSearchParams({ limit: "1", owner_ref: "group:default/payments-core" }),
    );
    expect(page1.ok).toBe(true);
    if (!page1.ok) return;
    expect(page1.data.count).toBe(1);
    expect(page1.data.truncated).toBe(true);
    const localEv = (page1.data.evidence_summary as Record<string, Record<string, unknown>>)
      .local_descriptors;
    expect(localEv?.state).toBe("not_checked");

    const cursor = (page1.data.next_cursor as { after_correlation_id: string })
      .after_correlation_id;
    const page2 = demoCatalogCorrelationsResponse(
      new URLSearchParams({
        after_correlation_id: cursor,
        limit: "1",
        owner_ref: "group:default/payments-core",
      }),
    );
    expect(page2.ok).toBe(true);
    if (!page2.ok) return;
    expect((page2.data.correlations as { correlation_id: string }[])[0]?.correlation_id).not.toBe(
      cursor,
    );

    const repoScoped = demoCatalogCorrelationsResponse(
      new URLSearchParams({ limit: "10", repository_id: "repository:checkout-service" }),
    );
    expect(repoScoped.ok).toBe(true);
    if (!repoScoped.ok) return;
    const repoLocalEv = (
      repoScoped.data.evidence_summary as Record<string, Record<string, unknown>>
    ).local_descriptors;
    expect(repoLocalEv?.state).toBe("present");
    const repoExtEv = (repoScoped.data.evidence_summary as Record<string, Record<string, unknown>>)
      .external_catalog_confirmation;
    expect(repoExtEv?.state).toBe("present");

    // Go-exact outcome=unresolved & drift_status=matches filters + missing_evidence suppression
    const unresolved = demoCatalogCorrelationsResponse(
      new URLSearchParams({
        limit: "10",
        outcome: "unresolved",
        repository_id: "repository:checkout-service",
      }),
    );
    expect(unresolved.ok).toBe(true);
    if (unresolved.ok) {
      expect(unresolved.data.count).toBe(1);
    }

    const matchesOnly = demoCatalogCorrelationsResponse(
      new URLSearchParams({
        drift_status: "matches",
        limit: "10",
        repository_id: "repository:checkout-service",
      }),
    );
    expect(matchesOnly.ok).toBe(true);
    if (matchesOnly.ok) {
      expect(matchesOnly.data.count).toBe(1);
    }

    const emptyFiltered = demoCatalogCorrelationsResponse(
      new URLSearchParams({
        drift_status: "rejected",
        limit: "10",
        repository_id: "repository:checkout-service",
      }),
    );
    expect(emptyFiltered.ok).toBe(true);
    if (emptyFiltered.ok) {
      expect(emptyFiltered.data.missing_evidence).toBeUndefined();
    }

    const emptyUnfiltered = demoCatalogCorrelationsResponse(
      new URLSearchParams({ limit: "10", repository_id: "repository:no-such-repo" }),
    );
    expect(emptyUnfiltered.ok).toBe(true);
    if (emptyUnfiltered.ok) {
      expect(emptyUnfiltered.data.missing_evidence).toEqual([
        {
          class: "repository_service_catalog_correlation",
          reason:
            "repository-scoped service catalog correlation evidence missing after repository selector resolution",
        },
      ]);
    }
  });

  it("enforces Go-exact validation errors for /api/v0/codeowners/ownership bulk and single-repo modes", () => {
    expect(demoCodeownersOwnershipResponse(new URLSearchParams({ limit: "0" }))).toEqual({
      capability: "codeowners.ownership.list",
      detail: "limit must be between 1 and 200",
      ok: false,
    });

    expect(
      demoCodeownersOwnershipResponse(
        new URLSearchParams({ owner_ref: "@a", repository_id: "repository:checkout-service" }),
      ),
    ).toEqual({
      capability: "codeowners.ownership.list",
      detail:
        "repository_id cannot be combined with repository_ids, owner_ref, or after_repository_id",
      ok: false,
    });

    expect(
      demoCodeownersOwnershipResponse(
        new URLSearchParams({
          after_order_index: "0",
          repository_id: "repository:checkout-service",
        }),
      ),
    ).toEqual({
      capability: "codeowners.ownership.list",
      detail: "after_order_index, after_pattern, and after_ref must be provided together",
      ok: false,
    });

    expect(
      demoCodeownersOwnershipResponse(
        new URLSearchParams({
          after_order_index: "-1",
          after_pattern: "*",
          after_ref: "@a",
          repository_id: "repository:checkout-service",
        }),
      ),
    ).toEqual({
      capability: "codeowners.ownership.list",
      detail: "after_order_index must be a non-negative integer",
      ok: false,
    });

    expect(
      demoCodeownersOwnershipResponse(new URLSearchParams({ after_order_index: "0" })),
    ).toEqual({
      capability: "codeowners.ownership.list",
      detail: "after_order_index, after_pattern, and after_ref require repository_id",
      ok: false,
    });

    const tooMany = Array.from({ length: 101 }, (_, i) => `repository:r-${i}`).join(",");
    expect(
      demoCodeownersOwnershipResponse(new URLSearchParams({ repository_ids: tooMany })),
    ).toEqual({
      capability: "codeowners.ownership.list",
      detail: "repository_ids must contain at most 100 repositories",
      ok: false,
    });
  });

  it("returns effective_owner precedence and 3-part rule cursors via demoRouter", async () => {
    const bulkRes = await demoResponse(
      "/api/v0/codeowners/ownership",
      "GET",
      new URLSearchParams({ limit: "2" }),
      undefined,
    );
    expect(bulkRes?.error).toBeUndefined();
    const bulkData = bulkRes?.data as Record<string, unknown>;
    expect(bulkData.count).toBe(2);
    expect(bulkData.truncated).toBe(true);

    const singleRes = await demoResponse(
      "/api/v0/codeowners/ownership",
      "GET",
      new URLSearchParams({ limit: "2", repository_id: "repository:checkout-service" }),
      undefined,
    );
    expect(singleRes?.error).toBeUndefined();
    const singleData = singleRes?.data as Record<string, unknown>;
    expect(singleData.effective_owner).toEqual({
      owner_ref: "group:default/payments-core",
      source: "service_catalog",
    });
    expect(singleData.truncated).toBe(true);
    const nextCursor = singleData.next_cursor as {
      after_order_index: number;
      after_pattern: string;
      after_ref: string;
    };

    const page2 = await demoResponse(
      "/api/v0/codeowners/ownership",
      "GET",
      new URLSearchParams({
        after_order_index: String(nextCursor.after_order_index),
        after_pattern: nextCursor.after_pattern,
        after_ref: nextCursor.after_ref,
        limit: "2",
        repository_id: "repository:checkout-service",
      }),
      undefined,
    );
    const page2Data = page2?.data as Record<string, unknown>;
    expect(page2Data.count).toBe(2);
    expect(page2Data.truncated).toBe(false);
  });
});
