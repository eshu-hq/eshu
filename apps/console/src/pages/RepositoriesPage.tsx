// pages/RepositoriesPage.tsx
// Repository-centric browser: live repo list (GET /api/v0/repositories) with a
// kind filter, and per-repo detail (stats + story). No fabricated file tree or
// contents here — source browsing is the separate code-viewer page.
import { lazy, Suspense, useEffect, useState } from "react";
import { Link } from "react-router";

import type { EshuApiClient } from "../api/client";
import { loadRepositories, loadRepositoryDetail } from "../api/repoCatalog";
import type { RepoDetail, RepoListItem } from "../api/repoCatalog";
import { Panel, StatTile, Badge } from "../components/atoms";
import type { ConsoleModel } from "../console/types";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";
import { RepositoryGroupCard } from "./repositories/RepositoryGroupCard";
import {
  countRepositoryKinds,
  filterGroupsByKind,
  filterRepositoryGroups,
  groupAccent,
  repositoryGroupKey,
  repositoryGroups,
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
// an operator selects a repository in the Grid view.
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
  const [view, setView] = useState<RepoView>("groups");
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
  // Kind counts come from the query-filtered set, before the kind filter, so
  // each pill previews what selecting it would show.
  const queryGroups = filterRepositoryGroups(repositoryGroups(repos ?? []), query);
  const kindCounts = countRepositoryKinds(queryGroups);
  const groups = filterGroupsByKind(queryGroups, kind);
  const rows = groups.flatMap((group) => group.repositories);
  const selectedRow = selected ? (rows.find((row) => row.id === selected) ?? null) : null;
  const activeSelected = selectedRow?.id ?? null;
  const dependencyCount = rows.filter((row) => row.isDependency).length;
  const mostPopulated = groups[0]?.key ?? "—";
  const sourceLabel = model?.source === "live" ? "live API" : "component model";

  function handleQueryChange(nextValue: string): void {
    setQ(nextValue);
    if (!selected) return;
    const nextGroups = filterGroupsByKind(
      filterRepositoryGroups(repositoryGroups(repos ?? []), nextValue.trim().toLowerCase()),
      kind,
    );
    if (!nextGroups.some((group) => group.repositories.some((row) => row.id === selected))) {
      setSelected(null);
    }
  }

  function handleKindChange(nextKind: RepoKindFilter): void {
    setKind(nextKind);
    if (!selected) return;
    const nextGroups = filterGroupsByKind(queryGroups, nextKind);
    if (!nextGroups.some((group) => group.repositories.some((row) => row.id === selected))) {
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
          Groups use source-backed repository grouping evidence from the live repository inventory.
          Rows without grouping evidence stay explicit. Grid browses repositories like a Git host.
        </p>
      </div>

      <div className="repo-toolbar">
        <div className="searchbox repo-search">
          <input
            aria-label="Find a group or repository"
            placeholder="Find a group or repository…"
            value={q}
            onChange={(e) => handleQueryChange(e.target.value)}
          />
        </div>
        <div className="seg" role="group" aria-label="Repository view">
          <button className={view === "groups" ? "active" : ""} onClick={() => setView("groups")}>
            Groups
          </button>
          <button className={view === "grid" ? "active" : ""} onClick={() => setView("grid")}>
            Grid
          </button>
        </div>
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
        <StatTile
          label="Repository groups"
          value={groups.length}
          color="var(--teal)"
          sub="source-backed grouping"
        />
        <StatTile label="Repositories" value={rows.length} color="var(--blue)" sub={sourceLabel} />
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
        <StatTile
          label="Most populated"
          value={mostPopulated}
          color="var(--violet)"
          sub="largest live group"
        />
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
            <div className="table-scroll">
              <table className="tbl wide">
                <thead>
                  <tr>
                    <th>Repository</th>
                    <th>Group</th>
                    <th>Slug</th>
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
                      <td className="t-name">{r.name}</td>
                      <td className="t-mut mono" style={{ fontSize: ".76rem" }}>
                        {repositoryGroupKey(r)}
                      </td>
                      <td className="t-mut mono" style={{ fontSize: ".76rem" }}>
                        {r.repoSlug || "—"}
                      </td>
                      <td>
                        {r.isDependency ? (
                          <Badge tone="neutral">dependency</Badge>
                        ) : (
                          <Badge tone="teal">source</Badge>
                        )}
                      </td>
                    </tr>
                  ))}
                  {rows.length === 0 ? (
                    <tr>
                      <td colSpan={4} className="empty">
                        {emptyMessage(err, repos)}
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          </Panel>

          <Panel
            title="Repository detail"
            sub={
              activeSelected
                ? detail && detail.id === activeSelected && !detailBusy
                  ? detail.name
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
