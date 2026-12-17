// pages/dependencies/EcosystemDependencyPanel.tsx
// Repository Graph tab: the whole cross-repo dependency graph for a scope in
// one bounded read, as a split workbench. The left table lists repositories
// with outgoing and incoming counts; the right pane shows the selected
// repository's typed edges and its dependents. The sanctioned async hook drops
// a response that lands after a scope switch or unmount, and a server-capped
// graph is labeled as truncated instead of presented as complete.
import { useMemo, useState } from "react";

import { uiFresh, uiTruth } from "./dependencyTruth";
import { EcosystemRepoDetail } from "./EcosystemRepoDetail";
import type { EshuApiClient } from "../../api/client";
import {
  dependedOnCount,
  ecosystemEdgeCount,
  ecosystemRepoKey,
  filterEcosystemRepositories,
  incomingEdgesByTarget,
  loadEcosystemDependencyGraph,
} from "../../api/eshuEcosystemGraph";
import type { EcosystemGraph, EcosystemScope } from "../../api/eshuEcosystemGraph";
import { Badge, FreshDot, Panel, StatTile, TruthChip } from "../../components/atoms";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import "../liveInventory.css";
import "../repositories.css";
import "./dependencies.css";

const SCOPES: ReadonlyArray<{ readonly id: EcosystemScope; readonly label: string }> = [
  { id: "connected", label: "Connected" },
  { id: "platform", label: "Platform / IaC" },
  { id: "all", label: "All" },
];

const LANGUAGE_BADGES = 3;
const DEP_GRAPH_PAGE_SIZE = 50;

// ecosystemEmptyMessage explains an empty table honestly for the scope.
export function ecosystemEmptyMessage(scope: EcosystemScope, filtered: boolean, q: string): string {
  if (filtered) return `No repositories in this scope match "${q.trim()}".`;
  if (scope === "platform") {
    return "No repositories with platform, GitOps, IaC, or Crossplane evidence in this scope.";
  }
  if (scope === "all") return "No indexed repositories are visible to this session.";
  return "No repositories with verified cross-repo edges in this scope yet.";
}

function scopeLabel(scope: EcosystemScope): string {
  return SCOPES.find((entry) => entry.id === scope)?.label ?? scope;
}

