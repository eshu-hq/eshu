// pages/deadCode/deadCodeTabState.ts
// Tab definitions, URL query state helpers, and badge tones for the
// 3-tab /dead-code workbench (#12806).

import { DEAD_CODE_INVESTIGATION_MAX_OFFSET, DEAD_CODE_MAX_OFFSET } from "../../api/deadCode";
import type { CrossRepoEvidenceDetail, DeadCodeSourceHandle } from "../../api/deadCodeWorkbench";

export type BadgeTone = "neutral" | "teal" | "ember" | "crit" | "warn" | "violet";

export type DeadCodeTabId = "scan" | "cross-repo" | "investigate";

export interface DeadCodeTabDef {
  readonly description: string;
  readonly id: DeadCodeTabId;
  readonly label: string;
}

export const DEFAULT_DEAD_CODE_LIMIT = 25;

export const DEAD_CODE_CANDIDATE_KINDS = [
  "Function",
  "Class",
  "Struct",
  "Interface",
  "Trait",
  "SqlFunction",
] as const;

export const DEAD_CODE_TABS: readonly DeadCodeTabDef[] = [
  {
    description: "Bounded single-repository or corpus dead-code scan (POST /api/v0/code/dead-code)",
    id: "scan",
    label: "Repository Scan",
  },
  {
    description:
      "Cross-repository liveness classification with consumer evidence and coverage gaps (POST /api/v0/code/dead-code/cross-repo)",
    id: "cross-repo",
    label: "Cross-Repo Liveness",
  },
  {
    description:
      "Cleanup-ready vs ambiguous vs suppressed buckets, root policy, maturity, and drill-down calls (POST /api/v0/code/dead-code/investigate)",
    id: "investigate",
    label: "Investigation Packet",
  },
];

export const DEAD_CODE_TAB_SCOPED_KEYS: readonly string[] = [
  "candidate_kind",
  "consumer_repo_ids",
  "evidence_detail",
  "exclude_decorated_with",
  "language",
  "limit",
  "offset",
  "q",
  "repo_id",
];

export function parseDeadCodeTab(raw: string | null): DeadCodeTabId {
  switch (raw?.trim().toLowerCase()) {
    case "cross-repo":
      return "cross-repo";
    case "investigate":
      return "investigate";
    default:
      return "scan";
  }
}

export function buildDeadCodeTabSearch(
  current: URLSearchParams,
  nextTab: DeadCodeTabId,
  preserve?: { readonly language?: string; readonly repoId?: string },
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of DEAD_CODE_TAB_SCOPED_KEYS) {
    next.delete(key);
  }
  if (nextTab === "scan") {
    next.delete("tab");
  } else {
    next.set("tab", nextTab);
  }
  const repoId = preserve?.repoId?.trim();
  if (repoId) next.set("repo_id", repoId);
  const language = preserve?.language?.trim();
  if (language) next.set("language", language);
  return next;
}

export function candidateKindFromValue(value: string | null | undefined): string {
  const normalized = value?.trim() ?? "";
  return (
    DEAD_CODE_CANDIDATE_KINDS.find(
      (candidateKind) => candidateKind.toLowerCase() === normalized.toLowerCase(),
    ) ?? ""
  );
}

export function parsePositiveLimit(
  raw: string | null,
  fallback = DEFAULT_DEAD_CODE_LIMIT,
  max = 500,
): number {
  if (raw === null || raw.trim() === "") return fallback;
  const n = Number(raw);
  if (!Number.isFinite(n)) return fallback;
  const i = Math.trunc(n);
  return i >= 1 && i <= max ? i : fallback;
}

export function parseBoundedOffset(raw: string | null, max = DEAD_CODE_MAX_OFFSET): number {
  if (raw === null || raw.trim() === "") return 0;
  const n = Number(raw);
  if (!Number.isFinite(n)) return 0;
  const i = Math.trunc(n);
  return i >= 0 && i <= max ? i : 0;
}

export function parseInvestigationOffset(raw: string | null): number {
  return parseBoundedOffset(raw, DEAD_CODE_INVESTIGATION_MAX_OFFSET);
}

export function parseEvidenceDetail(raw: string | null): CrossRepoEvidenceDetail {
  return raw?.trim().toLowerCase() === "full" ? "full" : "handles";
}

export function parseCsvParam(raw: string | null): readonly string[] {
  if (!raw) return [];
  return raw
    .split(",")
    .map((item) => item.trim())
    .filter((item) => item.length > 0);
}

export function formatCsvParam(items: readonly string[]): string {
  return items
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
    .join(", ");
}

export function sourceLinkFromHandle(
  handle: DeadCodeSourceHandle | null,
  fallback: {
    readonly endLine?: number;
    readonly filePath?: string;
    readonly repoId?: string;
    readonly startLine?: number;
  },
): string | null {
  const repoId = (handle?.repoId || fallback.repoId || "").trim();
  const path = (handle?.relativePath || fallback.filePath || "").trim();
  if (!repoId || !path) return null;
  const params = new URLSearchParams({ path });
  const start = handle?.startLine || fallback.startLine || 0;
  const end = handle?.endLine || fallback.endLine || 0;
  if (start > 0) params.set("lineStart", String(start));
  if (end > 0) params.set("lineEnd", String(end));
  return `/repositories/${encodeURIComponent(repoId)}/source?${params.toString()}`;
}

export function codeGraphLinkForEntity(repoId: string, entityId: string): string {
  const r = repoId.trim();
  const e = entityId.trim();
  if (r && e) {
    const params = new URLSearchParams({ entity_id: e, repo_id: r });
    return `/code-graph?${params.toString()}`;
  }
  return `/code-graph?candidate=${encodeURIComponent(e || r)}`;
}

export function crossRepoBucketTone(bucket: string): BadgeTone {
  switch (bucket) {
    case "dead":
      return "crit";
    case "live_by_consumer":
      return "teal";
    case "unknown":
    case "unknown_needs_evidence":
      return "warn";
    case "suppressed":
    case "excluded":
      return "violet";
    default:
      return "neutral";
  }
}

export function investigationBucketTone(bucket: string): BadgeTone {
  switch (bucket) {
    case "cleanup_ready":
    case "unused":
      return "ember";
    case "ambiguous":
      return "warn";
    case "suppressed":
    case "excluded":
      return "violet";
    default:
      return "neutral";
  }
}

export function maturityTone(level: string): BadgeTone {
  switch (level.trim().toLowerCase()) {
    case "exact":
      return "teal";
    case "derived":
      return "ember";
    case "experimental":
      return "warn";
    default:
      return "neutral";
  }
}
