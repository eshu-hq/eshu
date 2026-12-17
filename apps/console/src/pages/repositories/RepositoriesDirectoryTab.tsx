// pages/repositories/RepositoriesDirectoryTab.tsx
// Repository Directory tab of the /repositories workbench (#12804).
//
// Catalog-backed, client-windowed (arbiter ruling recorded on #12804): the
// rows come from the boot repository catalog the app shell already loaded
// (bounded 500-row server pages), so this tab issues ZERO /api/v0/repositories
// requests when that catalog is supplied. Kind pills, tiles, and grouping must
// describe the whole inventory, and GET /api/v0/repositories has no kind/role
// filter, so per-page server counts would be wrong. Without the boot catalog
// (standalone use) it falls back to one loadRepositoryCatalog read through
// useAsyncResource, keeping completeness so the truncation banner survives.
import { useState } from "react";

import { DIRECTORY_PAGE_SIZE, RepositoryDirectoryTable } from "./RepositoryDirectoryTable";
import { RepositoryGroupCard } from "./RepositoryGroupCard";
import {
  countKindsInList,
  filterRepositoriesByKind,
  filterRepositoriesByQuery,
  groupAccent,
  REPO_GROUP_BY_OPTIONS,
  repositoryGroups,
  type RepoGroupBy,
  type RepoKindFilter,
} from "./repositoryGrouping";
import { RepositoryInspector } from "./RepositoryInspector";
import { RouterSafeLink } from "./RouterSafeLink";
import type { EshuApiClient } from "../../api/client";
import {
  hasReportedRepoRole,
  loadRepositoryCatalog,
  repoRole,
  type RepoListItem,
} from "../../api/repoCatalog";
import { Panel } from "../../components/atoms";
import "../../components/studio/studioPrimitives.css";
import type { ConsoleModel } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";

type RepoView = "groups" | "grid";

const KIND_FILTERS: ReadonlyArray<{ readonly id: RepoKindFilter; readonly label: string }> = [
  { id: "all", label: "All" },
  { id: "source", label: "Source" },
  { id: "dependency", label: "Dependencies" },
];

interface DirectoryCatalog {
  readonly repos: readonly RepoListItem[] | null;
  readonly err: string;
  readonly truncatedWarning: string | null;
}

