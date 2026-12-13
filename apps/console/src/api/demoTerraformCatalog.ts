// api/demoTerraformCatalog.ts
// In-memory model of the Terraform catalog handlers (#12728), used by demo
// mode (demoRouter.ts) and the mocked browser suites (e2e/mockApiIac.ts). It
// mirrors go/internal/query/terraform/catalog/request.go validation (closed
// source_kind and group_by sets, version_below XOR major_below, limit 1..200
// default 50, a group_by-bound opaque cursor) and the reader semantics in
// go/internal/storage/postgres/terraform/catalog: only exact/partial specs
// with enough precision compare below a bound; the rest are counted in
// excluded_from_comparison and named in partial_reasons.
import { DEMO_TERRAFORM_MODULE_ROWS, DEMO_TERRAFORM_PROVIDER_ROWS } from "./demoIacFixtures";

type Wire = Readonly<Record<string, unknown>>;
type Bounds = readonly number[];

export type CatalogResult =
  | { readonly ok: true; readonly data: Wire }
  | { readonly ok: false; readonly detail: string };

interface Grouping {
  readonly key: (row: Wire) => string;
  readonly build: (rows: readonly Wire[], all: readonly Wire[]) => Wire;
}

const PROVIDER_KINDS = ["lockfile", "required_providers", "provider_block", "applied_state"];
const MODULE_KINDS = ["registry", "git", "local"];

export function terraformCatalogResponse(
  path: string,
  params: URLSearchParams,
): CatalogResult | null {
  if (path === "/api/v0/terraform/providers") return providers(params);
  if (path === "/api/v0/terraform/modules") return modules(params);
  return null;
}

function providers(params: URLSearchParams): CatalogResult {
  const rawSource = text(params, "provider_source");
  const repoId = text(params, "repo_id");
  const sourceKind = text(params, "source_kind");
  const groupBy = text(params, "group_by") || "none";
  if (rawSource.length > 512) return fail("provider_source exceeds maximum length");
  if (repoId.length > 512) return fail("repo_id exceeds maximum length");
  if (sourceKind !== "" && !PROVIDER_KINDS.includes(sourceKind)) {
    return fail(
      "source_kind must be one of lockfile, required_providers, provider_block, applied_state",
    );
  }
  if (!["none", "provider_source", "version", "repo"].includes(groupBy)) {
    return fail("group_by must be one of none, provider_source, version, repo");
  }
  const bounds = parseBounds(text(params, "version_below"), text(params, "major_below"));
  if (typeof bounds === "string") return fail(bounds);
  const source = rawSource === "" ? "" : normalizeProviderSource(rawSource);
  const base = DEMO_TERRAFORM_PROVIDER_ROWS.filter(
    (row) =>
      (source === "" || row.provider_source === source) &&
      (repoId === "" || row.repo_id === repoId) &&
      (sourceKind === "" || row.source_kind === sourceKind),
  );
  const echo: Record<string, string> = { group_by: groupBy };
  if (source !== "") echo.provider_source = source;
  if (repoId !== "") echo.repo_id = repoId;
  if (sourceKind !== "") echo.source_kind = sourceKind;
  return catalogPage(params, base, bounds, groupBy, echo, "terraform_provider", "providers", {
    none: { build: (rows) => rows[0] ?? {}, key: providerOrder },
    provider_source: {
      build: (rows) => ({
        declaration_count: rows.length,
        exact_count: rows.filter((row) => row.spec_kind === "exact").length,
        max_version: versionEdge(rows, "max"),
        min_version: versionEdge(rows, "min"),
        provider_source: rows[0]?.provider_source,
        repo_count: new Set(rows.map((row) => row.repo_id).filter((id) => id !== "")).size,
      }),
      key: (row) => str(row.provider_source),
    },
    repo: {
      build: (rows) => ({
        declaration_count: rows.length,
        provider_source: rows[0]?.provider_source,
        repo_id: rows[0]?.repo_id,
        source_kinds: [...new Set(rows.map((row) => str(row.source_kind)))].sort(),
      }),
      key: (row) => `${str(row.repo_id)}\u0001${str(row.provider_source)}`,
    },
    version: {
      build: (rows) => ({
        ...semverFields(rows[0] ?? {}),
        declaration_count: rows.length,
        provider_source: rows[0]?.provider_source,
        repo_count: new Set(rows.map((row) => row.repo_id).filter((id) => id !== "")).size,
      }),
      key: (row) => `${str(row.provider_source)}\u0001${versionKey(row)}`,
    },
  });
}

