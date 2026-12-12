// pages/RepositoriesPage.tsx
// Repository-centric browser: live repo list (GET /api/v0/repositories) with a
// kind filter, and per-repo detail (stats + story). No fabricated file tree or
// contents here — source browsing is the separate code-viewer page.
import { lazy, Suspense, useEffect, useState } from "react";
import { Link } from "react-router";

import type { EshuApiClient } from "../api/client";
import {
  hasReportedRepoRole,
  loadRepositories,
  loadRepositoryDetail,
  repoInfraFamilies,
  repoPlatforms,
  repoRole,
} from "../api/repoCatalog";
import type { RepoDetail, RepoListItem } from "../api/repoCatalog";
import { Panel, StatTile, Badge } from "../components/atoms";
import type { ConsoleModel } from "../console/types";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";
import { RepositoryGroupCard } from "./repositories/RepositoryGroupCard";
import {
  countKindsInList,
  filterRepositoriesByKind,
  filterRepositoriesByQuery,
  groupAccent,
  REPO_GROUP_BY_OPTIONS,
  repositoryGroups,
  type RepoGroupBy,
  type RepoKindFilter,
} from "./repositories/repositoryGrouping";
import "./repositories.css";
import "./liveInventory.css";

// RepositoryFreshnessRow (issue #5143) is lazy-loaded so its code and the
// repositoryFreshness adapter ship in their own chunk rather than growing
// this eagerly loaded page past the console's main-bundle budget (mirrors
// OperationsLiveBoard in OperationsPage.tsx). It fetches on demand for the
// single selected repository only -- never for every row on page load.
const RepositoryFreshnessRow = lazy(() => import("./repositories/RepositoryFreshnessChip"));

// RepositoryDetailPanel (issue #12647) is lazy-loaded for the same reason: the
// story, workload, and IaC rendering ships in its own chunk, fetched only when
// an operator selects a repository in the Table view.
const RepositoryDetailPanel = lazy(() => import("./repositories/RepositoryDetailPanel"));

type RepoView = "groups" | "grid";

const KIND_FILTERS: ReadonlyArray<{ readonly id: RepoKindFilter; readonly label: string }> = [
  { id: "all", label: "All" },
  { id: "source", label: "Source" },
  { id: "dependency", label: "Dependencies" },
];

