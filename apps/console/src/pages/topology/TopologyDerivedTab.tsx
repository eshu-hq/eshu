// pages/topology/TopologyDerivedTab.tsx
// Tab 4 (lazy): Derived Lanes.
// Zero-useEffect loader over GET /api/v0/services/{name}/story +
// POST /api/v0/visualizations/derive via useAsyncResource (AbortSignal,
// resetDataOnReload: true). Reuses loadTopologyDerivedData / serviceEvidenceGraph
// so the derive contract and lane mapping are never duplicated.

import { useState } from "react";

import {
  TopologyErrorBar,
  TopologyLimitations,
  TopologyLoadingState,
  TopologyPager,
  TopologyTruthBar,
  type SetSearchParams,
} from "./TopologySharedParts";
import { pageWindow, parseNonNegativeInt, parsePageSize, withParams } from "./topologyTabState";
import type {
  VisualizationEdge,
  VisualizationNode,
  VisualizationPacket,
} from "../../api/answerVisualization";
import type { EshuApiClient } from "../../api/client";
import { SERVICE_STORY_LANES, serviceStoryLaneIndex } from "../../api/serviceEvidenceGraph";
import { loadTopologyDerivedData } from "../../api/topologyWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface TopologyDerivedTabProps {
  readonly client?: EshuApiClient;
  readonly searchParams: URLSearchParams;
  readonly serviceId?: string;
  readonly serviceName: string;
  readonly setSearchParams: SetSearchParams;
}

type DerivedListKind = "nodes" | "edges";

function laneIdOf(node: VisualizationNode): string {
  return SERVICE_STORY_LANES[serviceStoryLaneIndex(node)]?.id ?? "other";
}

function truthTone(label: string): "teal" | "warn" | "violet" {
  const level = uiTruth(label);
  if (level === "exact") return "teal";
  return level === "inferred" ? "warn" : "violet";
}

function DerivedTruncationBanner({
  packet,
}: {
  readonly packet: VisualizationPacket;
}): React.JSX.Element | null {
  if (!packet.truncation.truncated) return null;
  const parts: string[] = [];
  if (packet.truncation.droppedNodeCount > 0) {
    parts.push(`${packet.truncation.droppedNodeCount} dropped nodes`);
  }
  if (packet.truncation.droppedEdgeCount > 0) {
    parts.push(`${packet.truncation.droppedEdgeCount} dropped edges`);
  }
  const detail =
    parts.length > 0
      ? `Derived packet truncated (${parts.join(", ")}) at server cap ${packet.limits.maxNodes} nodes / ${packet.limits.maxEdges} edges.`
      : `Derived packet marked truncated from a bounded upstream story (server cap ${packet.limits.maxNodes} nodes / ${packet.limits.maxEdges} edges).`;
  return (
    <div className="topology-wb-trunc" data-testid="topology-derived-trunc" role="status">
      {detail}
    </div>
  );
}

