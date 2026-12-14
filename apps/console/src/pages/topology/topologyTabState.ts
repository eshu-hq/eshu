// pages/topology/topologyTabState.ts
// Tab definitions and URL query-parameter helpers for the /topology workbench
// (#12819). Service selection (?service=) persists across tab switches while
// tab-scoped section/paging parameters reset cleanly when switching tabs.

export type TopologyTabId = "canvas" | "network" | "dependencies" | "derived";

export interface TopologyTabDef {
  readonly description: string;
  readonly id: TopologyTabId;
  readonly label: string;
}

export const TOPOLOGY_TABS: readonly TopologyTabDef[] = [
  {
    description: "Interactive service-level code-to-cloud topology graph from story and context",
    id: "canvas",
    label: "Service Topology Canvas",
  },
  {
    description: "Ingress and egress network paths, entrypoints, hostnames, and runtime platforms",
    id: "network",
    label: "Network Paths & Entrypoints",
  },
  {
    description:
      "Upstream dependencies, dependents, consumer repositories, and repository drill-downs",
    id: "dependencies",
    label: "Upstream & Downstream Dependencies",
  },
  {
    description:
      "Bounded service-story lanes and edges derived via POST /api/v0/visualizations/derive",
    id: "derived",
    label: "Derived Lanes",
  },
];

export const TOPOLOGY_TAB_SCOPED_KEYS: readonly string[] = [
  "downstream_read_limit",
  "lane",
  "limit",
  "list",
  "offset",
  "section",
];

export const TOPOLOGY_PAGE_SIZES: readonly number[] = [10, 25, 50];
export const TOPOLOGY_DEFAULT_PAGE_SIZE = 25;

export const TOPOLOGY_CATALOG_PAGE_SIZES: readonly number[] = [25, 50, 100];
export const TOPOLOGY_DEFAULT_CATALOG_PAGE_SIZE = 50;

export const TOPOLOGY_DOWNSTREAM_READ_LIMITS: readonly number[] = [25, 50, 100];

export function parseTopologyTab(raw: string | null): TopologyTabId {
  switch (raw?.trim().toLowerCase()) {
    case "network":
      return "network";
    case "dependencies":
      return "dependencies";
    case "derived":
      return "derived";
    default:
      return "canvas";
  }
}

export function parsePageSize(raw: string | null): number {
  const parsed = Number.parseInt(raw ?? "", 10);
  return TOPOLOGY_PAGE_SIZES.includes(parsed) ? parsed : TOPOLOGY_DEFAULT_PAGE_SIZE;
}

export function parseCatalogPageSize(raw: string | null): number {
  const parsed = Number.parseInt(raw ?? "", 10);
  return TOPOLOGY_CATALOG_PAGE_SIZES.includes(parsed) ? parsed : TOPOLOGY_DEFAULT_CATALOG_PAGE_SIZE;
}

export function parseNonNegativeInt(raw: string | null, max = 10000): number {
  const parsed = Number.parseInt(raw ?? "", 10);
  if (!Number.isFinite(parsed) || parsed < 0) return 0;
  return Math.min(max, parsed);
}

export function parseDownstreamReadLimit(raw: string | null): number {
  const parsed = Number.parseInt(raw ?? "", 10);
  return TOPOLOGY_DOWNSTREAM_READ_LIMITS.includes(parsed) ? parsed : 0;
}

export function buildTopologyTabSearch(
  current: URLSearchParams,
  nextTab: TopologyTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of TOPOLOGY_TAB_SCOPED_KEYS) {
    next.delete(key);
  }
  if (nextTab === "canvas") {
    next.delete("tab");
  } else {
    next.set("tab", nextTab);
  }
  return next;
}

export function withParams(
  current: URLSearchParams,
  updates: Readonly<Record<string, string | null>>,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const [key, value] of Object.entries(updates)) {
    if (value === null || value === "") {
      next.delete(key);
    } else {
      next.set(key, value);
    }
  }
  return next;
}

export interface PageWindow {
  readonly end: number;
  readonly hasNext: boolean;
  readonly hasPrevious: boolean;
  readonly nextOffset: number;
  readonly previousOffset: number;
  readonly start: number;
  readonly total: number;
}

export function pageWindow(total: number, offset: number, size: number): PageWindow {
  const start = total === 0 ? 0 : Math.min(offset, Math.max(0, total - 1));
  const end = Math.min(total, start + size);
  return {
    end,
    hasNext: end < total,
    hasPrevious: start > 0,
    nextOffset: end,
    previousOffset: Math.max(0, start - size),
    start,
    total,
  };
}