function modules(params: URLSearchParams): CatalogResult {
  const rawSource = text(params, "source");
  const repoId = text(params, "repo_id");
  const sourceKind = text(params, "source_kind");
  const groupBy = text(params, "group_by") || "none";
  if (rawSource.length > 512 || repoId.length > 512) {
    return fail("source and repo_id must be at most 512 characters");
  }
  if (sourceKind !== "" && !MODULE_KINDS.includes(sourceKind)) {
    return fail("source_kind must be one of registry, git, local");
  }
  if (!["none", "source", "source_version", "repo"].includes(groupBy)) {
    return fail("group_by must be one of none, source, source_version, repo");
  }
  const bounds = parseBounds(text(params, "version_below"), "");
  if (typeof bounds === "string") return fail(bounds);
  const source = rawSource.replace(/^git::https:\/\//, "").replace(/\?ref=.*$/, "");
  const base = DEMO_TERRAFORM_MODULE_ROWS.filter(
    (row) =>
      (source === "" || row.normalized_source === source || row.source === rawSource) &&
      (repoId === "" || row.repo_id === repoId) &&
      (sourceKind === "" || row.source_kind === sourceKind),
  );
  const consumers = (rows: readonly Wire[], all: readonly Wire[]): number => {
    const sources = new Set(rows.map((row) => row.normalized_source));
    return new Set(all.filter((row) => sources.has(row.normalized_source)).map((r) => r.repo_id))
      .size;
  };
  const echo: Record<string, string> = { group_by: groupBy };
  if (source !== "") echo.source = source;
  if (sourceKind !== "") echo.source_kind = sourceKind;
  if (repoId !== "") echo.repo_id = repoId;
  const sourceGroup = (rows: readonly Wire[], all: readonly Wire[]): Wire => {
    const first: Wire = rows[0] ?? {};
    return {
      consumer_count: consumers(rows, all),
      declaration_count: rows.length,
      normalized_source: first.normalized_source,
      source_kind: first.source_kind,
      ...(typeof first.resolved_repo_id === "string"
        ? { resolved_repo_id: first.resolved_repo_id }
        : {}),
    };
  };
  return catalogPage(params, base, bounds, groupBy, echo, "terraform_module", "modules", {
    none: {
      build: (rows, all) => ({ ...(rows[0] ?? {}), consumer_count: consumers(rows, all) }),
      key: (row) =>
        [row.normalized_source, row.repo_id, row.relative_path, pad(row.line_number)].join(
          "\u0001",
        ),
    },
    repo: {
      build: (rows, all) => ({ ...sourceGroup(rows, all), repo_id: rows[0]?.repo_id }),
      key: (row) => `${str(row.repo_id)}\u0001${str(row.normalized_source)}`,
    },
    source: { build: sourceGroup, key: (row) => str(row.normalized_source) },
    source_version: {
      build: (rows, all) => ({ ...sourceGroup(rows, all), ...semverFields(rows[0] ?? {}) }),
      key: (row) => `${str(row.normalized_source)}\u0001${versionKey(row)}`,
    },
  });
}

function catalogPage(
  params: URLSearchParams,
  base: readonly Wire[],
  bounds: Bounds,
  groupBy: string,
  echo: Record<string, string>,
  reasonPrefix: string,
  rowsField: string,
  groupings: Readonly<Record<string, Grouping>>,
): CatalogResult {
  const rawLimit = text(params, "limit");
  const limit = rawLimit === "" ? 50 : /^[+-]?\d+$/.test(rawLimit) ? Number(rawLimit) : NaN;
  if (!Number.isInteger(limit) || limit < 1 || limit > 200) {
    return fail("limit must be an integer between 1 and 200");
  }
  const cursor = text(params, "cursor");
  const after = cursor === "" ? null : decodeCursor(cursor, groupBy);
  if (after === undefined) return fail("cursor is invalid or does not match group_by");
  const grouping = groupings[groupBy] ?? groupings.none;
  if (grouping === undefined) return fail("group_by is invalid");
  const compared = bounds.length === 0 ? base : base.filter((row) => below(row, bounds));
  const buckets = new Map<string, Wire[]>();
  for (const row of compared) {
    const key = grouping.key(row);
    buckets.set(key, [...(buckets.get(key) ?? []), row]);
  }
  const keys = [...buckets.keys()].sort().filter((key) => after === null || key > after);
  const pageKeys = keys.slice(0, limit);
  const items = pageKeys.map((key) => grouping.build(buckets.get(key) ?? [], base));
  const bySpecKind: Record<string, number> = {};
  if (bounds.length > 0) {
    for (const row of base.filter((entry) => undecided(entry, bounds))) {
      const kind = str(row.spec_kind);
      bySpecKind[kind] = (bySpecKind[kind] ?? 0) + 1;
    }
    echo.version_below = bounds.join(".");
  }
  const excludedTotal = Object.values(bySpecKind).reduce((sum, count) => sum + count, 0);
  const truncated = keys.length > limit;
  const last = pageKeys[pageKeys.length - 1];
  return {
    data: {
      [rowsField]: groupBy === "none" ? items : [],
      count: items.length,
      excluded_from_comparison: { by_spec_kind: bySpecKind, total: excludedTotal },
      filters: echo,
      group_by: groupBy,
      groups: groupBy === "none" ? [] : items,
      limit,
      partial_reasons: Object.keys(bySpecKind)
        .sort()
        .map((kind) => `${reasonPrefix}_${kind}_specs_excluded`),
      truncated,
      ...(truncated && last !== undefined ? { next_cursor: encodeCursor(groupBy, last) } : {}),
    },
    ok: true,
  };
}

function parseBounds(versionBelow: string, majorBelow: string): Bounds | string {
  if (versionBelow !== "" && majorBelow !== "")
    return "send major_below or version_below, not both";
  if (majorBelow !== "") {
    return /^\d{1,9}$/.test(majorBelow)
      ? [Number(majorBelow)]
      : "major_below must be a non-negative integer";
  }
  if (versionBelow === "") return [];
  const parts = versionBelow.split(".");
  if (parts.length > 3) return "version_below takes at most major.minor.patch";
  if (parts.some((part) => !/^\d{1,9}$/.test(part))) {
    return "version_below must be digits separated by dots, such as 5, 5.10, or 5.10.3";
  }
  return parts.map(Number);
}

function below(row: Wire, bounds: Bounds): boolean {
  const [major, minor, patch] = [
    num(row.version_major),
    num(row.version_minor),
    num(row.version_patch),
  ];
  if ((row.spec_kind !== "exact" && row.spec_kind !== "partial") || major === null) return false;
  const [b0 = 0, b1 = 0, b2 = 0] = bounds;
  if (bounds.length === 1) return major < b0;
  if (major < b0) return true;
  if (major !== b0 || minor === null) return false;
  if (bounds.length === 2) return minor < b1;
  return minor < b1 || (minor === b1 && patch !== null && patch < b2);
}

function undecided(row: Wire, bounds: Bounds): boolean {
  const [major, minor, patch] = [
    num(row.version_major),
    num(row.version_minor),
    num(row.version_patch),
  ];
  if ((row.spec_kind !== "exact" && row.spec_kind !== "partial") || major === null) return true;
  if (bounds.length >= 2 && major === bounds[0] && minor === null) return true;
  return bounds.length >= 3 && major === bounds[0] && minor === bounds[1] && patch === null;
}

// versionEdge mirrors the reader's ARRAY_AGG ordering: ascending for the
// minimum and descending for the maximum, both NULLS LAST, so a partial spec
// (null patch) never outranks a fuller version with the same prefix.
function versionEdge(rows: readonly Wire[], edge: "min" | "max"): string {
  const sign = edge === "min" ? 1 : -1;
  const part = (value: unknown): number => num(value) ?? sign * Number.POSITIVE_INFINITY;
  const parsed = rows
    .filter(
      (row) =>
        (row.spec_kind === "exact" || row.spec_kind === "partial") &&
        num(row.version_major) !== null,
    )
    .sort((a, b) => {
      for (const field of ["version_major", "version_minor", "version_patch"]) {
        const delta = part(a[field]) - part(b[field]);
        // Two nulls give Infinity - Infinity (NaN): treat them as equal.
        if (delta !== 0 && !Number.isNaN(delta)) return sign * delta;
      }
      return sign * str(a.raw_version).localeCompare(str(b.raw_version));
    });
  const pick = parsed[0];
  return pick === undefined ? "" : str(pick.raw_version);
}

function semverFields(row: Wire): Wire {
  return {
    raw_version: row.raw_version,
    spec_kind: row.spec_kind,
    version_major: row.version_major,
    version_minor: row.version_minor,
    version_patch: row.version_patch,
  };
}

function providerOrder(row: Wire): string {
  return [
    row.provider_source,
    row.repo_id,
    row.source_kind,
    row.relative_path,
    pad(row.line_number),
    row.provider_name,
    row.provider_alias ?? "",
  ].join("\u0001");
}

function versionKey(row: Wire): string {
  const part = (value: unknown): string => pad((num(value) ?? -1) + 1);
  return [
    part(row.version_major),
    part(row.version_minor),
    part(row.version_patch),
    str(row.raw_version),
    str(row.spec_kind),
  ].join("\u0001");
}

function normalizeProviderSource(source: string): string {
  const cleaned = source
    .trim()
    .replace(/^["']+|["']+$/g, "")
    .replace(/^\/+|\/+$/g, "")
    .toLowerCase();
  if (cleaned === "") return "";
  const parts = cleaned.split("/").filter((part) => part !== "");
  if (parts.length === 1) return `registry.terraform.io/hashicorp/${parts[0]}`;
  if (parts.length === 2) return `registry.terraform.io/${parts[0]}/${parts[1]}`;
  return parts.join("/");
}

function encodeCursor(groupBy: string, after: string): string {
  const bytes = new TextEncoder().encode(JSON.stringify({ a: after, gb: groupBy }));
  return btoa(String.fromCharCode(...bytes))
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
}

// decodeCursor returns the key to resume after, or undefined when the token is
// malformed or was issued for a different group_by (the Go handler's 400).
function decodeCursor(token: string, groupBy: string): string | undefined {
  try {
    const binary = atob(token.replace(/-/g, "+").replace(/_/g, "/"));
    const json = new TextDecoder().decode(Uint8Array.from(binary, (char) => char.charCodeAt(0)));
    const parsed = JSON.parse(json) as { readonly a?: unknown; readonly gb?: unknown };
    return parsed.gb === groupBy && typeof parsed.a === "string" ? parsed.a : undefined;
  } catch {
    return undefined;
  }
}

function fail(detail: string): CatalogResult {
  return { detail, ok: false };
}

function text(params: URLSearchParams, key: string): string {
  return (params.get(key) ?? "").trim();
}

function str(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function num(value: unknown): number | null {
  return typeof value === "number" && Number.isInteger(value) ? value : null;
}

function pad(value: unknown): string {
  return String(typeof value === "number" ? value : 0).padStart(10, "0");
}
