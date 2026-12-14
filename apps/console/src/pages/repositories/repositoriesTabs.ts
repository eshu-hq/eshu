// pages/repositories/repositoriesTabs.ts
// Tab definitions and ?tab= parsing for the /repositories workbench (#12804).

export type RepositoriesTabId = "directory" | "languages" | "manifests";

export interface RepositoriesTabDef {
  readonly id: RepositoriesTabId;
  readonly label: string;
  readonly description: string;
}

export const REPOSITORIES_TABS: readonly RepositoriesTabDef[] = [
  {
    id: "directory",
    label: "Repository Directory",
    description: "Catalog-backed, client-windowed repository table, grouping, and inspector",
  },
  {
    id: "languages",
    label: "Language Inventory",
    description: "Server-paged language buckets and the repositories in each language family",
  },
  {
    id: "manifests",
    label: "Manifest Dependencies",
    description: "Keyset-paged declared manifest dependencies for one repository",
  },
];

export function parseRepositoriesTab(raw: string | null): RepositoriesTabId {
  const value = (raw ?? "").trim().toLowerCase();
  return value === "languages" || value === "manifests" ? value : "directory";
}
