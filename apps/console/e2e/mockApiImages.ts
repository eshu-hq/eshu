// e2e/mockApiImages.ts
// Wire-faithful Playwright route handler for all 5 Go container-image endpoints:
//   - GET /api/v0/images
//   - GET /api/v0/images/tag-history
//   - GET /api/v0/supply-chain/container-images/identities/count
//   - GET /api/v0/supply-chain/container-images/identities/inventory
//   - GET /api/v0/supply-chain/container-images/identities

import type { Route } from "playwright";

import {
  MOCK_IMAGE_IDENTITIES,
  MOCK_IMAGES,
  MOCK_TAG_HISTORY,
  type MockImageIdentityRow,
} from "./mockApiImagesFixtures.ts";

export interface ImagesMockReply {
  readonly status: number;
  readonly body: Record<string, unknown>;
}

const VALID_OUTCOMES = new Set(["exact_digest", "tag_resolved"]);
const VALID_GROUP_BY = new Set(["outcome", "identity_strength", "repository_id"]);

function okEnvelope(
  data: Record<string, unknown>,
  capability: string,
  basis: "authoritative_graph" | "semantic_facts",
): ImagesMockReply {
  return {
    status: 200,
    body: {
      data,
      error: null,
      truth: {
        profile: "production",
        level: "exact",
        basis,
        capability,
        freshness: { state: "fresh" },
      },
    },
  };
}

function badRequest(detail: string): ImagesMockReply {
  return { status: 400, body: { error: "Bad Request", detail } };
}

function parseOptionalInt(raw: string): number | null {
  if (!/^-?\d+$/.test(raw)) return null;
  const n = Number(raw);
  return Number.isSafeInteger(n) ? n : null;
}

function buildScopeMap(params: URLSearchParams): Record<string, string> {
  const out: Record<string, string> = {};
  for (const key of ["digest", "image_ref", "source_repository_id", "repository_id", "outcome"]) {
    const v = (params.get(key) ?? "").trim();
    if (v !== "") out[key] = v;
  }
  return out;
}

function filterIdentities(params: URLSearchParams): readonly MockImageIdentityRow[] | string {
  const digest = (params.get("digest") ?? "").trim();
  const imageRef = (params.get("image_ref") ?? "").trim();
  const sourceRepo = (params.get("source_repository_id") ?? "").trim();
  const repoId = (params.get("repository_id") ?? "").trim();
  const outcome = (params.get("outcome") ?? "").trim();
  if (outcome !== "" && !VALID_OUTCOMES.has(outcome)) {
    return "outcome must be exact_digest or tag_resolved";
  }
  return MOCK_IMAGE_IDENTITIES.filter(
    (r) =>
      (!digest || r.digest === digest) &&
      (!imageRef || r.image_ref === imageRef) &&
      (!sourceRepo || r.source_repository_ids.includes(sourceRepo)) &&
      (!repoId || r.repository_id === repoId) &&
      (!outcome || r.outcome === outcome),
  );
}

function buildSourceBridge(
  sourceRepositoryId: string,
  rows: readonly MockImageIdentityRow[],
): Record<string, unknown> {
  const imageRepoIds = [...new Set(rows.map((r) => r.repository_id).filter(Boolean))].sort();
  const warnings = imageRepoIds.length > 1 ? ["ambiguous_image_repository"] : [];
  const missing: string[] = [];
  if (rows.length === 0) {
    missing.push(
      "deployment_image_reference_missing",
      "image_registry_observation_missing",
      "source_to_image_correlation_missing",
    );
  } else {
    if (!rows.some((r) => r.image_ref !== "")) missing.push("deployment_image_reference_missing");
    if (!rows.some((r) => r.digest !== "" && r.repository_id !== "")) {
      missing.push("image_registry_observation_missing");
    }
    if (!rows.some((r) => r.source_repository_ids.includes(sourceRepositoryId))) {
      missing.push("source_to_image_correlation_missing");
    }
  }
  return {
    source_repository_id: sourceRepositoryId,
    ...(imageRepoIds.length > 0 ? { image_repository_ids: imageRepoIds } : {}),
    ...(missing.length > 0 ? { missing_evidence: missing } : {}),
    ...(warnings.length > 0 ? { warnings } : {}),
  };
}