export function TopologyDerivedTab({
  client,
  searchParams,
  serviceId,
  serviceName,
  setSearchParams,
}: TopologyDerivedTabProps): React.JSX.Element {
  const [reloadNonce, setReloadNonce] = useState(0);
  const [filterText, setFilterText] = useState("");
  const list: DerivedListKind = searchParams.get("list") === "edges" ? "edges" : "nodes";
  const lane =
    SERVICE_STORY_LANES.find((entry) => entry.id === searchParams.get("lane"))?.id ?? "all";
  const pageSize = parsePageSize(searchParams.get("limit"));
  const offset = parseNonNegativeInt(searchParams.get("offset"), 10000);

  const canFetch = client !== undefined && serviceName.length > 0;
  const res = useAsyncResource(
    (signal) =>
      client === undefined
        ? Promise.reject(new Error("Eshu API client unavailable"))
        : loadTopologyDerivedData(client, serviceName, { signal }, serviceId),
    [client, serviceId, serviceName, reloadNonce],
    {
      enabled: canFetch,
      fallbackError: "Failed to derive visualization lanes.",
      initialLoading: canFetch,
      resetDataOnReload: true,
    },
  );

  function commit(updates: Readonly<Record<string, string | null>>): void {
    setSearchParams(withParams(searchParams, updates), { replace: true });
  }

  const result = res.data;
  const packet = result?.packet ?? null;
  const nodes = packet?.supported === true ? packet.nodes : [];
  const edges = packet?.supported === true ? packet.edges : [];
  const labelById = new Map(nodes.map((node) => [node.id, node.label || node.id]));
  const needle = filterText.trim().toLowerCase();

  const laneCounts = SERVICE_STORY_LANES.map((entry) => ({
    ...entry,
    count: nodes.filter((node) => laneIdOf(node) === entry.id).length,
  }));

  const laneNodes = lane === "all" ? nodes : nodes.filter((node) => laneIdOf(node) === lane);
  const filteredNodes = laneNodes.filter(
    (node) =>
      needle === "" ||
      `${node.label} ${node.id} ${node.type} ${node.role} ${node.category}`
        .toLowerCase()
        .includes(needle),
  );
  const filteredEdges = edges.filter((edge) => {
    if (needle === "") return true;
    const src = labelById.get(edge.source) ?? edge.source;
    const dst = labelById.get(edge.target) ?? edge.target;
    return `${src} ${edge.relationship} ${dst}`.toLowerCase().includes(needle);
  });

  const activeTotal = list === "nodes" ? filteredNodes.length : filteredEdges.length;
  const win = pageWindow(activeTotal, offset, pageSize);

  return (
    <div className="topology-wb-tab-body" data-testid="topology-derived-tab">
      {!canFetch ? (
        <p className="topology-wb-muted">
          Connect to an Eshu API to derive bounded service-story lanes via{" "}
          <span className="mono">POST /api/v0/visualizations/derive</span>.
        </p>
      ) : null}

      {res.error !== null ? (
        <TopologyErrorBar onRetry={() => setReloadNonce((n) => n + 1)}>
          {res.error}
        </TopologyErrorBar>
      ) : null}

      {res.loading && result === null && res.error === null ? (
        <TopologyLoadingState message={`Deriving lanes for ${serviceName}…`} />
      ) : null}

      {result !== null && packet === null ? (
        <p className="topology-wb-muted" role="status">
          No visualization packet returned for {serviceName}.
        </p>
      ) : null}

      {packet !== null && !packet.supported ? (
        <>
          <TopologyTruthBar truth={result?.truth ?? null} />
          <div className="topology-wb-trunc" role="status">
            <strong>No renderable derived lanes for this service.</strong> The derive route returned
            an unsupported packet; nothing is fabricated to fill the gap.
          </div>
          <TopologyLimitations values={packet.limitations} />
        </>
      ) : null}

      {packet !== null && packet.supported ? (
        <>
          <TopologyTruthBar truth={result?.truth ?? null} />
          <DerivedTruncationBanner packet={packet} />

          <div className="topology-wb-section-bar">
            <div aria-label="Derived lane filters" className="topology-wb-chips" role="group">
              <button
                aria-pressed={list === "nodes" && lane === "all"}
                className={
                  list === "nodes" && lane === "all"
                    ? "topology-wb-chip active"
                    : "topology-wb-chip"
                }
                onClick={() => commit({ lane: null, list: null, offset: null })}
                type="button"
              >
                All lanes <Badge tone="neutral">{nodes.length}</Badge>
              </button>
              {laneCounts.map((entry) => (
                <button
                  aria-pressed={list === "nodes" && lane === entry.id}
                  className={
                    list === "nodes" && lane === entry.id
                      ? "topology-wb-chip active"
                      : "topology-wb-chip"
                  }
                  key={entry.id}
                  onClick={() => commit({ lane: entry.id, list: null, offset: null })}
                  type="button"
                >
                  {entry.label}{" "}
                  <Badge tone={entry.count > 0 ? "teal" : "neutral"}>{entry.count}</Badge>
                </button>
              ))}
              <button
                aria-pressed={list === "edges"}
                className={list === "edges" ? "topology-wb-chip active" : "topology-wb-chip"}
                onClick={() => commit({ lane: null, list: "edges", offset: null })}
                type="button"
              >
                Edges <Badge tone="neutral">{edges.length}</Badge>
              </button>
            </div>

            <label className="topology-wb-search">
              <span>Filter</span>
              <input
                aria-label="Filter derived lanes"
                onChange={(e) => {
                  setFilterText(e.target.value);
                  if (offset > 0) commit({ offset: null });
                }}
                placeholder={list === "nodes" ? "Filter loaded nodes…" : "Filter loaded edges…"}
                value={filterText}
              />
            </label>
          </div>

          <Panel
            className="flush"
            sub={`Derived packet · ${nodes.length} nodes · ${edges.length} edges · server caps ${packet.limits.maxNodes || "n/a"} nodes / ${packet.limits.maxEdges || "n/a"} edges`}
            title={list === "nodes" ? "Derived lane nodes" : "Derived lane edges"}
          >
            <div className="table-scroll" data-testid="topology-derived-table">
              {list === "nodes" ? (
                <DerivedNodesTable nodes={filteredNodes.slice(win.start, win.end)} />
              ) : (
                <DerivedEdgesTable
                  edges={filteredEdges.slice(win.start, win.end)}
                  labelById={labelById}
                />
              )}
            </div>
            <TopologyPager
              label="Derived lanes"
              onOffset={(next) => commit({ offset: next > 0 ? String(next) : null })}
              onPageSize={(nextSize) =>
                commit({ limit: nextSize === 25 ? null : String(nextSize), offset: null })
              }
              pageSize={pageSize}
              window={win}
            />
          </Panel>

          <TopologyLimitations values={packet.limitations} />
        </>
      ) : null}
    </div>
  );
}

