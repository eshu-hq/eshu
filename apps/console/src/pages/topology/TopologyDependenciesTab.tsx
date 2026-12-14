// pages/topology/TopologyDependenciesTab.tsx
// Tab 3 (lazy): Upstream & Downstream Dependencies.
// Zero-useEffect loader over GET /api/v0/services/{name}/context and
// GET /api/v0/services/{name}/story via useAsyncResource (AbortSignal,
// resetDataOnReload: true). Provides bounded pagination, optional downstream
// read-bound tuning (25/50/100), honest server-cap vs upstream-bound banners,
// and RouterSafeLink drill-downs to /service-story/:name and /service-report/:name.

import { useState } from "react";

import {
  TopologyErrorBar,
  TopologyLimitations,
  TopologyLoadingState,
  TopologyPager,
  TopologyTruncationBanner,
  TopologyTruthBar,
  type SetSearchParams,
} from "./TopologySharedParts";
import {
  pageWindow,
  parseDownstreamReadLimit,
  parseNonNegativeInt,
  parsePageSize,
  TOPOLOGY_DOWNSTREAM_READ_LIMITS,
  withParams,
} from "./topologyTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadTopologyDependenciesData,
  type TopologyDependenciesData,
  type TopologyDependencyEdgeRow,
  type TopologyDependencySectionId,
} from "../../api/topologyWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { RouterSafeLink } from "../repositories/RouterSafeLink";

export interface TopologyDependenciesTabProps {
  readonly client?: EshuApiClient;
  readonly searchParams: URLSearchParams;
  readonly serviceId?: string;
  readonly serviceName: string;
  readonly setSearchParams: SetSearchParams;
}

const DEPENDENCY_SECTIONS: readonly {
  readonly id: TopologyDependencySectionId;
  readonly label: string;
}[] = [
  { id: "all", label: "All edges" },
  { id: "upstream", label: "Upstream" },
  { id: "dependents", label: "Dependents" },
  { id: "consumers", label: "Consumer repositories" },
];

function parseDependencySection(raw: string | null): TopologyDependencySectionId {
  return DEPENDENCY_SECTIONS.find((entry) => entry.id === raw)?.id ?? "all";
}

function rowsForSection(
  data: TopologyDependenciesData,
  section: TopologyDependencySectionId,
): readonly TopologyDependencyEdgeRow[] {
  if (section === "upstream") return data.upstream;
  if (section === "dependents") return data.dependents;
  if (section === "consumers") return data.consumers;
  return data.all;
}

function isDependencySectionLowerBound(
  data: TopologyDependenciesData,
  section: TopologyDependencySectionId,
): boolean {
  if (section === "dependents") {
    return data.truncation.upstreamBoundSections.includes("dependents");
  }
  if (section === "consumers") {
    return data.truncation.upstreamBoundSections.includes("consumers");
  }
  if (section === "all") {
    return (
      data.truncation.upstreamBoundSections.includes("dependents") ||
      data.truncation.upstreamBoundSections.includes("consumers") ||
      data.truncation.storyDownstreamTruncated
    );
  }
  return false;
}

function dependencySubtitle(
  data: TopologyDependenciesData,
  section: TopologyDependencySectionId,
  shownCount: number,
  shippedCount: number,
): string {
  const total = data.counts[section];
  const cut = total > shippedCount;
  const lowerBound = isDependencySectionLowerBound(data, section);
  const filterNote = shownCount !== shippedCount ? ` (${shownCount} matching filter)` : "";
  if (cut) {
    return `Showing ${shippedCount} of ${lowerBound ? "at least " : ""}${total} (server cap ${data.truncation.serverRowCap} rows per list)${filterNote}`;
  }
  if (lowerBound) {
    return `${total} rows (at least; upstream read bound hit)${filterNote}`;
  }
  return `${total} edge${total === 1 ? "" : "s"}${filterNote}`;
}

