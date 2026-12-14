// mockApiCatalogWorkbench.ts — Wire-faithful Playwright E2E handler for:
//   - GET /api/v0/service-catalog/correlations
//   - GET /api/v0/codeowners/ownership (bulk & single-repository modes)
// Mirrors Go parameter validation, keyset cursors, effective_owner precedence,
// and evidence_summary shapes (#12801).

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import {
  MOCK_CATALOG_CORRELATIONS,
  MOCK_CODEOWNERS_REPOS,
  type MockCatalogCorrelationWire,
  type MockCodeownersRepoWire,
} from "./mockApiCatalogWorkbenchData.ts";

export type MockCatalogResponse =
  | { readonly capability: string; readonly data: Record<string, unknown>; readonly status: 200 }
  | { readonly capability: string; readonly error: string; readonly status: 400 };

function parseRequiredLimit(params: URLSearchParams, max: number): number | string {
  const raw = (params.get("limit") ?? "").trim();
  if (raw === "") return "limit is required";
  if (!/^-?\d+$/.test(raw)) return `limit must be between 1 and ${max}`;
  const v = Number.parseInt(raw, 10);
  if (v < 1 || v > max) return `limit must be between 1 and ${max}`;
  return v;
}

function parseOptionalLimit(
  params: URLSearchParams,
  fallback: number,
  max: number,
): number | string {
  const raw = (params.get("limit") ?? "").trim();
  if (raw === "") return fallback;
  if (!/^-?\d+$/.test(raw)) return `limit must be between 1 and ${max}`;
  const v = Number.parseInt(raw, 10);
  if (v < 1 || v > max) return `limit must be between 1 and ${max}`;
  return v;
}

export function buildCatalogCorrelationsResponse(
  params: URLSearchParams,
  rows: readonly MockCatalogCorrelationWire[] = MOCK_CATALOG_CORRELATIONS,
): MockCatalogResponse {
  const capability = "service_catalog.correlations.list";
  const limit = parseRequiredLimit(params, 200);
  if (typeof limit === "string") return { capability, error: limit, status: 400 };

  const scopeId = (params.get("scope_id") ?? "").trim();
  const provider = (params.get("provider") ?? "").trim().toLowerCase();
  const entityRef = (params.get("entity_ref") ?? "").trim();
  const repositoryId = (params.get("repository_id") ?? "").trim();
  const serviceId = (params.get("service_id") ?? "").trim();
  const workloadId = (params.get("workload_id") ?? "").trim();
  const ownerRef = (params.get("owner_ref") ?? "").trim();
  const outcome = (params.get("outcome") ?? "").trim().toLowerCase();
  const driftStatus = (params.get("drift_status") ?? "").trim().toLowerCase();
  const afterId = (params.get("after_correlation_id") ?? "").trim();

  if (!scopeId && !entityRef && !repositoryId && !serviceId && !workloadId && !ownerRef) {
    return {
      capability,
      error:
        "scope_id, entity_ref, repository_id, service_id, workload_id, or owner_ref is required",
      status: 400,
    };
  }

  const matched = rows
    .filter((row) => {
      if (scopeId && row.scope_id !== scopeId) return false;
      if (provider && row.provider.toLowerCase() !== provider) return false;
      if (entityRef && row.entity_ref !== entityRef) return false;
      if (
        repositoryId &&
        row.repository_id !== repositoryId &&
        row.repository_id.replace(/^repository:/, "") !== repositoryId
      ) {
        return false;
      }
      if (serviceId && row.service_id !== serviceId) return false;
      if (workloadId && row.workload_id !== workloadId) return false;
      if (ownerRef && row.owner_ref !== ownerRef) return false;
      if (outcome && row.outcome.toLowerCase() !== outcome) return false;
      if (driftStatus && (row.drift_status ?? "").toLowerCase() !== driftStatus) return false;
      if (afterId && row.correlation_id <= afterId) return false;
      return true;
    })
    .sort((a, b) =>
      a.correlation_id < b.correlation_id ? -1 : a.correlation_id > b.correlation_id ? 1 : 0,
    );

  const truncated = matched.length > limit;
  const page = matched.slice(0, limit);
  const lastRow = page[page.length - 1];
  const nextCursor =
    truncated && lastRow ? { after_correlation_id: lastRow.correlation_id } : undefined;

  const missingEvidence = buildMockMissingEvidence(
    {
      afterId,
      driftStatus,
      entityRef,
      outcome,
      ownerRef,
      repositoryId,
      scopeId,
      serviceId,
      workloadId,
    },
    page.length,
  );
  return {
    capability,
    data: {
      correlations: page,
      count: page.length,
      evidence_summary: {
        external_catalog_confirmation: {
          count: page.filter((r) => !r.provenance_only).length,
          state: page.some((r) => !r.provenance_only) ? "present" : "missing",
          truncated,
        },
        local_descriptors: repositoryId
          ? {
              count: page.length,
              facts: page.map((r) => ({
                entity_ref: r.entity_ref,
                fact_id: r.evidence_fact_ids[0] ?? `fact:${r.correlation_id}`,
                fact_kind: "service_catalog_descriptor",
                provider: r.provider,
                source_uri: "catalog-info.yaml",
              })),
              providers: [...new Set(page.map((r) => r.provider))],
              source_uris: page.length > 0 ? ["catalog-info.yaml"] : [],
              state: page.length > 0 ? "present" : "absent",
            }
          : { count: 0, reason: "repository_scope_required", state: "not_checked" },
      },
      limit,
      ...(missingEvidence.length > 0 ? { missing_evidence: missingEvidence } : {}),
      ...(nextCursor ? { next_cursor: nextCursor } : {}),
      pagination: {
        has_more: truncated,
        has_previous: afterId.length > 0,
        limit,
        ...(nextCursor ? { next_args: nextCursor } : {}),
        returned: page.length,
        total_count_accuracy: "lower_bound",
      },
      truncated,
    },
    status: 200,
  };
}

