// pages/serviceStory/serviceStoryTabState.ts
// Tab definitions and URL parameter helpers for the /service-story workbench
// (#12802). The service name lives in the route path; tab, list, lane, section,
// offset, and limit live in the query string so deep links stay clean.

export type ServiceStoryTabId = "story" | "lanes" | "context";

export interface ServiceStoryTabDef {
  readonly description: string;
  readonly id: ServiceStoryTabId;
  readonly label: string;
}

export const SERVICE_STORY_TABS: readonly ServiceStoryTabDef[] = [
  {
    description: "Interactive code-to-cloud evidence graph with relationship evidence",
    id: "story",
    label: "Story & Evidence Graph",
  },
  {
    description: "Derived visualization nodes and edges grouped into delivery lanes",
    id: "lanes",
    label: "Derived Lanes",
  },
  {
    description: "Runtime instances, entrypoints, hostnames, and downstream repositories",
    id: "context",
    label: "Context & Instances",
  },
];

// Keys that only make sense inside one tab; cleared on a tab switch.
export const SERVICE_STORY_TAB_SCOPED_KEYS: readonly string[] = [
  "lane",
  "limit",
  "list",
  "offset",
  "section",
];

export const SERVICE_STORY_PAGE_SIZES: readonly number[] = [10, 25, 50];
export const SERVICE_STORY_DEFAULT_PAGE_SIZE = 25;

export function parseServiceStoryTab(raw: string | null): ServiceStoryTabId {
  switch (raw?.trim().toLowerCase()) {
    case "lanes":
      return "lanes";
    case "context":
      return "context";
    default:
      return "story";
  }
}

export function parsePageSize(raw: string | null): number {
  const parsed = Number.parseInt(raw ?? "", 10);
  return SERVICE_STORY_PAGE_SIZES.includes(parsed) ? parsed : SERVICE_STORY_DEFAULT_PAGE_SIZE;
}

export function parseOffset(raw: string | null): number {
  const parsed = Number.parseInt(raw ?? "", 10);
  return Number.isFinite(parsed) && parsed > 0 ? parsed : 0;
}

// buildServiceStoryTabSearch returns the query string for a tab switch: tab
// scoped keys are dropped and the default tab is omitted so URLs stay clean.
export function buildServiceStoryTabSearch(
  current: URLSearchParams,
  nextTab: ServiceStoryTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of SERVICE_STORY_TAB_SCOPED_KEYS) {
    next.delete(key);
  }
  if (nextTab === "story") {
    next.delete("tab");
  } else {
    next.set("tab", nextTab);
  }
  return next;
}

// withParam sets or removes one query key; empty values and defaults drop out.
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

// pageWindow clamps a client-side window over rows the server already returned.
// The Go story and context routes accept no paging parameters, so the console
// never sends limit/offset; it only slices the bounded rows.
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
