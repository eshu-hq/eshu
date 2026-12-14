// pages/changedSince/changedSinceTabState.ts
// Tab definitions, URL query state helpers, bounded parameter parsers, and
// error disambiguation helpers for the 3-tab /changed-since workbench (#12821).

import {
  CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT,
  CHANGED_SINCE_MAX_OFFSET,
  CHANGED_SINCE_MAX_SAMPLE_LIMIT,
  GENERATION_LIFECYCLE_DEFAULT_LIMIT,
  GENERATION_LIFECYCLE_MAX_OFFSET,
} from "../../api/changedSince";
import { EshuApiHttpError } from "../../api/client";
import { EshuEnvelopeError } from "../../api/envelope";

export type ChangedSinceTabId = "delta" | "service" | "packet";

export interface ChangedSinceTabDef {
  readonly description: string;
  readonly id: ChangedSinceTabId;
  readonly label: string;
}

export const CHANGED_SINCE_TABS: readonly ChangedSinceTabDef[] = [
  {
    description:
      "Bounded repository generation delta with generation picker and server pagination (GET /api/v0/freshness/changed-since)",
    id: "delta",
    label: "Generation Delta",
  },
  {
    description:
      "Bounded service materialization lineage changes across evidence families (GET /api/v0/freshness/services/changed-since)",
    id: "service",
    label: "Service Changes",
  },
  {
    description:
      "Evidence packet comparison preserving added, changed, removed/retracted, and stale/missing hops",
    id: "packet",
    label: "Packet Comparison",
  },
];

export const GENERATION_LIFECYCLE_STATUS_OPTIONS = [
  { label: "All statuses", value: "" },
  { label: "Active", value: "active" },
  { label: "Superseded", value: "superseded" },
  { label: "Completed", value: "completed" },
  { label: "Pending", value: "pending" },
  { label: "Failed", value: "failed" },
] as const;

export const GENERATION_LIFECYCLE_PAGE_SIZE_OPTIONS = [5, 10, 25, 50] as const;

export const MAX_GENERATION_PICKER_LIMIT = 50;

export function parseChangedSinceTab(searchParams: URLSearchParams): ChangedSinceTabId {
  const raw = searchParams.get("tab")?.trim().toLowerCase() ?? "";
  if (raw === "service") return "service";
  if (raw === "packet") return "packet";
  if (raw === "delta") return "delta";
  if (searchParams.get("mode")?.trim().toLowerCase() === "service") return "service";
  return "delta";
}

export interface AmbiguousScopeDisambiguation {
  readonly scopeIds: readonly string[];
  readonly truncated: boolean;
}

export function buildChangedSinceTabSearch(
  current: URLSearchParams,
  nextTab: ChangedSinceTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  next.delete("offset");
  next.delete("gen_offset");

  if (nextTab === "delta") {
    next.delete("tab");
    if (next.get("mode") === "service") {
      next.delete("service_id");
      next.delete("since_generation_id");
      next.delete("scope_id");
      if ((next.get("repository") ?? "").trim() === "") {
        next.delete("mode");
      } else {
        next.set("mode", "repository");
      }
    } else if (
      (next.get("repository") ?? "").trim() === "" &&
      (next.get("scope_id") ?? "").trim() === "" &&
      (next.get("since_generation_id") ?? "").trim() === "" &&
      (next.get("since_observed_at") ?? "").trim() === ""
    ) {
      next.delete("mode");
    }
  } else if (nextTab === "service") {
    const wasRepository = (current.get("mode") ?? "").trim().toLowerCase() !== "service";
    next.set("tab", "service");
    next.set("mode", "service");
    next.delete("repository");
    next.delete("since_observed_at");
    next.delete("gen_limit");
    next.delete("gen_status");
    if (wasRepository) {
      next.delete("since_generation_id");
      next.delete("scope_id");
    }
  } else {
    next.set("tab", "packet");
    next.delete("gen_limit");
    next.delete("gen_status");
  }
  return next;
}

export function parseBoundedSampleLimit(raw: string | null): number {
  if (raw === null || raw.trim() === "") return CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT;
  const parsed = Number.parseInt(raw.trim(), 10);
  if (!Number.isFinite(parsed)) return CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT;
  return Math.min(CHANGED_SINCE_MAX_SAMPLE_LIMIT, Math.max(1, parsed));
}

export function parseBoundedDeltaOffset(raw: string | null): number {
  return parseBoundedInt(raw, 0, 0, CHANGED_SINCE_MAX_OFFSET);
}

export function parseBoundedGenerationLimit(raw: string | null): number {
  return parseBoundedInt(raw, GENERATION_LIFECYCLE_DEFAULT_LIMIT, 1, MAX_GENERATION_PICKER_LIMIT);
}

export function parseBoundedGenerationOffset(raw: string | null): number {
  return parseBoundedInt(raw, 0, 0, GENERATION_LIFECYCLE_MAX_OFFSET);
}

export function parseGenerationStatus(raw: string | null): string {
  const value = raw?.trim().toLowerCase() ?? "";
  switch (value) {
    case "active":
    case "superseded":
    case "completed":
    case "pending":
    case "failed":
      return value;
    default:
      return "";
  }
}

export function extractAmbiguousScopeDisambiguation(error: unknown): AmbiguousScopeDisambiguation {
  let details: Record<string, unknown> | undefined;
  if (error instanceof EshuEnvelopeError) {
    details = error.error.details;
  } else if (error instanceof EshuApiHttpError) {
    details = error.error?.details;
  }
  const raw = details?.scope_ids;
  const scopeIds = Array.isArray(raw)
    ? raw.filter((item): item is string => typeof item === "string" && item.trim().length > 0)
    : [];
  return {
    scopeIds,
    truncated: scopeIds.length > 0 && details?.truncated === true,
  };
}

export function extractAmbiguousScopeIds(error: unknown): readonly string[] {
  return extractAmbiguousScopeDisambiguation(error).scopeIds;
}

function parseBoundedInt(raw: string | null, fallback: number, min: number, max: number): number {
  if (raw === null || raw.trim() === "") return fallback;
  const parsed = Number.parseInt(raw.trim(), 10);
  if (!Number.isFinite(parsed)) return fallback;
  return parsed >= min && parsed <= max ? parsed : fallback;
}