export default function EcosystemDependencyPanel({
  client,
  sourceLabel = "live",
  onOpenChains,
}: {
  readonly client?: EshuApiClient;
  readonly sourceLabel?: string;
  readonly onOpenChains: (repository: string) => void;
}): React.JSX.Element {
  const [scope, setScope] = useState<EcosystemScope>("connected");
  const [query, setQuery] = useState("");
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [page, setPage] = useState(0);
  const loaded = useAsyncResource<EcosystemGraph>(
    () => loadEcosystemDependencyGraph(client as EshuApiClient, { scope }),
    [client, scope],
    {
      enabled: Boolean(client),
      initialLoading: Boolean(client),
      resetDataOnReload: true,
      fallbackError: "failed",
    },
  );
  // Only a graph for the active scope is shown, so a previous scope's graph
  // never renders under the new scope's label while a switch is loading.
  const graph = loaded.data !== null && loaded.data.scope === scope ? loaded.data : null;
  const repos = useMemo(() => graph?.repositories ?? [], [graph]);
  const incoming = useMemo(() => incomingEdgesByTarget(repos), [repos]);
  const visible = filterEcosystemRepositories(repos, query);
  const pageCount = Math.max(1, Math.ceil(visible.length / DEP_GRAPH_PAGE_SIZE));
  const safePage = Math.min(page, pageCount - 1);
  const pageStart = safePage * DEP_GRAPH_PAGE_SIZE;
  const pageRows = visible.slice(pageStart, pageStart + DEP_GRAPH_PAGE_SIZE);
  const selected = visible.find((repo) => ecosystemRepoKey(repo) === selectedKey) ?? null;
  const pending = Boolean(client) && (loaded.loading || (graph === null && loaded.error === null));
  const failed = !pending && loaded.error !== null;

  const changeScope = (next: EcosystemScope): void => {
    if (next === scope) return;
    setScope(next);
    setSelectedKey(null);
    setPage(0);
  };

  const changeQuery = (next: string): void => {
    setQuery(next);
    setPage(0);
    if (selectedKey === null) return;
    const stillVisible = filterEcosystemRepositories(repos, next).some(
      (repo) => ecosystemRepoKey(repo) === selectedKey,
    );
    if (!stillVisible) setSelectedKey(null);
  };

  // pivot selects a repository from the detail pane, clearing a filter that
  // would otherwise hide it and jumping to the page holding the target row.
  const pivot = (key: string): void => {
    const inVisible = visible.findIndex((repo) => ecosystemRepoKey(repo) === key);
    if (inVisible === -1) {
      setQuery("");
      const inAll = repos.findIndex((repo) => ecosystemRepoKey(repo) === key);
      setPage(inAll >= 0 ? Math.floor(inAll / DEP_GRAPH_PAGE_SIZE) : 0);
    } else {
      setPage(Math.floor(inVisible / DEP_GRAPH_PAGE_SIZE));
    }
    setSelectedKey(key);
  };

  const sourceDisplay = !client
    ? "unavailable"
    : pending
      ? "loading"
      : failed
        ? "unavailable"
        : sourceLabel;
  const truthSub = graph?.truth
    ? `${graph.truth.level} · ${graph.truth.freshness.state}`
    : sourceDisplay;

  return (
    <>
      <div className="evidence-toolbar">
        <div className="seg" role="group" aria-label="Graph scope">
          {SCOPES.map((entry) => (
            <button
              key={entry.id}
              type="button"
              className={`btn-ghost${scope === entry.id ? " active" : ""}`}
              aria-pressed={scope === entry.id}
              onClick={() => changeScope(entry.id)}
            >
              {entry.label}
            </button>
          ))}
        </div>
        <div className="searchbox repo-search">
          <input
            aria-label="Filter repositories, edges, or tools"
            placeholder="Filter repositories, edges, or tools…"
            value={query}
            onChange={(e) => changeQuery(e.target.value)}
          />
        </div>
      </div>

      <div className="grid g-4">
        <StatTile
          label="Repositories"
          value={graph ? `${fmt(visible.length)} / ${fmt(graph.totalRepos)}` : "—"}
          color="var(--blue)"
          sub={graph?.truncated ? "graph truncated by server cap" : "shown / in scope"}
        />
        <StatTile
          label="Cross-repo edges"
          value={graph ? fmt(ecosystemEdgeCount(repos)) : "—"}
          color="var(--teal)"
          sub="typed outgoing edges"
        />
        <StatTile
          label="Depended on"
          value={graph ? fmt(dependedOnCount(repos, incoming)) : "—"}
          color="var(--violet)"
          sub="repos with a dependent"
        />
        <StatTile label="Scope" value={scopeLabel(scope)} color="var(--ember)" sub={truthSub} />
      </div>

      {graph?.truncated ? (
        <div className="dep-banner mt" role="status">
          This graph hit a server bound, so some repositories or edges are missing. Narrow the scope
          or filter before treating a missing edge as absent.
        </div>
      ) : null}

      <div
        className="evidence-workbench evidence-workbench-wide mt"
        aria-label="Repository dependency workbench"
      >
        <Panel
          className="flush"
          title="Cross-repo dependency graph"
          sub={sourceDisplay}
          action={
            graph?.truth ? (
              <div className="panel-action-stack">
                <TruthChip level={uiTruth(graph.truth.level)} />
                <FreshDot state={uiFresh(graph.truth)} />
              </div>
            ) : undefined
          }
        >
          {pending ? (
            <div className="conn-state compact" role="status">
              <div className="conn-spinner" aria-hidden />
              <p>Loading dependency graph…</p>
            </div>
          ) : (
            <>
              <div
                aria-label="Cross-repo dependency graph table"
                className="dep-table-scroll"
                role="region"
                tabIndex={0}
              >
                <table className="tbl repo-table dep-graph-table">
                  <thead>
                    <tr>
                      <th>Repository</th>
                      <th>Depends on</th>
                      <th>Dependents</th>
                      <th>Languages</th>
                    </tr>
                  </thead>
                  <tbody>
                    {pageRows.map((repo) => {
                      const key = ecosystemRepoKey(repo);
                      const dependents = incoming.get(key)?.length ?? 0;
                      return (
                        <tr
                          key={key}
                          className={
                            selected !== null && key === selectedKey ? "is-sel" : undefined
                          }
                          onClick={() => setSelectedKey(key)}
                        >
                          <td className="t-name">
                            <button
                              type="button"
                              className="dep-row-select"
                              aria-pressed={key === selectedKey}
                              onClick={() => setSelectedKey(key)}
                            >
                              <span className="repo-cell-name">{repo.name || repo.repoSlug}</span>
                            </button>
                            {repo.repoSlug !== "" ? (
                              <span className="repo-cell-slug mono">{repo.repoSlug}</span>
                            ) : null}
                          </td>
                          <td className="mono">{repo.edges.length}</td>
                          <td className="mono">{dependents}</td>
                          <td>
                            <span className="repo-cell-badges">
                              {repo.languages.slice(0, LANGUAGE_BADGES).map((language) => (
                                <Badge key={language} tone="neutral">
                                  {language}
                                </Badge>
                              ))}
                              {repo.languages.length === 0 ? (
                                <span className="t-mut">—</span>
                              ) : null}
                            </span>
                          </td>
                        </tr>
                      );
                    })}
                    {visible.length === 0 ? (
                      <tr>
                        <td colSpan={4} className="empty">
                          {failed
                            ? `Failed to load: ${loaded.error ?? ""}`
                            : !client
                              ? "Dependency graph unavailable from this source."
                              : ecosystemEmptyMessage(scope, repos.length > 0, query)}
                        </td>
                      </tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
              {visible.length > DEP_GRAPH_PAGE_SIZE ? (
                <nav aria-label="Cross-repo dependency graph pagination" className="pager-row">
                  <span className="t-mut dep-pager-meta">
                    Rows {(pageStart + 1).toLocaleString()}–
                    {(pageStart + pageRows.length).toLocaleString()} of{" "}
                    {visible.length.toLocaleString()}
                  </span>
                  <button
                    className="btn-ghost"
                    disabled={safePage <= 0}
                    onClick={() => setPage(safePage - 1)}
                    type="button"
                  >
                    Previous
                  </button>
                  <button
                    className="btn-ghost"
                    disabled={safePage >= pageCount - 1}
                    onClick={() => setPage(safePage + 1)}
                    type="button"
                  >
                    Next
                  </button>
                </nav>
              ) : null}
            </>
          )}
        </Panel>

        <Panel title="Repository detail" sub={selected?.name ?? "select a repository"}>
          {selected ? (
            <EcosystemRepoDetail
              client={client}
              repo={selected}
              repos={repos}
              incoming={incoming.get(ecosystemRepoKey(selected)) ?? []}
              onSelect={pivot}
              onOpenChains={onOpenChains}
            />
          ) : (
            <p className="empty">
              Select a repository to see what it depends on and what depends on it.
            </p>
          )}
        </Panel>
      </div>
    </>
  );
}
