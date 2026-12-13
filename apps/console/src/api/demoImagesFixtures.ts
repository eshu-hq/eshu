// api/demoImagesFixtures.ts
// Dynamically imported wire-faithful demo handlers for all 5 Go container-image
// endpoints matching go/internal/query/{images,tag_history}.go and
// go/internal/query/supply/chain/{container_images,container_image_identity_aggregates_handler}.go.

import {
  DEMO_IMAGE_IDENTITIES,
  DEMO_IMAGES,
  DEMO_TAG_HISTORY,
  type DemoImageIdentityRow,
} from "./demoImagesData";

export type DemoImagesOutcome =
  | { readonly ok: true; readonly capability: string; readonly data: Record<string, unknown> }
  | { readonly ok: false; readonly capability: string; readonly detail: string };

const VALID_OUTCOMES = new Set(["exact_digest", "tag_resolved"]);
const VALID_GROUP_BY = new Set(["outcome", "identity_strength", "repository_id"]);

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

function filterIdentities(params: URLSearchParams): readonly DemoImageIdentityRow[] | string {
  const digest = (params.get("digest") ?? "").trim();
  const imageRef = (params.get("image_ref") ?? "").trim();
  const sourceRepo = (params.get("source_repository_id") ?? "").trim();
  const repoId = (params.get("repository_id") ?? "").trim();
  const outcome = (params.get("outcome") ?? "").trim();
  if (outcome !== "" && !VALID_OUTCOMES.has(outcome)) {
    return "outcome must be exact_digest or tag_resolved";
  }
  return DEMO_IMAGE_IDENTITIES.filter(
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
  rows: readonly DemoImageIdentityRow[],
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

export function demoImagesResponse(
  path: string,
  params: URLSearchParams,
): DemoImagesOutcome | null {
  if (path === "/api/v0/images") {
    const cap = "platform_impact.container_image_list";
    const rawLimit = (params.get("limit") ?? "").trim();
    const limit = rawLimit === "" ? 50 : parseOptionalInt(rawLimit);
    if (limit === null || limit <= 0 || limit > 200) {
      return { ok: false, capability: cap, detail: "limit must be between 1 and 200" };
    }
    const rawOffset = (params.get("offset") ?? "").trim();
    const offset = rawOffset === "" ? 0 : parseOptionalInt(rawOffset);
    if (offset === null || offset < 0) {
      return { ok: false, capability: cap, detail: "offset must be a non-negative integer" };
    }
    const digest = (params.get("digest") ?? "").trim();
    const repoId = (params.get("repository_id") ?? "").trim();
    const tag = (params.get("tag") ?? "").trim();
    const matched = DEMO_IMAGES.filter(
      (r) =>
        (!digest || r.digest === digest) &&
        (!repoId || r.repository_id === repoId) &&
        (!tag || r.tag === tag),
    ).sort((a, b) => a.digest.localeCompare(b.digest) || a.id.localeCompare(b.id));
    const page = matched.slice(offset, offset + limit);
    const truncated = offset + limit < matched.length;
    return {
      ok: true,
      capability: cap,
      data: {
        images: page,
        count: page.length,
        limit,
        offset,
        truncated,
        ...(truncated ? { next_cursor: { offset: offset + limit } } : {}),
      },
    };
  }

  if (path === "/api/v0/images/tag-history") {
    const cap = "platform_impact.container_image_tag_history";
    const repoId = (params.get("repository_id") ?? "").trim();
    const tag = (params.get("tag") ?? "").trim();
    if (!repoId.startsWith("oci-registry://") || tag === "") {
      return {
        ok: false,
        capability: cap,
        detail:
          "repository_id and tag are required and repository_id must be an oci-registry:// id",
      };
    }
    const rawLimit = (params.get("limit") ?? "").trim();
    const limit = rawLimit === "" ? 50 : parseOptionalInt(rawLimit);
    if (limit === null || limit <= 0 || limit > 200) {
      return { ok: false, capability: cap, detail: "limit must be between 1 and 200" };
    }
    const rawOffset = (params.get("offset") ?? "").trim();
    const offset = rawOffset === "" ? 0 : parseOptionalInt(rawOffset);
    if (offset === null || offset < 0) {
      return { ok: false, capability: cap, detail: "offset must be a non-negative integer" };
    }
    const cursor = (params.get("cursor") ?? "").trim();
    if (cursor !== "" && offset !== 0) {
      return {
        ok: false,
        capability: cap,
        detail: "cursor and a non-zero offset are mutually exclusive; continue with cursor alone",
      };
    }
    const imageRef = `${repoId.slice("oci-registry://".length)}:${tag}`;
    const matched = DEMO_TAG_HISTORY.filter((r) => r.image_ref === imageRef);
    let startIdx = offset;
    if (cursor !== "") {
      const idx = matched.findIndex((r) => `${r.first_observed_at}|${r.uid}` === cursor);
      if (idx < 0) {
        return {
          ok: false,
          capability: cap,
          detail: "cursor is not a usable continuation for this request: unknown cursor",
        };
      }
      startIdx = idx + 1;
    }
    const slice = matched.slice(startIdx, startIdx + limit);
    const truncated = startIdx + limit < matched.length;
    const last = slice[slice.length - 1];
    return {
      ok: true,
      capability: cap,
      data: {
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
    };
  }

  if (path === "/api/v0/supply-chain/container-images/identities/count") {
    const cap = "supply_chain.container_image_identities.aggregate";
    const matched = filterIdentities(params);
    if (typeof matched === "string") return { ok: false, capability: cap, detail: matched };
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
    return {
      ok: true,
      capability: cap,
      data: {
        total_identities: matched.length,
        by_outcome: byOutcome,
        by_identity_strength: byStrength,
        scope: buildScopeMap(params),
        ...(countBridge ? { source_bridge: countBridge } : {}),
      },
    };
  }

  if (path === "/api/v0/supply-chain/container-images/identities/inventory") {
    const cap = "supply_chain.container_image_identities.aggregate";
    const groupBy = (params.get("group_by") ?? "").trim() || "outcome";
    if (!VALID_GROUP_BY.has(groupBy)) {
      return {
        ok: false,
        capability: cap,
        detail: "group_by must be one of outcome, identity_strength, repository_id",
      };
    }
    const rawLimit = (params.get("limit") ?? "").trim();
    const limit = rawLimit === "" ? 100 : parseOptionalInt(rawLimit);
    if (limit === null || limit < 1) {
      return { ok: false, capability: cap, detail: "limit must be a positive integer" };
    }
    if (limit > 500) return { ok: false, capability: cap, detail: "limit exceeds maximum" };
    const rawOffset = (params.get("offset") ?? "").trim();
    const offset = rawOffset === "" ? 0 : parseOptionalInt(rawOffset);
    if (offset === null || offset < 0) {
      return { ok: false, capability: cap, detail: "offset must be a non-negative integer" };
    }
    if (offset > 10000) return { ok: false, capability: cap, detail: "offset exceeds maximum" };
    const matched = filterIdentities(params);
    if (typeof matched === "string") return { ok: false, capability: cap, detail: matched };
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
    return {
      ok: true,
      capability: cap,
      data: {
        buckets: page,
        count: page.length,
        limit,
        offset,
        group_by: groupBy,
        truncated,
        next_offset: nextOffset,
        scope: buildScopeMap(params),
      },
    };
  }

  if (path === "/api/v0/supply-chain/container-images/identities") {
    const cap = "supply_chain.container_image_identities.list";
    const rawLimit = (params.get("limit") ?? "").trim();
    if (rawLimit === "") return { ok: false, capability: cap, detail: "limit is required" };
    const limit = parseOptionalInt(rawLimit);
    if (limit === null || limit <= 0 || limit > 200) {
      return { ok: false, capability: cap, detail: "limit must be between 1 and 200" };
    }
    const scope = buildScopeMap(params);
    if (Object.keys(scope).length === 0) {
      return {
        ok: false,
        capability: cap,
        detail: "digest, image_ref, source_repository_id, repository_id, or outcome is required",
      };
    }
    const matched = filterIdentities(params);
    if (typeof matched === "string") return { ok: false, capability: cap, detail: matched };
    const afterId = (params.get("after_identity_id") ?? "").trim();
    const ordered = [...matched]
      .filter((r) => !afterId || r.identity_id > afterId)
      .sort((a, b) => a.identity_id.localeCompare(b.identity_id));
    const page = ordered.slice(0, limit);
    const truncated = ordered.length > limit;
    const last = page[page.length - 1];
    const sourceRepo = (params.get("source_repository_id") ?? "").trim();
    return {
      ok: true,
      capability: cap,
      data: {
        identities: page,
        count: page.length,
        limit,
        truncated,
        ...(sourceRepo ? { source_bridge: buildSourceBridge(sourceRepo, page) } : {}),
        ...(truncated && last ? { next_cursor: { after_identity_id: last.identity_id } } : {}),
      },
    };
  }

  return null;
}
