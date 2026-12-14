// pages/explorer/explorerTabState.ts
// Tab definitions and URL helpers for the /explorer workbench (#12816). The
// query string carries tab, q (the entity search), entity_id (the Context
// tab's entity), and the tab-scoped offset/limit paging keys.

export type ExplorerTabId = "graph" | "matches" | "context";

export interface ExplorerTabDef {
  readonly description: string;
  readonly id: ExplorerTabId;
  readonly label: string;
}

export const EXPLORER_TABS: readonly ExplorerTabDef[] = [
  {
    description: "Interactive relationship graph with the node inspector",
    id: "graph",
    label: "Graph Explorer",
  },
  {
    description: "Every indexed entity matching the search, paged by POST /api/v0/entities/resolve",
    id: "matches",
    label: "Entity Matches",
  },
  {
    description: "One entity's relationships from GET /api/v0/entities/{entity_id}/context",
    id: "context",
    label: "Context & Relations",
  },
];

// Paging keys only make sense inside one tab; a tab switch clears them.
export const EXPLORER_TAB_SCOPED_KEYS: readonly string[] = ["limit", "offset"];

export const MATCH_PAGE_SIZES: readonly number[] = [10, 25, 50];
export const CONTEXT_PAGE_SIZES: readonly number[] = [10, 25, 50];

export function parseExplorerTab(value: string | null): ExplorerTabId {
  return EXPLORER_TABS.some((tab) => tab.id === value) ? (value as ExplorerTabId) : "graph";
}

export function buildExplorerTabSearch(
  current: URLSearchParams,
  tab: ExplorerTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of EXPLORER_TAB_SCOPED_KEYS) next.delete(key);
  if (tab === "graph") next.delete("tab");
  else next.set("tab", tab);
  return next;
}

// withParams returns a copy of current with each key set, or removed when its
// value is null or empty.
export function withParams(
  current: URLSearchParams,
  updates: Readonly<Record<string, string | number | null>>,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const [key, value] of Object.entries(updates)) {
    if (value === null || value === "") next.delete(key);
    else next.set(key, String(value));
  }
  return next;
}

// parseOffset reads a non-negative integer offset, clamped to max.
export function parseOffset(value: string | null, max: number): number {
  const parsed = Number(value);
  if (!Number.isInteger(parsed) || parsed < 0) return 0;
  return Math.min(parsed, max);
}

// parsePageSize accepts only the offered sizes so a hand-edited URL cannot ask
// for more rows than the tab offers.
export function parsePageSize(
  value: string | null,
  sizes: readonly number[],
  fallback: number,
): number {
  const parsed = Number(value);
  return sizes.includes(parsed) ? parsed : fallback;
}

export interface ExplorerParamsControl {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (next: URLSearchParams) => void;
}
