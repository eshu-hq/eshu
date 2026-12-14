// api/demoChangedSinceFixtures.ts
// Wire-faithful synthetic responders for the 3-tab /changed-since workbench
// (#12821), matching Go handlers in go/internal/query/freshness/:
//   - GET /api/v0/freshness/generations
//   - GET /api/v0/freshness/changed-since
//   - GET /api/v0/freshness/services/changed-since

import type { ChangeClassification } from "./changedSince";
import {
  AMBIGUOUS_DEMO_SERVICE_SCOPES,
  DEMO_GENERATIONS,
  KNOWN_DEMO_SERVICE_IDS,
  repoCategorySeeds,
  serviceCategorySeeds,
  type DemoCategorySeed,
  type DemoSample,
} from "./demoChangedSinceData";

const MAX_LIFECYCLE_LIMIT = 500;
const DEFAULT_LIFECYCLE_LIMIT = 50;
const MAX_LIFECYCLE_OFFSET = 10_000;
const MAX_SAMPLE_LIMIT = 200;
const DEFAULT_SAMPLE_LIMIT = 25;
const MAX_SAMPLE_OFFSET = 10_000;

const KNOWN_STATUSES = new Set(["pending", "active", "superseded", "completed", "failed"]);
const CLASSIFICATIONS: readonly ChangeClassification[] = [
  "added",
  "updated",
  "unchanged",
  "retired",
  "superseded",
];

export type ChangedSinceFixtureVerdict =
  | {
      readonly capability: string;
      readonly data: Record<string, unknown>;
      readonly ok: true;
    }
  | {
      readonly capability: string;
      readonly code: string;
      readonly detail: string;
      readonly details?: Readonly<Record<string, unknown>>;
      readonly ok: false;
      readonly status: number;
    };

export function buildDemoGenerationLifecycleResponse(
  params: URLSearchParams,
): ChangedSinceFixtureVerdict {
  const capability = "freshness.generation_lifecycle";
  const limitResult = parseBoundedIntParam(
    params.get("limit"),
    DEFAULT_LIFECYCLE_LIMIT,
    1,
    MAX_LIFECYCLE_LIMIT,
    `limit must be between 1 and ${MAX_LIFECYCLE_LIMIT}`,
  );
  if (!limitResult.ok) return invalidArg(capability, limitResult.detail);

  const offsetResult = parseBoundedIntParam(
    params.get("offset"),
    0,
    0,
    MAX_LIFECYCLE_OFFSET,
    `offset must be between 0 and ${MAX_LIFECYCLE_OFFSET}`,
  );
  if (!offsetResult.ok) return invalidArg(capability, offsetResult.detail);

  const status = (params.get("status") ?? "").trim();
  if (status !== "" && !KNOWN_STATUSES.has(status)) {
    return invalidArg(
      capability,
      "status must be one of pending, active, superseded, completed, failed",
    );
  }

  const repository = (params.get("repository") ?? "").trim();
  const scopeId = (params.get("scope_id") ?? "").trim();
  const generationId = (params.get("generation_id") ?? "").trim();

  const matching = DEMO_GENERATIONS.filter((row) => {
    if (
      repository !== "" &&
      row.repository !== repository &&
      row.repository !== `repository:${repository}`
    ) {
      return false;
    }
    if (scopeId !== "" && row.scope_id !== scopeId) return false;
    if (generationId !== "" && row.generation_id !== generationId) return false;
    if (status !== "" && row.status !== status) return false;
    return true;
  });

  const hasScopeSelector = repository !== "" || scopeId !== "" || generationId !== "";
  if (matching.length === 0 && hasScopeSelector) {
    const code = repository !== "" || scopeId !== "" ? "scope_not_found" : "not_found";
    const detail =
      generationId !== ""
        ? `no generation lifecycle record for generation_id "${generationId}"`
        : scopeId !== ""
          ? `no generation lifecycle records for scope_id "${scopeId}"`
          : `no generation lifecycle records for repository "${repository}"`;
    return { capability, code, detail, ok: false, status: 404 };
  }

  const limit = limitResult.value;
  const offset = offsetResult.value;
  const page = matching.slice(offset, offset + limit);
  const truncated = offset + page.length < matching.length;
  const nextOffset =
    truncated && page.length > 0 && offset + page.length <= MAX_LIFECYCLE_OFFSET
      ? offset + page.length
      : undefined;

  // Match Go pagination.OffsetLowerBound (go/internal/query/pagination/pagination.go:152-166):
  // exact when not truncated and (offset == 0 || returned > 0), lower_bound otherwise.
  let totalCount = 0;
  let totalCountAccuracy: "exact" | "lower_bound" = "lower_bound";
  if (truncated && page.length > 0) {
    totalCount = offset + page.length + 1;
    totalCountAccuracy = "lower_bound";
  } else if (truncated) {
    totalCount = 0;
    totalCountAccuracy = "lower_bound";
  } else if (offset === 0 || page.length > 0) {
    totalCount = offset + page.length;
    totalCountAccuracy = "exact";
  } else {
    totalCount = 0;
    totalCountAccuracy = "lower_bound";
  }
  const totalPages = limit > 0 && totalCount > 0 ? Math.ceil(totalCount / limit) : 0;

  return {
    capability,
    data: {
      count: page.length,
      generations: page.map(({ repository: _repo, ...wire }) => wire),
      limit,
      ...(nextOffset !== undefined ? { next_offset: nextOffset } : {}),
      offset,
      pagination: {
        current_page: limit > 0 ? Math.floor(offset / limit) + 1 : 1,
        has_more: truncated,
        limit,
        mode: "offset",
        ...(nextOffset !== undefined ? { next_args: { offset: nextOffset } } : {}),
        returned: page.length,
        total_count: totalCount,
        total_count_accuracy: totalCountAccuracy,
        total_pages: totalPages,
      },
      truncated,
    },
    ok: true,
  };
}

