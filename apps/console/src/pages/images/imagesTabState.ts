// pages/images/imagesTabState.ts
// URL query-param state, tab definitions, and formatting helpers for the
// 3-tab Container Images & Identities Workbench (#12771).

import type { ImageIdentityGroupBy } from "../../api/imageWorkbench";

export type ImagesWorkbenchTab = "inventory" | "identities" | "tag-history";

export const IMAGES_WORKBENCH_TABS: readonly {
  readonly id: ImagesWorkbenchTab;
  readonly label: string;
}[] = [
  { id: "inventory", label: "OCI Inventory" },
  { id: "identities", label: "Reducer Identities" },
  { id: "tag-history", label: "Tag History" },
];

export const IDENTITY_GROUP_BY_OPTIONS: readonly {
  readonly id: ImageIdentityGroupBy;
  readonly label: string;
}[] = [
  { id: "outcome", label: "Outcome" },
  { id: "identity_strength", label: "Identity strength" },
  { id: "repository_id", label: "OCI repository" },
];

export interface ImagesQueryState {
  readonly digest: string;
  readonly groupBy: ImageIdentityGroupBy;
  readonly imageRef: string;
  readonly limit: string;
  readonly outcome: string;
  readonly repositoryId: string;
  readonly sourceRepositoryId: string;
  readonly tab: ImagesWorkbenchTab;
  readonly tag: string;
}

const VALID_TABS = new Set<string>(IMAGES_WORKBENCH_TABS.map((t) => t.id));

export function tabFromSearch(params: URLSearchParams): ImagesWorkbenchTab {
  const raw = (params.get("tab") ?? "").trim().toLowerCase();
  return VALID_TABS.has(raw) ? (raw as ImagesWorkbenchTab) : "inventory";
}

function groupByFromSearch(params: URLSearchParams): ImageIdentityGroupBy {
  const raw = (params.get("group_by") ?? "").trim();
  if (raw === "identity_strength" || raw === "repository_id") return raw;
  return "outcome";
}

export function queryStateFromSearch(params: URLSearchParams): ImagesQueryState {
  return {
    tab: tabFromSearch(params),
    repositoryId: (params.get("repository_id") ?? "").trim(),
    tag: (params.get("tag") ?? "").trim(),
    digest: (params.get("digest") ?? "").trim(),
    imageRef: (params.get("image_ref") ?? "").trim(),
    sourceRepositoryId: (params.get("source_repository_id") ?? "").trim(),
    outcome: (params.get("outcome") ?? "").trim(),
    groupBy: groupByFromSearch(params),
    limit: (params.get("limit") ?? "50").trim() || "50",
  };
}

export function buildImagesSearchParams(
  current: URLSearchParams,
  patch: Readonly<Record<string, string | null | undefined>>,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const [key, value] of Object.entries(patch)) {
    const trimmed = (value ?? "").trim();
    if (
      trimmed === "" ||
      (key === "tab" && trimmed === "inventory") ||
      (key === "group_by" && trimmed === "outcome") ||
      (key === "limit" && trimmed === "50")
    ) {
      next.delete(key);
    } else {
      next.set(key, trimmed);
    }
  }
  return next;
}

export function clampImagesLimit(raw: string, fallback = 50, max = 200): number {
  const parsed = Number(raw.trim());
  if (!Number.isFinite(parsed)) return fallback;
  return Math.max(1, Math.min(max, Math.trunc(parsed)));
}

export function fmtBytes(n: number | null): string {
  if (n === null) return "—";
  if (n >= 1e9) return `${(n / 1e9).toFixed(2)} GB`;
  if (n >= 1e6) return `${(n / 1e6).toFixed(2)} MB`;
  if (n >= 1e3) return `${(n / 1e3).toFixed(1)} kB`;
  return `${n} B`;
}

export function shortDigest(digest: string): string {
  if (digest === "") return "—";
  const body = digest.startsWith("sha256:") ? digest.slice("sha256:".length) : digest;
  return body.length > 12
    ? `${digest.slice(0, digest.indexOf(":") + 1)}${body.slice(0, 12)}…`
    : digest;
}

export function formatImageLabel(value: string): string {
  return value.replace(/_/g, " ");
}

export function isValidOciRepoId(repositoryId: string): boolean {
  return repositoryId.trim().startsWith("oci-registry://");
}

export function identityBadgeTone(value: string): "teal" | "warn" | "crit" | "neutral" {
  const norm = value.trim().toLowerCase();
  if (norm === "exact_digest" || norm === "digest_pinned" || norm === "oci_config_source_label") {
    return "teal";
  }
  if (norm === "tag_resolved" || norm === "mutable_tag" || norm === "ci_run_commit") {
    return "warn";
  }
  if (norm === "mutated" || norm === "unresolved" || norm === "ambiguous") return "crit";
  return "neutral";
}

export function hasIdentityScopeAnchor(query: ImagesQueryState): boolean {
  return Boolean(
    query.digest ||
    query.imageRef ||
    query.sourceRepositoryId ||
    query.repositoryId ||
    query.outcome,
  );
}
