// e2e/mockApiCatalogWorkbench.test.ts
import { describe, expect, it } from "vitest";

import {
  buildCatalogCorrelationsResponse,
  buildCodeownersOwnershipResponse,
} from "./mockApiCatalogWorkbench.ts";

describe("mockApiCatalogWorkbench", () => {
  it("validates required limit and scope on service-catalog correlations", () => {
    expect(buildCatalogCorrelationsResponse(new URLSearchParams())).toEqual({
      capability: "service_catalog.correlations.list",
      error: "limit is required",
      status: 400,
    });
    expect(buildCatalogCorrelationsResponse(new URLSearchParams({ limit: "10" }))).toEqual({
      capability: "service_catalog.correlations.list",
      error:
        "scope_id, entity_ref, repository_id, service_id, workload_id, or owner_ref is required",
      status: 400,
    });

    const ok = buildCatalogCorrelationsResponse(
      new URLSearchParams({ limit: "10", repository_id: "repository:checkout-service" }),
    );
    expect(ok.status).toBe(200);
    if (ok.status !== 200) return;
    expect(ok.data.count).toBe(3);
    expect((ok.data.pagination as Record<string, unknown>).total_count_accuracy).toBe(
      "lower_bound",
    );
    expect(
      (ok.data.evidence_summary as Record<string, Record<string, unknown>>)
        .external_catalog_confirmation?.state,
    ).toBe("present");

    const unresolved = buildCatalogCorrelationsResponse(
      new URLSearchParams({
        limit: "10",
        outcome: "unresolved",
        repository_id: "repository:checkout-service",
      }),
    );
    expect(unresolved.status).toBe(200);
    if (unresolved.status === 200) expect(unresolved.data.count).toBe(1);

    const matches = buildCatalogCorrelationsResponse(
      new URLSearchParams({
        drift_status: "matches",
        limit: "10",
        repository_id: "repository:checkout-service",
      }),
    );
    expect(matches.status).toBe(200);
    if (matches.status === 200) expect(matches.data.count).toBe(1);
  });

  it("enforces Go-exact bulk/single-repo CODEOWNERS mode separation and cursors", () => {
    expect(
      buildCodeownersOwnershipResponse(
        new URLSearchParams({ owner_ref: "@a", repository_id: "repository:checkout-service" }),
      ),
    ).toEqual({
      capability: "codeowners.ownership.list",
      error:
        "repository_id cannot be combined with repository_ids, owner_ref, or after_repository_id",
      status: 400,
    });

    expect(
      buildCodeownersOwnershipResponse(new URLSearchParams({ after_order_index: "0" })),
    ).toEqual({
      capability: "codeowners.ownership.list",
      error: "after_order_index, after_pattern, and after_ref require repository_id",
      status: 400,
    });

    const bulk = buildCodeownersOwnershipResponse(new URLSearchParams({ limit: "2" }));
    expect(bulk.status).toBe(200);
    if (bulk.status !== 200) return;
    expect(bulk.data.truncated).toBe(true);

    const single = buildCodeownersOwnershipResponse(
      new URLSearchParams({ limit: "2", repository_id: "repository:checkout-service" }),
    );
    expect(single.status).toBe(200);
    if (single.status !== 200) return;
    expect(single.data.effective_owner).toEqual({
      owner_ref: "group:default/payments-core",
      source: "service_catalog",
    });
    expect(single.data.truncated).toBe(true);
  });
});