function DerivedNodesTable({
  nodes,
}: {
  readonly nodes: readonly VisualizationNode[];
}): React.JSX.Element {
  return (
    <div
      aria-label="Derived nodes table"
      className="topology-table-scroll"
      role="region"
      tabIndex={0}
    >
      <table className="tbl">
        <thead>
          <tr>
            <th>Node</th>
            <th>Lane</th>
            <th>Type</th>
            <th>Role</th>
            <th>Truth</th>
          </tr>
        </thead>
        <tbody>
          {nodes.map((node) => (
            <tr key={node.id}>
              <td className="t-name">
                <span className="mono">{node.label || node.id}</span>
              </td>
              <td>{SERVICE_STORY_LANES[serviceStoryLaneIndex(node)]?.label ?? "Uncategorized"}</td>
              <td>{node.type || "—"}</td>
              <td>{node.role ? node.role.replaceAll("_", " ") : "—"}</td>
              <td>
                {node.truthLabel ? (
                  <Badge tone={truthTone(node.truthLabel)}>{uiTruth(node.truthLabel)}</Badge>
                ) : (
                  "—"
                )}
              </td>
            </tr>
          ))}
          {nodes.length === 0 ? (
            <tr>
              <td className="empty" colSpan={5}>
                No derived nodes match this lane filter.
              </td>
            </tr>
          ) : null}
        </tbody>
      </table>
    </div>
  );
}

function DerivedEdgesTable({
  edges,
  labelById,
}: {
  readonly edges: readonly VisualizationEdge[];
  readonly labelById: ReadonlyMap<string, string>;
}): React.JSX.Element {
  return (
    <div
      aria-label="Derived edges table"
      className="topology-table-scroll"
      role="region"
      tabIndex={0}
    >
      <table className="tbl">
        <thead>
          <tr>
            <th>Source</th>
            <th>Relationship</th>
            <th>Target</th>
            <th>Truth</th>
          </tr>
        </thead>
        <tbody>
          {edges.map((edge, idx) => (
            <tr key={edge.id || `${edge.source}->${edge.target}:${edge.relationship}:${idx}`}>
              <td className="mono">{labelById.get(edge.source) ?? edge.source}</td>
              <td>
                <Badge tone="violet">{edge.relationship || "RELATED"}</Badge>
              </td>
              <td className="mono">{labelById.get(edge.target) ?? edge.target}</td>
              <td>
                {edge.truthLabel ? (
                  <Badge tone={truthTone(edge.truthLabel)}>{uiTruth(edge.truthLabel)}</Badge>
                ) : (
                  "—"
                )}
              </td>
            </tr>
          ))}
          {edges.length === 0 ? (
            <tr>
              <td className="empty" colSpan={4}>
                No derived edges match this filter.
              </td>
            </tr>
          ) : null}
        </tbody>
      </table>
    </div>
  );
}