export function RepositoriesDirectoryTab({
  client,
  model,
  repositoryCatalog,
  onOpenService,
}: {
  readonly client?: EshuApiClient;
  readonly model?: ConsoleModel;
  readonly repositoryCatalog?: RepositoryCatalogState;
  readonly onOpenService?: (name: string) => void;
}): React.JSX.Element {
  const [q, setQ] = useState("");
  const [view, setView] = useState<RepoView>("grid");
  const [groupBy, setGroupBy] = useState<RepoGroupBy>("role");
  const [kind, setKind] = useState<RepoKindFilter>("all");
  const [selected, setSelected] = useState<string | null>(null);
  const [page, setPage] = useState(0);

  const fallback = useAsyncResource(
    async (signal) => (client ? loadRepositoryCatalog(client, { signal }) : null),
    [client],
    {
      enabled: repositoryCatalog === undefined && client !== undefined,
      fallbackError: "failed",
      initialLoading: repositoryCatalog === undefined && client !== undefined,
    },
  );
  const catalog = directoryCatalog(repositoryCatalog, client, fallback);
  const repos = catalog.repos;

  const query = q.trim().toLowerCase();
  // Rows and kind counts come from the flat query-filtered list, before the
  // kind filter, so each pill previews what selecting it would show — and a
  // grouping dimension that repeats a repository across groups (platform)
  // can never inflate the Table rows or the summary counts.
  const queryRows = filterRepositoriesByQuery(repos ?? [], query, groupBy);
  const kindCounts = countKindsInList(queryRows);
  const rows = filterRepositoriesByKind(queryRows, kind);
  const groups = repositoryGroups(rows, groupBy);
  const selectedRow = selected ? (rows.find((row) => row.id === selected) ?? null) : null;
  const activeSelected = selectedRow?.id ?? null;
  const dependencyCount = rows.filter((row) => row.isDependency).length;
  const hasRoleMetadata = rows.length === 0 || rows.some((row) => hasReportedRepoRole(row));
  const serviceCount = rows.filter((row) => repoRole(row) === "service").length;
  const iacCount = rows.filter((row) => repoRole(row) === "iac").length;
  const sourceLabel = model?.source === "live" ? "live API" : "component model";
  const lastPage = Math.max(0, Math.ceil(rows.length / DIRECTORY_PAGE_SIZE) - 1);
  const windowPage = Math.min(page, lastPage);

  function handleQueryChange(nextValue: string): void {
    setQ(nextValue);
    setPage(0);
    if (!selected) return;
    const nextRows = filterRepositoriesByKind(
      filterRepositoriesByQuery(repos ?? [], nextValue.trim().toLowerCase(), groupBy),
      kind,
    );
    if (!nextRows.some((row) => row.id === selected)) setSelected(null);
  }

  function handleKindChange(nextKind: RepoKindFilter): void {
    setKind(nextKind);
    setPage(0);
    if (!selected) return;
    const nextRows = filterRepositoriesByKind(queryRows, nextKind);
    if (!nextRows.some((row) => row.id === selected)) setSelected(null);
  }

  function handleViewChange(nextView: RepoView): void {
    setView(nextView);
    setPage(0);
  }

  function handleGroupByChange(nextGroupBy: RepoGroupBy): void {
    setGroupBy(nextGroupBy);
    setPage(0);
  }

  return (
    <>
      <div className="repo-toolbar">
        <div className="searchbox repo-search">
          <input
            aria-label="Find a repository or group"
            placeholder="Find a repository or group…"
            value={q}
            onChange={(e) => handleQueryChange(e.target.value)}
          />
        </div>
        <div className="seg" role="group" aria-label="Repository view">
          <button
            type="button"
            className={view === "grid" ? "active" : ""}
            aria-pressed={view === "grid"}
            onClick={() => handleViewChange("grid")}
          >
            Table
          </button>
          <button
            type="button"
            className={view === "groups" ? "active" : ""}
            aria-pressed={view === "groups"}
            onClick={() => handleViewChange("groups")}
          >
            Grouped
          </button>
        </div>
        <label className="repo-groupby">
          <span className="t-mut">Group by:</span>{" "}
          <select
            aria-label="Group repositories by"
            value={groupBy}
            disabled={view !== "groups"}
            onChange={(e) => handleGroupByChange(e.target.value as RepoGroupBy)}
          >
            {REPO_GROUP_BY_OPTIONS.map((option) => (
              <option key={option.id} value={option.id}>
                {option.label}
              </option>
            ))}
          </select>
        </label>
        <div className="seg" role="group" aria-label="Repository kind">
          {KIND_FILTERS.map((filter) => (
            <button
              key={filter.id}
              type="button"
              className={kind === filter.id ? "active" : ""}
              aria-pressed={kind === filter.id}
              onClick={() => handleKindChange(filter.id)}
            >
              {filter.label} <span className="repo-kind-count mono">{kindCounts[filter.id]}</span>
            </button>
          ))}
        </div>
      </div>

      <div className="studio-bento-grid" role="region" aria-label="Repository inventory posture">
        <button
          type="button"
          aria-pressed={kind === "all"}
          className={`studio-bento-tile${kind === "all" ? " active" : ""}`}
          onClick={() => handleKindChange("all")}
        >
          <span className="studio-bento-kicker">Repositories</span>
          <span className="studio-bento-value-row">
            <span className="studio-bento-dot tone-teal" aria-hidden="true" />
            <span className="studio-bento-value">{rows.length}</span>
          </span>
          <span className="studio-bento-sub">{sourceLabel}</span>
        </button>
        <button
          type="button"
          aria-pressed={kind === "source"}
          className={`studio-bento-tile${kind === "source" ? " active" : ""}`}
          onClick={() => handleKindChange("source")}
        >
          <span className="studio-bento-kicker">Services &amp; Workers</span>
          <span className="studio-bento-value-row">
            <span className="studio-bento-dot tone-teal" aria-hidden="true" />
            <span className="studio-bento-value">{hasRoleMetadata ? serviceCount : "—"}</span>
          </span>
          <span className="studio-bento-sub">
            {hasRoleMetadata ? "runnable workloads" : "role metadata unavailable"}
          </span>
        </button>
        <div className="studio-bento-tile">
          <span className="studio-bento-kicker">IaC &amp; GitOps</span>
          <span className="studio-bento-value-row">
            <span className="studio-bento-dot tone-violet" aria-hidden="true" />
            <span className="studio-bento-value">{hasRoleMetadata ? iacCount : "—"}</span>
          </span>
          <span className="studio-bento-sub">
            {hasRoleMetadata ? "Terraform / Helm / ArgoCD" : "role metadata unavailable"}
          </span>
        </div>
        <RouterSafeLink
          to="/dependencies"
          className="studio-bento-tile repo-dependency-tile"
          aria-label="View dependency chains in the Dependencies view"
        >
          <span className="studio-bento-kicker">Dependency repos</span>
          <span className="studio-bento-value-row">
            <span className="studio-bento-dot tone-ember" aria-hidden="true" />
            <span className="studio-bento-value">{dependencyCount}</span>
          </span>
          <span className="studio-bento-sub">depended on by other repos →</span>
        </RouterSafeLink>
      </div>

      {catalog.truncatedWarning !== null ? (
        <Panel className="mt">
          <p className="empty">Repository inventory is incomplete: {catalog.truncatedWarning}</p>
        </Panel>
      ) : null}

      {repos === null ? (
        <div className="conn-state compact">
          <div className="conn-spinner" aria-hidden />
          <p>Loading repositories…</p>
        </div>
      ) : view === "groups" ? (
        <div className="repo-group-grid mt" aria-label="Repository group workbench">
          {groups.map((group, index) => (
            <RepositoryGroupCard key={group.key} group={group} accent={groupAccent(index)} />
          ))}
          {groups.length === 0 ? (
            <Panel>
              <p className="empty">{emptyMessage(catalog.err, repos)}</p>
            </Panel>
          ) : null}
        </div>
      ) : (
        <div
          className="evidence-workbench evidence-workbench-wide mt"
          aria-label="Repository grid workbench"
        >
          <RepositoryDirectoryTable
            rows={rows}
            page={windowPage}
            activeSelected={activeSelected}
            emptyText={emptyMessage(catalog.err, repos)}
            onSelect={setSelected}
            onPage={setPage}
          />
          <RepositoryInspector
            client={client}
            selectedId={activeSelected}
            selectedRow={selectedRow}
            onOpenService={onOpenService}
          />
        </div>
      )}
    </>
  );
}