export function RepositoriesPage({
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
  const [repos, setRepos] = useState<readonly RepoListItem[] | null>(null);
  const [err, setErr] = useState("");
  const [q, setQ] = useState("");
  const [view, setView] = useState<RepoView>("grid");
  const [groupBy, setGroupBy] = useState<RepoGroupBy>("role");
  const [kind, setKind] = useState<RepoKindFilter>("all");
  const [selected, setSelected] = useState<string | null>(null);
  const [detail, setDetail] = useState<RepoDetail | null>(null);
  const [detailBusy, setDetailBusy] = useState(false);

  useEffect(() => {
    let cancelled = false;
    if (repositoryCatalog) {
      setRepos(repositoryCatalog.kind === "loading" ? null : repositoryCatalog.repositories);
      setErr(repositoryCatalog.kind === "unavailable" ? repositoryCatalog.error : "");
      return;
    }
    if (!client) {
      setRepos([]);
      return;
    }
    setErr("");
    void loadRepositories(client)
      .then((r) => {
        if (!cancelled) setRepos(r);
      })
      .catch((e) => {
        if (!cancelled) {
          setRepos([]);
          setErr(e instanceof Error ? e.message : "failed");
        }
      });
    return () => {
      cancelled = true;
    };
  }, [client, repositoryCatalog]);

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

  function handleQueryChange(nextValue: string): void {
    setQ(nextValue);
    if (!selected) return;
    const nextRows = filterRepositoriesByKind(
      filterRepositoriesByQuery(repos ?? [], nextValue.trim().toLowerCase(), groupBy),
      kind,
    );
    if (!nextRows.some((row) => row.id === selected)) {
      setSelected(null);
    }
  }

  function handleKindChange(nextKind: RepoKindFilter): void {
    setKind(nextKind);
    if (!selected) return;
    const nextRows = filterRepositoriesByKind(queryRows, nextKind);
    if (!nextRows.some((row) => row.id === selected)) {
      setSelected(null);
    }
  }

  useEffect(() => {
    let cancelled = false;
    if (!client || !activeSelected) {
      setDetail(null);
      setDetailBusy(false);
      return;
    }
    setDetailBusy(true);
    void loadRepositoryDetail(client, activeSelected).then((d) => {
      if (!cancelled) {
        setDetail(d);
        setDetailBusy(false);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [client, activeSelected]);

  return (
    <div className="page">
      <div className="page-intro">
        <h2>Repositories</h2>
        <p>
          Browse the live repository inventory as a table, or group it by role, platform, org, or
          dependency cluster. Rows without grouping evidence stay explicit.
        </p>
      </div>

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
            onClick={() => setView("grid")}
          >
            Table
          </button>
          <button
            type="button"
            className={view === "groups" ? "active" : ""}
            aria-pressed={view === "groups"}
            onClick={() => setView("groups")}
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
            onChange={(e) => setGroupBy(e.target.value as RepoGroupBy)}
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

      <div className="grid g-4">
        <StatTile label="Repositories" value={rows.length} color="var(--blue)" sub={sourceLabel} />
        <StatTile
          label="Services & Workers"
          value={hasRoleMetadata ? serviceCount : "—"}
          color="var(--teal)"
          sub={hasRoleMetadata ? "runnable workloads" : "role metadata unavailable"}
        />
        <StatTile
          label="IaC & GitOps"
          value={hasRoleMetadata ? iacCount : "—"}
          color="var(--violet)"
          sub={hasRoleMetadata ? "Terraform / Helm / ArgoCD" : "role metadata unavailable"}
        />
        <Link
          to="/dependencies"
          className="repo-dependency-tile"
          aria-label="View dependency chains in the Dependencies view"
        >
          <StatTile
            label="Dependency repos"
            value={dependencyCount}
            color="var(--ember)"
            sub="depended on by other repos →"
          />
        </Link>
      </div>

      {repositoryCatalog?.kind === "ready" && repositoryCatalog.completeness === "truncated" ? (
        <Panel className="mt">
          <p className="empty">Repository inventory is incomplete: {repositoryCatalog.warning}</p>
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
              <p className="empty">{emptyMessage(err, repos)}</p>
            </Panel>
          ) : null}
        </div>
      ) : (
        <div
          className="evidence-workbench evidence-workbench-wide mt"
          aria-label="Repository grid workbench"
        >
          <Panel className="flush" title={`${rows.length} repositories`} sub="live">
            <table className="tbl repo-table">
              <thead>
                <tr>
                  <th>Repository</th>
                  <th>Role / Platform</th>
                  <th>Kind</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr
                    key={r.id}
                    className={activeSelected === r.id ? "is-sel" : undefined}
                    onClick={() => setSelected(r.id)}
                  >
                    <td className="t-name">
                      <span className="repo-cell-name">{r.name}</span>
                      {r.repoSlug !== "" ? (
                        <span className="repo-cell-slug mono">{r.repoSlug}</span>
                      ) : null}
                    </td>
                    <td>
                      <RolePlatformCell repo={r} />
                    </td>
                    <td>
                      <KindBadge repo={r} />
                    </td>
                  </tr>
                ))}
                {rows.length === 0 ? (
                  <tr>
                    <td colSpan={3} className="empty">
                      {emptyMessage(err, repos)}
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </Panel>

          <Panel
            title="Repository detail"
            sub={
              activeSelected
                ? detail && detail.id === activeSelected && !detailBusy
                  ? detail.provenance === "unavailable"
                    ? (selectedRow?.name ?? detail.name)
                    : detail.name
                  : (selectedRow?.name ?? activeSelected)
                : "select a repository"
            }
            action={
              activeSelected ? (
                <Suspense fallback={null}>
                  <RepositoryFreshnessRow client={client} repoId={activeSelected} />
                </Suspense>
              ) : undefined
            }
          >
            {!activeSelected ? (
              <p className="empty">Select a repository to see its stats and story.</p>
            ) : detailBusy || !detail || detail.id !== activeSelected ? (
              <DetailSpinner />
            ) : detail.provenance === "unavailable" ? (
              <p className="empty">Repository detail unavailable from this source.</p>
            ) : (
              <Suspense fallback={<DetailSpinner />}>
                <RepositoryDetailPanel detail={detail} onOpenService={onOpenService} />
              </Suspense>
            )}
          </Panel>
        </div>
      )}
    </div>
  );
}

function RolePlatformCell({ repo }: { readonly repo: RepoListItem }): React.JSX.Element {
  const platforms = repoPlatforms(repo);
  const infraFamilies = repoInfraFamilies(repo);
  if (platforms.length === 0 && infraFamilies.length === 0) {
    return <Badge tone="neutral">{repoRole(repo)}</Badge>;
  }
  return (
    <span className="repo-cell-badges">
      {platforms.map((platform) => (
        <Badge key={platform} tone="teal">
          {platform}
        </Badge>
      ))}
      {infraFamilies.map((family) => (
        <Badge key={family} tone="violet">
          {family}
        </Badge>
      ))}
    </span>
  );
}

function KindBadge({ repo }: { readonly repo: RepoListItem }): React.JSX.Element {
  if (repo.isDependency) return <Badge tone="neutral">dependency</Badge>;
  const role = repoRole(repo);
  if (role === "service") return <Badge tone="teal">service</Badge>;
  if (role === "iac") return <Badge tone="violet">iac</Badge>;
  return <Badge tone="teal">source</Badge>;
}

function DetailSpinner(): React.JSX.Element {
  return (
    <div className="conn-state compact">
      <div className="conn-spinner" aria-hidden />
      <p>Loading detail…</p>
    </div>
  );
}

// emptyMessage separates a failed load, an empty source, and a filter that
// hides repositories that do exist.
function emptyMessage(err: string, repos: readonly RepoListItem[] | null): string {
  if (err) return `Failed to load: ${err}`;
  if (repos && repos.length > 0) return "No repositories match the current search or kind filter.";
  return "No repositories from this source.";
}