function buildMockMissingEvidence(
  filter: {
    readonly afterId: string;
    readonly driftStatus: string;
    readonly entityRef: string;
    readonly outcome: string;
    readonly ownerRef: string;
    readonly repositoryId: string;
    readonly scopeId: string;
    readonly serviceId: string;
    readonly workloadId: string;
  },
  resultCount: number,
): readonly { readonly class: string; readonly reason: string }[] {
  if (resultCount > 0 || filter.afterId || filter.outcome || filter.driftStatus) return [];
  const missing: { readonly class: string; readonly reason: string }[] = [];
  if (filter.repositoryId) {
    missing.push({
      class: "repository_service_catalog_correlation",
      reason:
        "repository-scoped service catalog correlation evidence missing after repository selector resolution",
    });
  }
  if (filter.serviceId) {
    missing.push({
      class: "service_catalog_correlation",
      reason: "service-scoped service catalog correlation evidence missing",
    });
  }
  if (filter.workloadId) {
    missing.push({
      class: "workload_service_catalog_correlation",
      reason: "workload-scoped service catalog correlation evidence missing",
    });
  }
  if (missing.length > 0) return missing;
  if (filter.entityRef) {
    missing.push({
      class: "entity_service_catalog_correlation",
      reason: "catalog entity correlation evidence missing",
    });
  }
  if (filter.ownerRef) {
    missing.push({
      class: "owner_service_catalog_correlation",
      reason: "catalog owner correlation evidence missing",
    });
  }
  if (missing.length > 0) return missing;
  if (filter.scopeId) {
    missing.push({
      class: "scope_service_catalog_correlation",
      reason: "scope-scoped service catalog correlation evidence missing",
    });
  }
  return missing;
}

