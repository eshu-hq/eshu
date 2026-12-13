// mockApiIac.ts — Wire-faithful Playwright mocks for the /iac workbench (#12728).
//
// GET /api/v0/iac/resources mirrors go/internal/query/iac/resources.go: kind
// must be one of resource, module, data-source, state-resource, backend (else
// 400); limit defaults to 50 and must be 1..200; q/type/provider/module/
// repository filter server-side; rows are ordered by (name, id) and paged with
// the after_name/after_id keyset cursor; include_facets=true adds the summary,
// whose by_kind carries the three config kinds, plus state-resource and
// backend when the requested kind is one of those (inventory.go).
// GET /api/v0/terraform/providers and /modules are answered by the shared
// demoTerraformCatalog model, which mirrors terraform/catalog/request.go
// validation, version comparison, grouping, and the group_by-bound cursor.
// Validation failures use the plain querycontract.WriteError body
// ({error, detail}). mockApiIac.test.ts drives these bodies through the real
// console loaders.

import type { Route } from "playwright";
import { envelope } from "./mockApi.ts";
import { DEMO_IAC_RESOURCE_ROWS } from "../src/api/demoIacFixtures.ts";
import { terraformCatalogResponse } from "../src/api/demoTerraformCatalog.ts";

type Wire = Readonly<Record<string, unknown>>;

const KINDS = ["resource", "module", "data-source", "state-resource", "backend"];
const EXTENDED_KINDS = new Set(["state-resource", "backend"]);

export interface IacMockResponse {
  readonly body: unknown;
  readonly status: number;
}

/** Mock response for an /iac workbench request, or null for other routes. */
export function iacMockResponse(
  path: string,
  method: string,
  params: URLSearchParams,
): IacMockResponse | null {
  if (method !== "GET") return null;
  if (path === "/api/v0/iac/resources") return iacResources(params);
  const catalog = terraformCatalogResponse(path, params);
  if (catalog === null) return null;
  if (!catalog.ok) return badRequest(catalog.detail);
  const capability =
    path === "/api/v0/terraform/providers"
      ? "terraform_catalog.providers.list"
      : "terraform_catalog.modules.list";
  return { body: envelope(catalog.data, capability), status: 200 };
}

export async function handleIacRoute(
  route: Route,
  path: string,
  method: string,
  params: URLSearchParams,
): Promise<boolean> {
  const response = iacMockResponse(path, method, params);
  if (response === null) return false;
  await route.fulfill({
    body: JSON.stringify(response.body),
    contentType: "application/json",
    status: response.status,
  });
  return true;
}

function iacResources(params: URLSearchParams): IacMockResponse {
  const kind = text(params, "kind") || "resource";
  if (!KINDS.includes(kind)) {
    return badRequest(
      "kind must be one of: resource, module, data-source, state-resource, backend",
    );
  }
  const rawLimit = text(params, "limit");
  const limit = rawLimit === "" ? 50 : /^[+-]?\d+$/.test(rawLimit) ? Number(rawLimit) : NaN;
  if (!Number.isInteger(limit) || limit <= 0 || limit > 200) {
    return badRequest("limit must be between 1 and 200");
  }
  const query = text(params, "q").toLowerCase();
  const afterName = text(params, "after_name");
  const afterId = text(params, "after_id");
  const matches = DEMO_IAC_RESOURCE_ROWS.filter(
    (row) =>
      row.kind === kind &&
      equalsFilter(row.type, text(params, "type")) &&
      equalsFilter(row.provider, text(params, "provider")) &&
      moduleMatches(row, kind, text(params, "module")) &&
      equalsFilter(row.repo_id, text(params, "repository")) &&
      (query === "" || searchText(row).includes(query)),
  )
    .slice()
    .sort((a, b) => compareKey(str(a.name), str(a.id), str(b.name), str(b.id)));
  const remaining =
    afterName === "" || afterId === ""
      ? matches
      : matches.filter((row) => compareKey(str(row.name), str(row.id), afterName, afterId) > 0);
  const page = remaining.slice(0, limit);
  const truncated = remaining.length > limit;
  const last = page[page.length - 1];
  const body: Record<string, unknown> = {
    count: page.length,
    kind,
    limit,
    resources: page,
    truncated,
  };
  if (truncated && last !== undefined) {
    body.next_cursor = { after_id: str(last.id), after_name: str(last.name) };
  }
  if (text(params, "include_facets") === "true") body.summary = summary(kind);
  return { body: envelope(body, "iac_inventory.resources.list"), status: 200 };
}

function summary(kind: string): Wire {
  const kinds = EXTENDED_KINDS.has(kind) ? KINDS : KINDS.filter((k) => !EXTENDED_KINDS.has(k));
  const byKind: Record<string, number> = {};
  for (const entry of kinds) {
    byKind[entry] = DEMO_IAC_RESOURCE_ROWS.filter((row) => row.kind === entry).length;
  }
  const scoped = DEMO_IAC_RESOURCE_ROWS.filter((row) => kinds.includes(str(row.kind)));
  return {
    by_kind: byKind,
    facet_limit: 200,
    modules: facets(scoped, "module", false),
    providers: facets(scoped, "provider", true),
    repositories: facets(scoped, "repo_id", false),
    total: Object.values(byKind).reduce((sum, count) => sum + count, 0),
    truncated: {},
    types: facets(scoped, "type", true),
  };
}

function facets(rows: readonly Wire[], field: string, withKind: boolean): Wire[] {
  const counts = new Map<string, { kind: string; value: string; count: number }>();
  for (const row of rows) {
    const value = str(row[field]);
    if (value === "") continue;
    const key = withKind ? `${str(row.kind)}\u0001${value}` : value;
    const entry = counts.get(key) ?? { count: 0, kind: str(row.kind), value };
    counts.set(key, { ...entry, count: entry.count + 1 });
  }
  return [...counts.values()]
    .sort((a, b) => a.value.localeCompare(b.value))
    .map((entry) =>
      withKind
        ? { count: entry.count, kind: entry.kind, value: entry.value }
        : { count: entry.count, value: entry.value },
    );
}

// moduleMatches mirrors the handler: modules match their name exactly, while
// resources and data sources match the module."<name>". address prefix.
function moduleMatches(row: Wire, kind: string, module: string): boolean {
  if (module === "") return true;
  if (kind === "module") return row.name === module;
  return row.module === module || str(row.name).startsWith(`module."${module}".`);
}

function searchText(row: Wire): string {
  return ["name", "relative_path", "type", "provider", "module", "repo_id", "kind"]
    .map((field) => str(row[field]))
    .join(" ")
    .toLowerCase();
}

function equalsFilter(value: unknown, filter: string): boolean {
  return filter === "" || value === filter;
}

function badRequest(detail: string): IacMockResponse {
  return { body: { detail, error: "Bad Request" }, status: 400 };
}

function text(params: URLSearchParams, key: string): string {
  return (params.get(key) ?? "").trim();
}

function str(value: unknown): string {
  return typeof value === "string" ? value : "";
}

function compareKey(nameA: string, idA: string, nameB: string, idB: string): number {
  if (nameA !== nameB) return nameA < nameB ? -1 : 1;
  if (idA !== idB) return idA < idB ? -1 : 1;
  return 0;
}