export function buildDemoRepositoryChangedSinceResponse(
  params: URLSearchParams,
): ChangedSinceFixtureVerdict {
  const capability = "freshness.changed_since";
  const repository = (params.get("repository") ?? "").trim();
  const scopeId = (params.get("scope_id") ?? "").trim();
  if (repository !== "" && scopeId !== "") {
    return invalidArg(capability, "scope_id and repository are mutually exclusive");
  }
  if (repository === "" && scopeId === "") {
    return invalidArg(capability, "scope_id or repository is required");
  }
  const sinceGenerationId = (params.get("since_generation_id") ?? "").trim();
  const sinceObservedAt = (params.get("since_observed_at") ?? "").trim();
  if (sinceGenerationId === "" && sinceObservedAt === "") {
    return invalidArg(capability, "since_generation_id or since_observed_at is required");
  }
  const limitResult = parseBoundedIntParam(
    params.get("sample_limit"),
    DEFAULT_SAMPLE_LIMIT,
    1,
    MAX_SAMPLE_LIMIT,
    `sample_limit must be between 1 and ${MAX_SAMPLE_LIMIT}`,
  );
  if (!limitResult.ok) return invalidArg(capability, limitResult.detail);

  const offsetResult = parseBoundedIntParam(
    params.get("offset"),
    0,
    0,
    MAX_SAMPLE_OFFSET,
    `offset must be between 0 and ${MAX_SAMPLE_OFFSET}`,
  );
  if (!offsetResult.ok) return invalidArg(capability, offsetResult.detail);

  const matchedRow = DEMO_GENERATIONS.find((row) => {
    if (repository !== "") {
      return row.repository === repository || row.repository === `repository:${repository}`;
    }
    return row.scope_id === scopeId;
  });
  if (!matchedRow) {
    return {
      capability,
      code: "scope_not_found",
      detail:
        scopeId !== ""
          ? `no scope found for scope_id "${scopeId}"`
          : `no repository scope found for repository "${repository}"`,
      ok: false,
      status: 404,
    };
  }

  const resolvedRepo = matchedRow.repository;
  const resolvedScope = matchedRow.scope_id;
  const currentGen = matchedRow.current_active_generation_id;
  const resolvedSince =
    sinceGenerationId ||
    (resolvedRepo.includes("payments-api") ? "gen-payments-003" : "gen-checkout-011");

  if (resolvedSince === "gen-pruned") {
    return {
      capability,
      data: {
        categories: [],
        current_active_generation_id: "",
        offset: offsetResult.value,
        pagination: buildEmptyPagination(limitResult.value, offsetResult.value),
        repository: resolvedRepo,
        sample_limit: limitResult.value,
        scope_id: resolvedScope,
        scope_kind: "repository",
        since_generation_id: resolvedSince,
        unavailable: true,
        unavailable_reason: "retention_expired",
      },
      ok: true,
    };
  }

  const paged = paginateCategories(
    repoCategorySeeds(resolvedRepo),
    limitResult.value,
    offsetResult.value,
  );

  return {
    capability,
    data: {
      categories: paged.categories,
      current_active_generation_id: currentGen,
      current_observed_at: "2026-06-13T18:00:00Z",
      ...(paged.nextOffset !== undefined ? { next_offset: paged.nextOffset } : {}),
      offset: offsetResult.value,
      pagination: paged.pagination,
      repository: resolvedRepo,
      sample_limit: limitResult.value,
      scope_id: resolvedScope,
      scope_kind: "repository",
      since_generation_id: resolvedSince,
      since_observed_at: sinceObservedAt || "2026-06-12T18:00:00Z",
      unavailable: false,
    },
    ok: true,
  };
}

