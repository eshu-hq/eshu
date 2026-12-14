// pages/relationships/relationshipsTabState.ts
// URL query-param parsing and tab-transition helpers for the zero-useEffect
// 2-tab /relationships workbench (#12817).

import {
  CANONICAL_RELATIONSHIP_VERBS,
  CANONICAL_VERB_BY_UPPER,
  GRAPH_LAYERS,
  type CanonicalRelationshipVerb,
} from "../../api/relationshipVocabulary";
import type { GraphLayer } from "../../console/types";

export type RelationshipsTabId = "catalog" | "edges";

export interface RelationshipsTabDef {
  readonly id: RelationshipsTabId;
  readonly label: string;
  readonly description: string;
}

export const RELATIONSHIPS_TABS: readonly RelationshipsTabDef[] = [
  {
    id: "catalog",
    label: "Relationship Catalog",
    description:
      "Typed-edge verb catalog (POST /api/v0/relationships/catalog) with layer filters, source-tool provenance, and quick edge preview.",
  },
  {
    id: "edges",
    label: "Sampled Edges",
    description:
      "Server-paginated concrete edge browser (POST /api/v0/relationships/edges) with cursor continuation and endpoint filters.",
  },
];

export function parseRelationshipsTab(raw: string | null): RelationshipsTabId {
  return raw?.trim().toLowerCase() === "edges" ? "edges" : "catalog";
}

export function parseGraphLayer(raw: string | null): GraphLayer | "all" {
  const normalized = raw?.trim().toLowerCase() ?? "";
  return (GRAPH_LAYERS as readonly string[]).includes(normalized)
    ? (normalized as GraphLayer)
    : "all";
}

export function parsePositiveLimit(raw: string | null, fallback: number, max: number): number {
  if (!raw || raw.trim() === "") return fallback;
  const parsed = Number(raw);
  if (!Number.isInteger(parsed) || parsed < 1) return fallback;
  return Math.min(max, parsed);
}

export function parseNonNegativeOffset(raw: string | null, max: number): number {
  if (!raw || raw.trim() === "") return 0;
  const parsed = Number(raw);
  if (!Number.isInteger(parsed) || parsed < 0) return 0;
  return Math.min(max, parsed);
}

export function verbsForLayer(layer: GraphLayer | "all"): readonly CanonicalRelationshipVerb[] {
  if (layer === "all") return CANONICAL_RELATIONSHIP_VERBS;
  return CANONICAL_RELATIONSHIP_VERBS.filter((entry) => entry.layer === layer);
}

export function resolveEdgeVerb(
  rawVerb: string | null,
  layer: GraphLayer | "all",
): CanonicalRelationshipVerb {
  const pool = verbsForLayer(layer);
  const trimmed = rawVerb?.trim().toUpperCase() ?? "";
  if (trimmed) {
    const matched = pool.find((entry) => entry.verb.toUpperCase() === trimmed);
    if (matched) return matched;
    const anyMatch = CANONICAL_VERB_BY_UPPER.get(trimmed);
    if (anyMatch && layer === "all") return anyMatch;
  }
  const preferred = pool.find((entry) => entry.verb === "IMPORTS") ?? pool[0];
  return preferred ?? CANONICAL_RELATIONSHIP_VERBS[0];
}

// buildRelationshipsTabSearch builds clean URL query params when switching tabs.
// Shared context (layer, source_tool, verb) carries forward when opening
// Sampled Edges; tab-only paging params reset cleanly so stale offsets or page
// sizes never leak across tabs.
export function buildRelationshipsTabSearch(
  current: URLSearchParams,
  nextTab: RelationshipsTabId,
  overrides?: {
    readonly layer?: GraphLayer | "all";
    readonly sourceTool?: string;
    readonly verb?: string;
  },
): URLSearchParams {
  const next = new URLSearchParams();
  const layer = overrides?.layer ?? parseGraphLayer(current.get("layer"));
  const sourceTool = (overrides?.sourceTool ?? current.get("source_tool") ?? "").trim();
  const verb = (overrides?.verb ?? current.get("verb") ?? "").trim();

  if (nextTab === "edges") {
    next.set("tab", "edges");
  }
  if (layer !== "all") {
    next.set("layer", layer);
  }
  if (verb) {
    next.set("verb", verb);
  }
  if (sourceTool) {
    next.set("source_tool", sourceTool);
  }
  return next;
}
