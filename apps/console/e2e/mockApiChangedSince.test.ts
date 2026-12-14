// e2e/mockApiChangedSince.test.ts
// Contract tests verifying the wire-faithful Changed Since Playwright mock
// builders match Go's validation, pagination, truncation, and unavailable shapes.

import type { Route } from "playwright";
import { describe, expect, it, vi } from "vitest";

import {
  buildGenerationLifecycleMockResponse,
  buildRepositoryChangedSinceMockResponse,
  buildServiceChangedSinceMockResponse,
  handleChangedSinceRoute,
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
      expect((page1.data.pagination as { total_count_accuracy: string }).total_count_accuracy).toBe(
        "lower_bound",
      );
    }

    const page2 = buildGenerationLifecycleMockResponse(
      new URLSearchParams({ limit: "10", offset: "10", repository: "repository:checkout-service" }),
    );
    expect(page2.ok).toBe(true);
    if (page2.ok) {
      expect(page2.data.count).toBe(2);
      expect(page2.data.truncated).toBe(false);
      expect(page2.data.next_offset).toBeUndefined();
      expect((page2.data.pagination as { total_count_accuracy: string }).total_count_accuracy).toBe(
        "exact",
      );
    }

    expect(
      buildGenerationLifecycleMockResponse(
        new URLSearchParams({ repository: "repository:does-not-exist" }),
      ),
    ).toMatchObject({ code: "scope_not_found", ok: false, status: 404 });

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
      const categoryNames = (page1.data.categories as readonly { category: string }[]).map(
        (cat) => cat.category,
      );
      expect(categoryNames).toEqual(["files", "content_entities", "facts"]);
    }

    // Small sample_limit marks every category bucket truncated when count > sample.length.
    const smallLimit = buildRepositoryChangedSinceMockResponse(
      new URLSearchParams({
        repository: "repository:checkout-service",
        sample_limit: "1",
        since_generation_id: "gen-checkout-011",
      }),
    );
    expect(smallLimit.ok).toBe(true);
    if (smallLimit.ok) {
      const filesCat = (
        smallLimit.data.categories as readonly {
          category: string;
          counts: Record<string, number>;
          samples: Record<string, readonly unknown[]>;
          truncated: Record<string, boolean>;
        }[]
      ).find((cat) => cat.category === "files");
      expect(filesCat).toBeDefined();
      for (const verdict of ["added", "updated", "unchanged", "retired", "superseded"]) {
        if ((filesCat?.counts[verdict] ?? 0) > (filesCat?.samples[verdict]?.length ?? 0)) {
          expect(filesCat?.truncated[verdict]).toBe(true);
        }
      }
    }

    expect(
      buildRepositoryChangedSinceMockResponse(
        new URLSearchParams({
          repository: "repository:does-not-exist",
          since_generation_id: "gen-1",
        }),
      ),
    ).toMatchObject({ code: "scope_not_found", ok: false, status: 404 });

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

  it("paginates service changed-since responses, returns 404 on unknown service_id, and supports 409 ambiguous", () => {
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
    expect(
      buildServiceChangedSinceMockResponse(
        new URLSearchParams({
          service_id: "totally-unknown-service",
          since_generation_id: "svc-gen-1",
        }),
      ),
    ).toMatchObject({
      code: "service_not_found",
      ok: false,
      status: 404,
    });
    expect(
      buildServiceChangedSinceMockResponse(
        new URLSearchParams({
          service_id: "service:ambiguous-checkout",
          since_generation_id: "svc-gen-1",
        }),
      ),
    ).toMatchObject({
      code: "ambiguous",
      details: {
        scope_ids: [
          "git-repository-scope:sample/checkout-service",
          "git-repository-scope:sample/checkout-legacy",
        ],
        truncated: false,
      },
      ok: false,
      status: 409,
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
      const categoryNames = (page1.data.categories as readonly { category: string }[]).map(
        (cat) => cat.category,
      );
      expect(categoryNames).toEqual([
        "ownership",
        "deployment",
        "runtime",
        "dependencies",
        "docs",
        "incidents",
        "vulnerabilities",
      ]);
    }
  });

  it("writes plain Go WriteError JSON on 400 and envelope JSON on 404/409 in handleChangedSinceRoute", async () => {
    const fulfill = vi.fn(
      async (_response: { body: string; contentType: string; status: number }) => undefined,
    );
    const route = { fulfill } as unknown as Route;

    const handled400 = await handleChangedSinceRoute(
      route,
      "/api/v0/freshness/changed-since",
      "GET",
      new URLSearchParams(),
    );
    expect(handled400).toBe(true);
    expect(fulfill).toHaveBeenLastCalledWith({
      body: JSON.stringify({ detail: "scope_id or repository is required", error: "Bad Request" }),
      contentType: "application/json",
      status: 400,
    });

    const handled404 = await handleChangedSinceRoute(
      route,
      "/api/v0/freshness/services/changed-since",
      "GET",
      new URLSearchParams({ service_id: "unknown-svc", since_generation_id: "svc-1" }),
    );
    expect(handled404).toBe(true);
    const call404 = fulfill.mock.calls.at(-1)?.[0];
    expect(call404?.status).toBe(404);
    expect(JSON.parse(call404?.body ?? "")).toMatchObject({
      data: null,
      error: { code: "service_not_found" },
      truth: null,
    });

    const handled409 = await handleChangedSinceRoute(
      route,
      "/api/v0/freshness/services/changed-since",
      "GET",
      new URLSearchParams({
        service_id: "service:ambiguous-checkout",
        since_generation_id: "svc-1",
      }),
    );
    expect(handled409).toBe(true);
    const call409 = fulfill.mock.calls.at(-1)?.[0];
    expect(call409?.status).toBe(409);
    expect(JSON.parse(call409?.body ?? "")).toMatchObject({
      data: null,
      error: {
        code: "ambiguous",
        details: {
          scope_ids: [
            "git-repository-scope:sample/checkout-service",
            "git-repository-scope:sample/checkout-legacy",
          ],
          truncated: false,
        },
      },
      truth: null,
    });
  });
});
