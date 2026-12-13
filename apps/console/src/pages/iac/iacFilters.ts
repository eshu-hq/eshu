// pages/iac/iacFilters.ts
// URL-owned state for the /iac workbench (#12728). The Resources tab owns
// q/kind/type/provider/module/repository; the active tab is ?tab= and is
// omitted for the default Resources tab so existing /iac links keep working.
// The catalog tabs keep their filters in panel state because they share
// parameter names (source_kind, repo_id, group_by) whose allowed values differ.
import { isIacResourceKind } from "../../api/iacResources";
import type { IacResourceKind } from "../../api/iacResources";
import type { IacResourceRow } from "../../console/types";

export interface IacFilters {
  readonly kind: IacResourceKind;
  readonly type: string;
  readonly provider: string;
  readonly module: string;
  readonly repository: string;
}

export interface IacViewState {
  readonly filters: IacFilters;
  readonly query: string;
}

export type IacTab = "resources" | "providers" | "modules";

export const IAC_TABS: readonly { readonly id: IacTab; readonly label: string }[] = [
  { id: "resources", label: "Resources" },
  { id: "providers", label: "Provider catalog" },
  { id: "modules", label: "Module catalog" },
];

const KIND_LABELS: Readonly<Record<IacResourceKind, string>> = {
  backend: "Backends",
  "data-source": "Data sources",
  module: "Modules",
  resource: "Resources",
  "state-resource": "State resources",
};

/** Plural display label for an IaC kind. */
export function iacKindLabel(kind: IacResourceKind): string {
  return KIND_LABELS[kind];
}

export function iacTabFromSearch(params: URLSearchParams): IacTab {
  const raw = params.get("tab");
  return raw === "providers" || raw === "modules" ? raw : "resources";
}

/** Returns params with the tab set, dropping ?tab= for the default tab. */
export function iacSearchWithTab(params: URLSearchParams, tab: IacTab): URLSearchParams {
  const next = new URLSearchParams(params);
  if (tab === "resources") next.delete("tab");
  else next.set("tab", tab);
  return next;
}

export function iacViewFromSearch(params: URLSearchParams): IacViewState {
  const rawKind = params.get("kind");
  return {
    filters: {
      kind: isIacResourceKind(rawKind) ? rawKind : "resource",
      module: params.get("module") ?? "",
      provider: params.get("provider") ?? "",
      repository: params.get("repository") ?? "",
      type: params.get("type") ?? "",
    },
    query: params.get("q") ?? "",
  };
}

export function iacSearchFromView(filters: IacFilters, query: string): URLSearchParams {
  const params = new URLSearchParams();
  addIacSearchParam(params, "q", query);
  params.set("kind", filters.kind);
  addIacSearchParam(params, "type", filters.type);
  addIacSearchParam(params, "provider", filters.provider);
  addIacSearchParam(params, "module", filters.module);
  addIacSearchParam(params, "repository", filters.repository);
  return params;
}

/** Stable string identity of an applied view; equal views give equal keys. */
export function iacViewKey(view: IacViewState): string {
  return iacSearchFromView(view.filters, view.query).toString();
}

function addIacSearchParam(params: URLSearchParams, key: string, value: string): void {
  const trimmed = value.trim();
  if (trimmed !== "") params.set(key, trimmed);
}

export function distinctIacValues(values: readonly string[]): readonly string[] {
  return [...new Set(values.filter((value) => value !== ""))].sort();
}

export function matchesIacRow(row: IacResourceRow, query: string, filters: IacFilters): boolean {
  if (row.kind !== filters.kind) return false;
  if (filters.type !== "" && row.type !== filters.type) return false;
  if (filters.provider !== "" && row.provider !== filters.provider) return false;
  if (filters.module !== "" && row.module !== filters.module) return false;
  if (filters.repository !== "" && row.repoId !== filters.repository) return false;
  if (query === "") return true;
  const needle = query.toLowerCase();
  const haystack = [
    row.name,
    row.resourceName,
    row.type,
    row.provider,
    row.service,
    row.category,
    row.module,
    row.source ?? "",
    row.version ?? "",
    row.relativePath,
    row.repoId,
    row.kind,
  ]
    .join(" ")
    .toLowerCase();
  return haystack.includes(needle);
}
