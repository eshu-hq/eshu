// pages/replatforming/replatformingTabState.ts
// Tab definitions and URL query helpers for the 5-tab /replatforming workbench:
//   1. posture   (default) — Rogue & IaC Coverage (GET /api/v0/replatforming/posture + rogue-resources)
//   2. migration (lazy)    — Cloud Migration Estimator (GCP / Azure / Kubernetes target readiness)
//   3. rollups   (lazy)    — AWS Drift Rollups (POST /api/v0/replatforming/rollups)
//   4. plans     (lazy)    — Terraform Import Plans (POST /api/v0/replatforming/plans)
//   5. ownership (lazy)    — Ownership Packets (POST /api/v0/replatforming/ownership-packets)

import { REPLATFORMING_MAX_OFFSET, REPLATFORMING_PATHS } from "../../api/replatforming";
import { REPLATFORMING_POSTURE_PATHS } from "../../api/replatformingPosture";

export type ReplatformingTabId = "posture" | "migration" | "rollups" | "plans" | "ownership";

export interface ReplatformingTabDef {
  readonly description: string;
  readonly id: ReplatformingTabId;
  readonly label: string;
}

export const REPLATFORMING_TABS: readonly ReplatformingTabDef[] = [
  {
    description: `Rogue unmanaged cloud resources vs Terraform, Terragrunt, Crossplane, and Kubernetes coverage (GET ${REPLATFORMING_POSTURE_PATHS.posture})`,
    id: "posture",
    label: "Rogue & IaC Coverage",
  },
  {
    description: `Cloud-to-cloud migration effort estimator (GCP, Azure, Kubernetes) across IaC-managed and rogue resources (GET ${REPLATFORMING_POSTURE_PATHS.posture})`,
    id: "migration",
    label: "Cloud Migration Estimator",
  },
  {
    description: `Bounded AWS drift and readiness rollups by account, environment, and service (POST ${REPLATFORMING_PATHS.rollups})`,
    id: "rollups",
    label: "Rollups & Readiness",
  },
  {
    description: `Migration packet items, Terraform import candidates, waves, and refusal reasons (POST ${REPLATFORMING_PATHS.plan})`,
    id: "plans",
    label: "Import Plans",
  },
  {
    description: `Owner, repository, and module candidates with missing evidence (POST ${REPLATFORMING_PATHS.ownership})`,
    id: "ownership",
    label: "Ownership Packets",
  },
];

export function isDriftScopedTab(tab: ReplatformingTabId): boolean {
  return tab === "rollups" || tab === "plans" || tab === "ownership";
}

export function parseReplatformingTab(
  raw: string | null,
  searchParams?: URLSearchParams,
): ReplatformingTabId {
  switch (raw?.trim().toLowerCase()) {
    case "posture":
      return "posture";
    case "migration":
      return "migration";
    case "rollups":
      return "rollups";
    case "plans":
      return "plans";
    case "ownership":
      return "ownership";
    default:
      if (
        searchParams &&
        (searchParams.has("scope_kind") ||
          searchParams.has("account_id") ||
          searchParams.has("scope_id"))
      ) {
        return "rollups";
      }
      return "posture";
  }
}

export function buildReplatformingTabSearch(
  current: URLSearchParams,
  nextTab: ReplatformingTabId,
): URLSearchParams {
  const next = new URLSearchParams(current);
  next.delete("offset");
  const hasDriftAnchor = next.has("scope_kind") || next.has("account_id") || next.has("scope_id");
  if (nextTab === "posture" && !hasDriftAnchor) next.delete("tab");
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
