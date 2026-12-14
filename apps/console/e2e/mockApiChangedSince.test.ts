// e2e/mockApiChangedSince.test.ts
// Contract tests verifying the wire-faithful Changed Since Playwright mock
// builders match Go's validation, pagination, truncation, and unavailable shapes.

import { describe, expect, it } from "vitest";

import {
  buildGenerationLifecycleMockResponse,
  buildRepositoryChangedSinceMockResponse,
  buildServiceChangedSinceMockResponse,
} from "./mockApiChangedSince.ts";

describe("mockApiChangedSince", () => {
  it("paginates generation lifecycle rows and enforces Go-exact bounds", () => {
    const page1 = buildGenerationLifecycleMockResponse(
      new URLSearchParams({ limit: "10", offset: "0", repository: "repository:checkout-service" }),
    );
    expect(page1.ok).toBe(true);
    if (page1.ok) {
      expect(page1.data.count).toBe(10);
      expect(page1.data.truncated).toBe(true);
      expect(page1.data.next_offset).toBe(10);
    }

    const page2 = buildGenerationLifecycleMockResponse(
      new URLSearchParams({ limit: "10", offset: "10", repository: "repository:checkout-service" }),
    );
    expect(page2.ok).toBe(true);
    if (page2.ok) {
      expect(page2.data.count).toBe(2);
      expect(page2.data.truncated).toBe(false);
      expect(page2.data.next_offset).toBeUndefined();
    }

    expect(
      buildGenerationLifecycleMockResponse(new URLSearchParams({ limit: "501" })),
    ).toMatchObject({ detail: "limit must be between 1 and 500", ok: false, status: 400 });
    expect(
      buildGenerationLifecycleMockResponse(new URLSearchParams({ offset: "-1" })),
    ).toMatchObject({ detail: "offset must be between 0 and 10000", ok: false, status: 400 });
    expect(
      buildGenerationLifecycleMockResponse(new URLSearchParams({ status: "bogus" })),
    ).toMatchObject({
      detail: "status must be one of pending, active, superseded, completed, failed",
      ok: false,
      status: 400,
    });
  });

  it("paginates repository changed-since samples and enforces Go-exact validation", () => {
    expect(buildRepositoryChangedSinceMockResponse(new URLSearchParams())).toMatchObject({
      detail: "scope_id or repository is required",
      ok: false,
      status: 400,
    });
    expect(
      buildRepositoryChangedSinceMockResponse(
        new URLSearchParams({ repository: "repository:checkout-service", scope_id: "scope:1" }),
      ),
    ).toMatchObject({
      detail: "scope_id and repository are mutually exclusive",
      ok: false,
      status: 400,
    });
    expect(
      buildRepositoryChangedSinceMockResponse(
        new URLSearchParams({ repository: "repository:checkout-service" }),
      ),
    ).toMatchObject({
      detail: "since_generation_id or since_observed_at is required",
      ok: false,
      status: 400,
    });

    const page1 = buildRepositoryChangedSinceMockResponse(
      new URLSearchParams({
        repository: "repository:checkout-service",
        sample_limit: "25",
        since_generation_id: "gen-checkout-011",
      }),
    );
    expect(page1.ok).toBe(true);
    if (page1.ok) {
      expect(page1.data.next_offset).toBe(25);
      expect((page1.data.pagination as { has_more: boolean }).has_more).toBe(true);
    }

    const pruned = buildRepositoryChangedSinceMockResponse(
      new URLSearchParams({
        repository: "repository:checkout-service",
        since_generation_id: "gen-pruned",
      }),
    );
    expect(pruned.ok).toBe(true);
    if (pruned.ok) {
      expect(pruned.data.unavailable).toBe(true);
      expect(pruned.data.unavailable_reason).toBe("retention_expired");
    }
  });

  it("paginates service changed-since responses and enforces service_id and since_generation_id", () => {
    expect(buildServiceChangedSinceMockResponse(new URLSearchParams())).toMatchObject({
      detail: "service_id is required",
      ok: false,
      status: 400,
    });
    expect(
      buildServiceChangedSinceMockResponse(new URLSearchParams({ service_id: "checkout-service" })),
    ).toMatchObject({
      detail: "since_generation_id is required",
      ok: false,
      status: 400,
    });

    const page1 = buildServiceChangedSinceMockResponse(
      new URLSearchParams({
        sample_limit: "25",
        service_id: "checkout-service",
        since_generation_id: "svc-gen-checkout-001",
      }),
    );
    expect(page1.ok).toBe(true);
    if (page1.ok) {
      expect(page1.data.next_offset).toBe(25);
      expect(page1.data.service_id).toBe("checkout-service");
    }
  });
});
