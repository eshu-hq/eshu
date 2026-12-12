// pages/dependencies/dependencyTruth.ts
// Shared truth and freshness chip mapping for the Dependencies workbench tabs.
import type { EshuTruth, TruthLevel } from "../../api/envelope";
import type { UiFresh, UiTruth } from "../../console/types";

// uiTruth maps the envelope truth level onto the chip vocabulary.
export function uiTruth(level: TruthLevel | undefined): UiTruth {
  if (level === "exact") return "exact";
  if (level === "derived") return "derived";
  return "inferred";
}

// uiFresh maps the envelope freshness state onto the chip vocabulary.
export function uiFresh(truth: EshuTruth | null): UiFresh {
  const state = truth?.freshness.state;
  if (state === "fresh") return "fresh";
  if (state === "building") return "lagging";
  return "stale";
}

// errorMessage renders a caught load failure as operator-readable text.
export function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : "failed";
}