export function buildDemoServiceChangedSinceResponse(
  params: URLSearchParams,
): ChangedSinceFixtureVerdict {
  const capability = "freshness.service_changed_since";
  const serviceId = (params.get("service_id") ?? "").trim();
  if (serviceId === "") return invalidArg(capability, "service_id is required");

  const sinceGenerationId = (params.get("since_generation_id") ?? "").trim();
  if (sinceGenerationId === "") return invalidArg(capability, "since_generation_id is required");

  const limitResult = parseBoundedIntParam(
    params.get("sample_limit"),
    DEFAULT_SAMPLE_LIMIT,
    1,
    MAX_SAMPLE_LIMIT,
    `sample_limit must be between 1 and ${MAX_SAMPLE_LIMIT}`,
  );
  if (!limitResult.ok) return invalidArg(capability, limitResult.detail);

  const offsetResult = parseBoundedIntParam(
    params.get("offset"),
    0,
    0,
    MAX_SAMPLE_OFFSET,
    `offset must be between 0 and ${MAX_SAMPLE_OFFSET}`,
  );
  if (!offsetResult.ok) return invalidArg(capability, offsetResult.detail);

  if (!KNOWN_DEMO_SERVICE_IDS.has(serviceId)) {
    return {
      capability,
      code: "service_not_found",
      detail: `no service materialization lineage found for service_id "${serviceId}"`,
      ok: false,
      status: 404,
    };
  }

  const requestedScopeId = (params.get("scope_id") ?? "").trim();
  const ambiguousScopes = AMBIGUOUS_DEMO_SERVICE_SCOPES[serviceId];
  if (ambiguousScopes && requestedScopeId === "") {
    return {
      capability,
      code: "ambiguous",
      detail: `service_id "${serviceId}" has a materialization lineage in more than one ingestion scope; retry with scope_id set to one of details.scope_ids`,
      details: {
        scope_ids: ambiguousScopes,
        service_id: serviceId,
        status: "ambiguous",
        truncated: false,
      },
      ok: false,
      status: 409,
    };
  }
  if (ambiguousScopes && !ambiguousScopes.includes(requestedScopeId)) {
    return {
      capability,
      code: "service_not_found",
      detail: `no service materialization lineage found for service_id "${serviceId}"`,
      ok: false,
      status: 404,
    };
  }

  const scopeId = requestedScopeId || `git-repository-scope:sample/${serviceId}`;
  const paged = paginateCategories(
    serviceCategorySeeds(serviceId),
    limitResult.value,
    offsetResult.value,
  );

  return {
    capability,
    data: {
      categories: paged.categories,
      current_active_generation_id: `svc-gen-${serviceId}-002`,
      current_observed_at: "2026-06-13T18:05:00Z",
      ...(paged.nextOffset !== undefined ? { next_offset: paged.nextOffset } : {}),
      offset: offsetResult.value,
      pagination: paged.pagination,
      sample_limit: limitResult.value,
      scope_id: scopeId,
      service_id: serviceId,
      since_generation_id: sinceGenerationId,
      since_observed_at: "2026-06-12T18:05:00Z",
      unattributed: false,
      unavailable: false,
    },
    ok: true,
  };
}