export function imagesMockResponse(
  path: string,
  method: string,
  params: URLSearchParams,
): ImagesMockReply | null {
  if (method !== "GET") return null;

  if (path === "/api/v0/images") {
    const rawLimit = (params.get("limit") ?? "").trim();
    const limit = rawLimit === "" ? 50 : parseOptionalInt(rawLimit);
    if (limit === null || limit <= 0 || limit > 200) {
      return badRequest("limit must be between 1 and 200");
    }
    const rawOffset = (params.get("offset") ?? "").trim();
    const offset = rawOffset === "" ? 0 : parseOptionalInt(rawOffset);
    if (offset === null || offset < 0) return badRequest("offset must be a non-negative integer");
    const digest = (params.get("digest") ?? "").trim();
    const repoId = (params.get("repository_id") ?? "").trim();
    const tag = (params.get("tag") ?? "").trim();
    const matched = MOCK_IMAGES.filter(
      (r) =>
        (!digest || r.digest === digest) &&
        (!repoId || r.repository_id === repoId) &&
        (!tag || r.tag === tag),
    ).sort((a, b) => a.digest.localeCompare(b.digest) || a.id.localeCompare(b.id));
    const page = matched.slice(offset, offset + limit);
    const truncated = offset + limit < matched.length;
    return okEnvelope(
      {
        images: page,
        count: page.length,
        limit,
        offset,
        truncated,
        ...(truncated ? { next_cursor: { offset: offset + limit } } : {}),
      },
      "platform_impact.container_image_list",
      "authoritative_graph",
    );
  }

  if (path === "/api/v0/images/tag-history") {
    const repoId = (params.get("repository_id") ?? "").trim();
    const tag = (params.get("tag") ?? "").trim();
    if (!repoId.startsWith("oci-registry://") || tag === "") {
      return badRequest(
        "repository_id and tag are required and repository_id must be an oci-registry:// id",
      );
    }
    const rawLimit = (params.get("limit") ?? "").trim();
    const limit = rawLimit === "" ? 50 : parseOptionalInt(rawLimit);
    if (limit === null || limit <= 0 || limit > 200) {
      return badRequest("limit must be between 1 and 200");
    }
    const rawOffset = (params.get("offset") ?? "").trim();
    const offset = rawOffset === "" ? 0 : parseOptionalInt(rawOffset);
    if (offset === null || offset < 0) return badRequest("offset must be a non-negative integer");
    const cursor = (params.get("cursor") ?? "").trim();
    if (cursor !== "" && offset !== 0) {
      return badRequest(
        "cursor and a non-zero offset are mutually exclusive; continue with cursor alone",
      );
    }
    const imageRef = `${repoId.slice("oci-registry://".length)}:${tag}`;
    const matched = MOCK_TAG_HISTORY.filter((r) => r.image_ref === imageRef);
    let startIdx = offset;
    if (cursor !== "") {
      const idx = matched.findIndex((r) => `${r.first_observed_at}|${r.uid}` === cursor);
      if (idx < 0) {
        return badRequest("cursor is not a usable continuation for this request: unknown cursor");
      }
      startIdx = idx + 1;
    }
    const slice = matched.slice(startIdx, startIdx + limit);
    const truncated = startIdx + limit < matched.length;
    const last = slice[slice.length - 1];
    return okEnvelope(
      {
        tag_history: slice.map(({ uid: _u, image_ref: _ir, ...row }) => {
          void _u;
          void _ir;
          return row;
        }),
        count: slice.length,
        limit,
        offset,
        truncated,
        image_ref: imageRef,
        repository_id: repoId,
        tag,
        ...(truncated && last ? { next_cursor: `${last.first_observed_at}|${last.uid}` } : {}),
      },
      "platform_impact.container_image_tag_history",
      "authoritative_graph",
    );
  }

  if (path === "/api/v0/supply-chain/container-images/identities/count") {
    const matched = filterIdentities(params);
    if (typeof matched === "string") return badRequest(matched);
    const byOutcome: Record<string, number> = {};
    const byStrength: Record<string, number> = {};
    for (const row of matched) {
      const outcomeKey = row.outcome || "unknown";
      byOutcome[outcomeKey] = (byOutcome[outcomeKey] ?? 0) + 1;
      const strength = row.identity_strength || "unknown";
      byStrength[strength] = (byStrength[strength] ?? 0) + 1;
    }
    const sourceRepo = (params.get("source_repository_id") ?? "").trim();
    const countBridge =
      sourceRepo !== ""
        ? {
            source_repository_id: sourceRepo,
            ...(matched.length === 0
              ? {
                  missing_evidence: [
                    "deployment_image_reference_missing",
                    "image_registry_observation_missing",
                    "source_to_image_correlation_missing",
                  ],
                }
              : {}),
          }
        : null;
    return okEnvelope(
      {
        total_identities: matched.length,
        by_outcome: byOutcome,
        by_identity_strength: byStrength,
        scope: buildScopeMap(params),
        ...(countBridge ? { source_bridge: countBridge } : {}),
      },
      "supply_chain.container_image_identities.aggregate",
      "semantic_facts",
    );
  }

  if (path === "/api/v0/supply-chain/container-images/identities/inventory") {
    const groupBy = (params.get("group_by") ?? "").trim() || "outcome";
    if (!VALID_GROUP_BY.has(groupBy)) {
      return badRequest("group_by must be one of outcome, identity_strength, repository_id");
    }
    const rawLimit = (params.get("limit") ?? "").trim();
    const limit = rawLimit === "" ? 100 : parseOptionalInt(rawLimit);
    if (limit === null || limit < 1) return badRequest("limit must be a positive integer");
    if (limit > 500) return badRequest("limit exceeds maximum");
    const rawOffset = (params.get("offset") ?? "").trim();
    const offset = rawOffset === "" ? 0 : parseOptionalInt(rawOffset);
    if (offset === null || offset < 0) return badRequest("offset must be a non-negative integer");
    if (offset > 10000) return badRequest("offset exceeds maximum");
    const matched = filterIdentities(params);
    if (typeof matched === "string") return badRequest(matched);
    const counts = new Map<string, number>();
    for (const row of matched) {
      const key =
        groupBy === "repository_id"
          ? row.repository_id
          : groupBy === "identity_strength"
            ? row.identity_strength
            : row.outcome;
      counts.set(key || "unknown", (counts.get(key || "unknown") ?? 0) + 1);
    }
    const allBuckets = [...counts.entries()]
      .sort(([a, ca], [b, cb]) => cb - ca || a.localeCompare(b))
      .map(([value, count]) => ({ dimension: groupBy, value, count }));
    const page = allBuckets.slice(offset, offset + limit);
    const truncated = offset + limit < allBuckets.length;
    const nextOffset = truncated && offset + limit <= 10000 ? offset + limit : null;
    return okEnvelope(
      {
        buckets: page,
        count: page.length,
        limit,
        offset,
        group_by: groupBy,
        truncated,
        next_offset: nextOffset,
        scope: buildScopeMap(params),
      },
      "supply_chain.container_image_identities.aggregate",
      "semantic_facts",
    );
  }

  if (path === "/api/v0/supply-chain/container-images/identities") {
    const rawLimit = (params.get("limit") ?? "").trim();
    if (rawLimit === "") return badRequest("limit is required");
    const limit = parseOptionalInt(rawLimit);
    if (limit === null || limit <= 0 || limit > 200) {
      return badRequest("limit must be between 1 and 200");
    }
    const scope = buildScopeMap(params);
    if (Object.keys(scope).length === 0) {
      return badRequest(
        "digest, image_ref, source_repository_id, repository_id, or outcome is required",
      );
    }
    const matched = filterIdentities(params);
    if (typeof matched === "string") return badRequest(matched);
    const afterId = (params.get("after_identity_id") ?? "").trim();
    const ordered = [...matched]
      .filter((r) => !afterId || r.identity_id > afterId)
      .sort((a, b) => a.identity_id.localeCompare(b.identity_id));
    const page = ordered.slice(0, limit);
    const truncated = ordered.length > limit;
    const last = page[page.length - 1];
    const sourceRepo = (params.get("source_repository_id") ?? "").trim();
    return okEnvelope(
      {
        identities: page,
        count: page.length,
        limit,
        truncated,
        ...(sourceRepo ? { source_bridge: buildSourceBridge(sourceRepo, page) } : {}),
        ...(truncated && last ? { next_cursor: { after_identity_id: last.identity_id } } : {}),
      },
      "supply_chain.container_image_identities.list",
      "semantic_facts",
    );
  }

  return null;
}

export async function handleImagesRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  const reply = imagesMockResponse(path, method, params);
  if (reply === null) return false;
  await route.fulfill({
    status: reply.status,
    contentType: "application/json",
    body: JSON.stringify(reply.body),
  });
  return true;
}