export function TopologyDependenciesTab({
  client,
  searchParams,
  serviceId,
  serviceName,
  setSearchParams,
}: TopologyDependenciesTabProps): React.JSX.Element {
  const [reloadNonce, setReloadNonce] = useState(0);
  const [filterText, setFilterText] = useState("");
  const section = parseDependencySection(searchParams.get("section"));
  const pageSize = parsePageSize(searchParams.get("limit"));
  const offset = parseNonNegativeInt(searchParams.get("offset"), 10000);
  const downstreamReadLimit = parseDownstreamReadLimit(searchParams.get("downstream_read_limit"));

  const canFetch = client !== undefined && serviceName.length > 0;
  const res = useAsyncResource(
    (signal) =>
      client === undefined
        ? Promise.reject(new Error("Eshu API client unavailable"))
        : loadTopologyDependenciesData(
            client,
            serviceName,
            {
              ...(downstreamReadLimit > 0 ? { downstreamReadLimit } : {}),
              serviceId,
            },
            { signal },
          ),
    [client, serviceId, serviceName, downstreamReadLimit, reloadNonce],
    {
      enabled: canFetch,
      fallbackError: "Failed to load service dependencies.",
      initialLoading: canFetch,
      resetDataOnReload: true,
    },
  );

  function commit(updates: Readonly<Record<string, string | null>>): void {
    setSearchParams(withParams(searchParams, updates), { replace: true });
  }

  const data = res.data;
  const needle = filterText.trim().toLowerCase();
  const baseRows = data ? rowsForSection(data, section) : [];
  const filtered = baseRows.filter(
    (row) =>
      needle === "" ||
      `${row.name} ${row.direction} ${row.relationshipTypes.join(" ")} ${row.consumerKinds.join(" ")} ${row.evidenceKinds.join(" ")}`
        .toLowerCase()
        .includes(needle),
  );
  const win = pageWindow(filtered.length, offset, pageSize);
  const selectedEnc = encodeURIComponent(serviceName);

  return (
    <div className="topology-wb-tab-body" data-testid="topology-dependencies-tab">
      {!canFetch ? (
        <p className="topology-wb-muted">
          Connect to an Eshu API to inspect upstream dependencies, dependents, and consumer
          repositories.
        </p>
      ) : null}

      {res.error !== null ? (
        <TopologyErrorBar onRetry={() => setReloadNonce((n) => n + 1)}>
          {res.error}
        </TopologyErrorBar>
      ) : null}

      {res.loading && data === null && res.error === null ? (
        <TopologyLoadingState message={`Loading dependencies for ${serviceName}…`} />
      ) : null}

      {data !== null ? (
        <>
          <TopologyTruthBar truncation={data.truncation} truth={data.truth} />
          <TopologyTruncationBanner
            partialReasons={data.partialReasons}
            sourcePartialNotice={data.sourcePartialNotice}
            testId="topology-dependencies-trunc"
            truncation={data.truncation}
          />

          <div className="topology-wb-section-bar">
            <div aria-label="Dependency sections" className="topology-wb-chips" role="group">
              {DEPENDENCY_SECTIONS.map((entry) => (
                <button
                  aria-pressed={entry.id === section}
                  className={entry.id === section ? "topology-wb-chip active" : "topology-wb-chip"}
                  key={entry.id}
                  onClick={() =>
                    commit({
                      offset: null,
                      section: entry.id === "all" ? null : entry.id,
                    })
                  }
                  type="button"
                >
                  {entry.label}{" "}
                  <Badge tone="neutral">
                    {data.counts[entry.id]}
                    {isDependencySectionLowerBound(data, entry.id) ? "+" : ""}
                  </Badge>
                </button>
              ))}
            </div>
            <div className="topology-wb-filter-group">
              <label className="topology-wb-inline-field">
                <span>Read bound</span>
                <select
                  aria-label="Downstream read limit"
                  onChange={(e) => {
                    const val = e.target.value;
                    commit({
                      downstream_read_limit: val === "" ? null : val,
                      offset: null,
                    });
                  }}
                  value={downstreamReadLimit > 0 ? String(downstreamReadLimit) : ""}
                >
                  <option value="">Default (25)</option>
                  {TOPOLOGY_DOWNSTREAM_READ_LIMITS.map((limitOption) => (
                    <option key={limitOption} value={String(limitOption)}>
                      {limitOption} rows
                    </option>
                  ))}
                </select>
              </label>
              <label className="topology-wb-search">
                <span>Filter</span>
                <input
                  aria-label="Filter dependencies"
                  onChange={(e) => {
                    setFilterText(e.target.value);
                    if (offset > 0) commit({ offset: null });
                  }}
                  placeholder="Filter loaded edges…"
                  value={filterText}
                />
              </label>
            </div>
          </div>

          <Panel
            action={
              <div className="topology-wb-panel-actions">
                <RouterSafeLink className="btn-ghost" to={`/service-story/${selectedEnc}`}>
                  Open {serviceName} story
                </RouterSafeLink>
                <RouterSafeLink className="btn-ghost" to={`/service-report/${selectedEnc}`}>
                  Open {serviceName} report
                </RouterSafeLink>
              </div>
            }
            className="flush"
            sub={dependencySubtitle(data, section, filtered.length, baseRows.length)}
            title={
              DEPENDENCY_SECTIONS.find((entry) => entry.id === section)?.label ?? "Dependencies"
            }
          >
            <div className="table-scroll" data-testid="topology-dependencies-table">
              <table className="tbl">
                <thead>
                  <tr>
                    <th>Entity / Repository</th>
                    <th>Direction</th>
                    <th>Relationship</th>
                    <th>Evidence</th>
                    <th>Drill-down</th>
                  </tr>
                </thead>
                <tbody>
                  {filtered.slice(win.start, win.end).map((row) => {
                    const evidenceTags = [
                      ...row.consumerKinds,
                      ...row.evidenceKinds,
                      ...(row.confidence !== undefined
                        ? [`conf ${Math.round(row.confidence * 100)}%`]
                        : []),
                    ];
                    return (
                      <tr key={row.key}>
                        <td className="t-name">
                          <span className="mono">{row.name}</span>
                        </td>
                        <td>
                          <Badge tone={row.direction === "upstream" ? "violet" : "teal"}>
                            {row.direction}
                          </Badge>
                        </td>
                        <td className="mono">
                          {row.relationshipTypes.length > 0
                            ? row.relationshipTypes.join(", ")
                            : "—"}
                        </td>
                        <td>
                          <div className="topology-wb-tags">
                            {evidenceTags.map((tag, idx) => (
                              <Badge key={`${tag}-${idx}`} tone="neutral">
                                {tag}
                              </Badge>
                            ))}
                            {evidenceTags.length === 0 ? row.rationale || "—" : null}
                          </div>
                        </td>
                        <td>
                          {row.repoId.length > 0 ? (
                            <div className="topology-wb-row-links">
                              <RouterSafeLink
                                aria-label={`Repository source for ${row.name}`}
                                className="topology-wb-link"
                                to={`/repositories/${encodeURIComponent(row.repoId)}/source`}
                              >
                                Repository source
                              </RouterSafeLink>
                            </div>
                          ) : (
                            <span className="t-mut">—</span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                  {filtered.length === 0 ? (
                    <tr>
                      <td className="empty" colSpan={5}>
                        No dependency edges returned for this section.
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
            <TopologyPager
              label="Dependencies"
              onOffset={(next) => commit({ offset: next > 0 ? String(next) : null })}
              onPageSize={(nextSize) =>
                commit({ limit: nextSize === 25 ? null : String(nextSize), offset: null })
              }
              pageSize={pageSize}
              window={win}
            />
          </Panel>

          <TopologyLimitations values={data.limitations} />
        </>
      ) : null}
    </div>
  );
}
