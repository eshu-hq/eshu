// pages/replatforming/replatformingTabState.ts
// Tab definitions and URL query helpers for the 3-tab /replatforming
// workbench (#12820). The submitted scope (scope_kind, account_id, region,
// scope_id, finding_kinds, limit) is shared across tabs; `offset` belongs to
// the active tab and is cleared on every tab switch.

import { REPLATFORMING_MAX_OFFSET, REPLATFORMING_PATHS } from "../../api/replatforming";

export type ReplatformingTabId = "rollups" | "plans" | "ownership";

export interface ReplatformingTabDef {
  readonly description: string;
  readonly id: ReplatformingTabId;
  readonly label: string;
}

export const REPLATFORMING_TABS: readonly ReplatformingTabDef[] = [
  {
    description: `Bounded drift and readiness rollups by account, environment, and service (POST ${REPLATFORMING_PATHS.rollups})`,
    id: "rollups",
    label: "Rollups & Readiness",
  },
  {
    description: `Migration packet items, import candidates, waves, and refusal reasons (POST ${REPLATFORMING_PATHS.plan})`,
    id: "plans",
    label: "Migration Plans",
  },
  {
    description: `Owner, repository, and module candidates with missing evidence (POST ${REPLATFORMING_PATHS.ownership})`,
    id: "ownership",
    label: "Ownership Packets",
  },
];

export function parseReplatformingTab(raw: string | null): ReplatformingTabId {
  switch (raw?.trim().toLowerCase()) {
    case "plans":
      return "plans";
    case "ownership":
      return "ownership";
    default:
      return "rollups";
  }
}

export function buildReplatformingTabSearch(
  current: URLSearchParams,
  nextTab: ReplatformingTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  next.delete("offset");
  if (nextTab === "rollups") next.delete("tab");
  else next.set("tab", nextTab);
  return next;
}

/** Parses the tab offset; anything outside [0, max] or non-numeric reads as 0. */
export function parseReplatformingOffset(raw: string | null): number {
  if (raw === null || raw.trim() === "") return 0;
  const value = Number(raw);
  if (!Number.isFinite(value)) return 0;
  const offset = Math.trunc(value);
  return offset >= 0 && offset <= REPLATFORMING_MAX_OFFSET ? offset : 0;
}

/** The offset Previous moves to: one page back, never below zero. */
export function previousReplatformingOffset(offset: number, limit: number): number {
  return Math.max(0, offset - Math.max(1, limit));
}