export function buildCodeownersOwnershipResponse(
  params: URLSearchParams,
  repos: readonly MockCodeownersRepoWire[] = MOCK_CODEOWNERS_REPOS,
): MockCatalogResponse {
  const capability = "codeowners.ownership.list";
  const limit = parseOptionalLimit(params, 50, 200);
  if (typeof limit === "string") return { capability, error: limit, status: 400 };

  const repoId = (params.get("repository_id") ?? "").trim();
  const rawRepoIds = params
    .getAll("repository_ids")
    .flatMap((v) => v.split(","))
    .map((s) => s.trim())
    .filter(Boolean);
  const hasRepoIdsParam = params.getAll("repository_ids").some((v) => v.trim() !== "");
  if (hasRepoIdsParam && rawRepoIds.length === 0) {
    return {
      capability,
      error: "repository_ids must contain at least one repository selector",
      status: 400,
    };
  }
  if (rawRepoIds.length > 100) {
    return {
      capability,
      error: "repository_ids must contain at most 100 repositories",
      status: 400,
    };
  }
  const ownerRef = (params.get("owner_ref") ?? "").trim();
  const afterRepoId = (params.get("after_repository_id") ?? "").trim();

  if (repoId !== "") {
    if (hasRepoIdsParam || ownerRef !== "" || afterRepoId !== "") {
      return {
        capability,
        error:
          "repository_id cannot be combined with repository_ids, owner_ref, or after_repository_id",
        status: 400,
      };
    }
    const rawOrder = (params.get("after_order_index") ?? "").trim();
    const afterPattern = (params.get("after_pattern") ?? "").trim();
    const afterRef = (params.get("after_ref") ?? "").trim();
    const present = [rawOrder, afterPattern, afterRef].filter(Boolean).length;
    if (present > 0 && present !== 3) {
      return {
        capability,
        error: "after_order_index, after_pattern, and after_ref must be provided together",
        status: 400,
      };
    }
    let afterOrder = -1;
    if (present === 3) {
      if (!/^\d+$/.test(rawOrder)) {
        return {
          capability,
          error: "after_order_index must be a non-negative integer",
          status: 400,
        };
      }
      afterOrder = Number.parseInt(rawOrder, 10);
    }

    const found = repos.find((r) => r.repository_id === repoId || r.repository_name === repoId);
    const rules = (found?.rules ?? [])
      .filter((rule) => {
        if (afterOrder < 0) return true;
        if (rule.order_index !== afterOrder) return rule.order_index > afterOrder;
        if (rule.pattern !== afterPattern) return rule.pattern > afterPattern;
        return rule.owner_ref > afterRef;
      })
      .sort(
        (a, b) =>
          a.order_index - b.order_index ||
          (a.pattern < b.pattern ? -1 : a.pattern > b.pattern ? 1 : 0) ||
          (a.owner_ref < b.owner_ref ? -1 : a.owner_ref > b.owner_ref ? 1 : 0),
      );
    const truncated = rules.length > limit;
    const page = rules.slice(0, limit);
    const last = page[page.length - 1];
    const nextCursor =
      truncated && last
        ? {
            after_order_index: last.order_index,
            after_pattern: last.pattern,
            after_ref: last.owner_ref,
          }
        : undefined;
    return {
      capability,
      data: {
        count: page.length,
        default_owners: found?.default_owners ?? [],
        effective_owner: found?.effective_owner ?? {},
        limit,
        ...(nextCursor ? { next_cursor: nextCursor } : {}),
        ownership: page,
        pagination: {
          has_more: truncated,
          has_previous: afterOrder >= 0,
          limit,
          ...(nextCursor ? { next_args: nextCursor } : {}),
          returned: page.length,
          total_count_accuracy: "lower_bound",
        },
        repository_id: found?.repository_id ?? repoId,
        truncated,
      },
      status: 200,
    };
  }

  if (
    (params.get("after_order_index") ?? "").trim() !== "" ||
    (params.get("after_pattern") ?? "").trim() !== "" ||
    (params.get("after_ref") ?? "").trim() !== ""
  ) {
    return {
      capability,
      error: "after_order_index, after_pattern, and after_ref require repository_id",
      status: 400,
    };
  }
  const repoIdSet = new Set(rawRepoIds);
  const matched = repos
    .filter((r) => {
      if (hasRepoIdsParam && !repoIdSet.has(r.repository_id) && !repoIdSet.has(r.repository_name)) {
        return false;
      }
      if (
        ownerRef &&
        !r.default_owners.includes(ownerRef) &&
        !r.rules.some((rule) => rule.owner_ref === ownerRef)
      ) {
        return false;
      }
      if (afterRepoId && r.repository_id <= afterRepoId) return false;
      return true;
    })
    .sort((a, b) =>
      a.repository_id < b.repository_id ? -1 : a.repository_id > b.repository_id ? 1 : 0,
    );
  const truncated = matched.length > limit;
  const page = matched.slice(0, limit).map((r) => ({
    default_owners: r.default_owners,
    has_codeowners: r.has_codeowners,
    path_override_owners: r.path_override_owners,
    repository_id: r.repository_id,
    repository_name: r.repository_name,
    rule_count: r.rules.length,
  }));
  const lastRepo = page[page.length - 1];
  const nextCursor =
    truncated && lastRepo ? { after_repository_id: lastRepo.repository_id } : undefined;
  return {
    capability,
    data: {
      count: page.length,
      filters: {
        ...(ownerRef ? { owner_ref: ownerRef } : {}),
        ...(hasRepoIdsParam ? { repository_ids: rawRepoIds } : {}),
      },
      limit,
      ...(nextCursor ? { next_cursor: nextCursor } : {}),
      pagination: {
        has_more: truncated,
        has_previous: afterRepoId.length > 0,
        limit,
        ...(nextCursor ? { next_args: nextCursor } : {}),
        returned: page.length,
        total_count_accuracy: "lower_bound",
      },
      repositories: page,
      truncated,
    },
    status: 200,
  };
}

export async function handleCatalogWorkbenchRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  if (method !== "GET") return false;
  let res: MockCatalogResponse | null = null;
  if (path === "/api/v0/service-catalog/correlations") {
    res = buildCatalogCorrelationsResponse(params);
  } else if (path === "/api/v0/codeowners/ownership") {
    res = buildCodeownersOwnershipResponse(params);
  }
  if (!res) return false;
  if (res.status === 400) {
    await route.fulfill({
      status: 400,
      contentType: "application/json",
      body: JSON.stringify({ error: "Bad Request", detail: res.error }),
    });
    return true;
  }
  await route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify(envelope(res.data, res.capability)),
  });
  return true;
}