// directoryCatalog derives the Directory's rows from the boot catalog when the
// shell supplied one, otherwise from the standalone fallback read.
function directoryCatalog(
  boot: RepositoryCatalogState | undefined,
  client: EshuApiClient | undefined,
  fallback: {
    readonly data: Awaited<ReturnType<typeof loadRepositoryCatalog>> | null;
    readonly loaded: boolean;
    readonly error: string | null;
  },
): DirectoryCatalog {
  if (boot) {
    return {
      repos: boot.kind === "loading" ? null : boot.repositories,
      err: boot.kind === "unavailable" ? boot.error : "",
      truncatedWarning:
        boot.kind === "ready" && boot.completeness === "truncated" ? boot.warning : null,
    };
  }
  if (!client) return { repos: [], err: "", truncatedWarning: null };
  if (fallback.error !== null) return { repos: [], err: fallback.error, truncatedWarning: null };
  const data = fallback.data;
  if (data === null) return { repos: null, err: "", truncatedWarning: null };
  return {
    repos: data.repositories,
    err: "",
    truncatedWarning: data.completeness === "truncated" ? data.warning : null,
  };
}

// emptyMessage separates a failed load, an empty source, and a filter that
// hides repositories that do exist.
function emptyMessage(err: string, repos: readonly RepoListItem[] | null): string {
  if (err) return `Failed to load: ${err}`;
  if (repos && repos.length > 0) return "No repositories match the current search or kind filter.";
  return "No repositories from this source.";
}