export function demoChangedSinceResponse(
  path: string,
  params: URLSearchParams,
): ChangedSinceFixtureVerdict | null {
  if (path === "/api/v0/freshness/generations") return buildDemoGenerationLifecycleResponse(params);
  if (path === "/api/v0/freshness/changed-since") {
    return buildDemoRepositoryChangedSinceResponse(params);
  }
  if (path === "/api/v0/freshness/services/changed-since") {
    return buildDemoServiceChangedSinceResponse(params);
  }
  return null;
}

function invalidArg(capability: string, detail: string): ChangedSinceFixtureVerdict {
  return { capability, code: "invalid_argument", detail, ok: false, status: 400 };
}

function paginateCategories(
  seeds: readonly DemoCategorySeed[],
  sampleLimit: number,
  offset: number,
): {
  readonly categories: readonly Record<string, unknown>[];
  readonly nextOffset: number | undefined;
  readonly pagination: Record<string, unknown>;
} {
  let maxBucketCount = 0;
  let maxBucketReturned = 0;
  let anyTruncated = false;

  const categories = seeds.map((seed) => {
    const samples: Record<string, readonly DemoSample[]> = {};
    const truncated: Record<string, boolean> = {};

    for (const classification of CLASSIFICATIONS) {
      const full = seed.samples[classification];
      const count = seed.counts[classification];
      if (count > maxBucketCount) maxBucketCount = count;
      const slice = full.slice(offset, offset + sampleLimit);
      if (slice.length > maxBucketReturned) maxBucketReturned = slice.length;
      const effectiveTotal = Math.max(full.length, count);
      const isTrunc = offset + slice.length < effectiveTotal;
      if (isTrunc) anyTruncated = true;
      samples[classification] = slice;
      truncated[classification] = isTrunc;
    }

    return {
      category: seed.category,
      counts: seed.counts,
      samples,
      truncated,
      unavailable: false,
    };
  });

  const nextOffset =
    anyTruncated && maxBucketReturned > 0 && offset + maxBucketReturned <= MAX_SAMPLE_OFFSET
      ? offset + maxBucketReturned
      : undefined;
  const totalPages =
    sampleLimit > 0 && maxBucketCount > 0 ? Math.ceil(maxBucketCount / sampleLimit) : 0;

  return {
    categories,
    nextOffset,
    pagination: {
      current_page: sampleLimit > 0 ? Math.floor(offset / sampleLimit) + 1 : 1,
      has_more: anyTruncated,
      limit: sampleLimit,
      mode: "offset",
      ...(nextOffset !== undefined ? { next_args: { offset: nextOffset } } : {}),
      returned: maxBucketReturned,
      total_count: maxBucketCount,
      total_count_accuracy: "exact",
      total_pages: totalPages,
    },
  };
}

function buildEmptyPagination(sampleLimit: number, offset: number): Record<string, unknown> {
  return {
    current_page: sampleLimit > 0 ? Math.floor(offset / sampleLimit) + 1 : 1,
    has_more: false,
    limit: sampleLimit,
    mode: "offset",
    returned: 0,
    total_count: 0,
    total_count_accuracy: "exact",
    total_pages: 0,
  };
}

function parseBoundedIntParam(
  raw: string | null,
  fallback: number,
  min: number,
  max: number,
  errorMessage: string,
): { readonly ok: true; readonly value: number } | { readonly detail: string; readonly ok: false } {
  if (raw === null || raw.trim() === "") return { ok: true, value: fallback };
  const parsed = Number.parseInt(raw.trim(), 10);
  if (!Number.isFinite(parsed) || String(parsed) !== raw.trim() || parsed < min || parsed > max) {
    return { detail: errorMessage, ok: false };
  }
  return { ok: true, value: parsed };
}
