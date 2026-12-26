// pages/codeGraph/CodeGraphGraphPanel.tsx
// Relationship graph canvas and analyzer for /code-graph (#12805).
// Zero-effect: graph and import-cycle reads run through
// useAsyncResource with AbortSignal and resetDataOnReload.

import { useState } from "react";
import { Link } from "react-router";

import type { EshuApiClient } from "../../api/client";
import { loadCodeGraph, type LoadedCodeGraph } from "../../api/codeGraphLoader";
import { loadCodeImportCycles } from "../../api/codeImports";
import type { RepoListItem } from "../../api/repoCatalog";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { GraphCanvas } from "../../components/GraphCanvas";
import type { FindingRow, GraphModel, GraphNode, SectionProvenance } from "../../console/types";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import type { ImportCycleState } from "../CodeGraphPageSupport";
import {
  codeGraphSelectionKey,
  deadOnlyGraph,
  emptyImportCycleState,
  explorerQueryFor,
  findingForNode,
  hotspotRows,
  ImportCyclesPanel,
  locationFromFinding,
  locationFromNode,
  sourceHref,
  sourceHrefFromNode,
  sourceMetadataStatus,
  symbolFromFinding,
  withDeadSiblings,
} from "../CodeGraphPageSupport";
import { RelationshipTruthPanel } from "../RelationshipTruthPanel";
import type { CodeGraphSelection } from "../useCodeGraphSelection";

const EMPTY_GRAPH: GraphModel = { nodes: [], edges: [] };

export function CodeGraphGraphPanel({
  candidates,
  client,
  findingsProvenance = "live",
  selection,
}: {
  readonly candidates: readonly FindingRow[];
  readonly client?: EshuApiClient;
  readonly findingsProvenance?: SectionProvenance;
  readonly selection: CodeGraphSelection;
}): React.JSX.Element {
  const deadCodeReady =
    findingsProvenance === "live" ||
    findingsProvenance === "empty" ||
    findingsProvenance === "demo";
  const deadCodeUnavailable = findingsProvenance === "unavailable";
  const selected = selection.selected;
  const selectedRepositoryId = selection.repository?.id ?? "";
  const evidenceFindings = selected
    ? [
        selected,
        ...candidates.filter(
          (finding) => (finding.entityId ?? finding.id) !== (selected.entityId ?? selected.id),
        ),
      ]
    : candidates;
  const selectedGraphKey = codeGraphSelectionKey(
    selectedRepositoryId,
    selected?.entityId ?? selected?.id ?? "",
  );
  const [focusedState, setFocusedState] = useState<{
    readonly key: string;
    readonly nodeId: string;
  }>({
    key: "",
    nodeId: "",
  });
  const focusedNodeId =
    focusedState.key === selectedGraphKey
      ? focusedState.nodeId
      : (selected?.entityId ?? selected?.id);
  const [graphRetryNonce, setGraphRetryNonce] = useState(0);
  const graphResource = useAsyncResource<LoadedCodeGraph>(
    async (signal) => {
      if (!client || !selected?.entityId) {
        return { graph: deadOnlyGraph(selected, candidates) };
      }
      const target = {
        entityId: selected.entityId,
        id: selected.id,
        name: symbolFromFinding(selected),
        repoId: selectedRepositoryId,
      };
      const loaded = await loadCodeGraph(client, target, signal);
      return {
        coverage: loaded.coverage,
        graph: withDeadSiblings(loaded.graph, selected, candidates),
      };
    },
    [client, graphRetryNonce, selectedGraphKey],
    {
      enabled: true,
      fallbackError: "failed to load code graph",
      resetDataOnReload: true,
    },
  );
  const cycleResource = useAsyncResource(
    async (signal) => {
      if (!client || selectedRepositoryId === "") {
        return { cycles: [], truncated: false, hasMore: false, nextOffset: null };
      }
      return loadCodeImportCycles(client, selectedRepositoryId, 6, signal);
    },
    [client, selectedRepositoryId],
    {
      enabled: client !== undefined && selectedRepositoryId !== "",
      fallbackError: "failed to load import cycles",
      resetDataOnReload: true,
    },
  );
  const offlineGraph = !client || !selected?.entityId ? deadOnlyGraph(selected, candidates) : null;
  const busy = offlineGraph !== null ? false : graphResource.loading;
  const visibleGraph = offlineGraph ?? graphResource.data?.graph ?? EMPTY_GRAPH;
  const visibleGraphError = offlineGraph !== null ? "" : (graphResource.error ?? "");
  const visibleCoverage = offlineGraph !== null ? undefined : graphResource.data?.coverage;
  const visibleCycleState: ImportCycleState =
    !client || selectedRepositoryId === ""
      ? emptyImportCycleState
      : cycleResource.loading
        ? { ...emptyImportCycleState, status: "loading" }
        : cycleResource.error
          ? {
              status: "error",
              cycles: [],
              error: cycleResource.error,
              truncated: false,
              hasMore: false,
              nextOffset: null,
            }
          : cycleResource.data
            ? {
                status: "ready",
                cycles: cycleResource.data.cycles,
                error: "",
                truncated: cycleResource.data.truncated,
                hasMore: cycleResource.data.hasMore,
                nextOffset: cycleResource.data.nextOffset,
              }
            : { ...emptyImportCycleState, status: "loading" };
  const deadInRepo = candidates.filter((finding) =>
    findingBelongsToRepository(finding, selection.repository),
  );
  const importEdges = visibleGraph.edges.filter((edge) => edge.verb === "IMPORTS").length;
  const callEdges = visibleGraph.edges.filter((edge) => edge.verb === "CALLS").length;
  const hotspots = hotspotRows(visibleGraph);
  const focusedNode =
    visibleGraph.nodes.find((node) => node.id === focusedNodeId) ??
    visibleGraph.nodes.find((node) => node.id === selected?.entityId) ??
    visibleGraph.nodes[0];
  const focusedFinding = findingForNode(focusedNode, evidenceFindings);
  const focusedDegree = focusedNode
    ? visibleGraph.edges.filter((edge) => edge.s === focusedNode.id || edge.t === focusedNode.id)
        .length
    : 0;
  const focusedSourceHref = focusedFinding
    ? sourceHref(focusedFinding)
    : sourceHrefFromNode(focusedNode);
  const focusedRepository =
    focusedFinding?.entity ??
    focusedNode?.source?.repoName ??
    focusedNode?.source?.repoId ??
    selected?.entity ??
    "unknown";
  const explorerQuery = explorerQueryFor(focusedNode, focusedFinding, focusedRepository);
  const focusedLocation = focusedFinding
    ? locationFromFinding(focusedFinding)
    : locationFromNode(focusedNode);
  const focusedSourceStatus = sourceMetadataStatus(focusedNode, focusedFinding, focusedSourceHref);

  function selectGraphNode(node: GraphNode): void {
    setFocusedState({ key: selectedGraphKey, nodeId: node.id });
  }

  function selectCandidate(id: string): void {
    const next = candidates.find((finding) => finding.id === id);
    setFocusedState({
      key: selectedGraphKey,
      nodeId: next ? `dead:${next.id}` : `dead:${id}`,
    });
  }

  return (
    <>
      <div className="grid g-4">
        <StatTile
          label="Modules"
          value={visibleGraph.nodes.filter((node) => !node.id.startsWith("dead:")).length}
          color="var(--teal)"
          sub={selection.repository?.name ?? "no repository"}
        />
        <StatTile label="Import edges" value={importEdges} color="var(--blue)" sub="module graph" />
        <StatTile
          label="Call edges"
          value={callEdges}
          color="var(--ember)"
          sub="function call graph"
        />
        <StatTile
          label="Dead symbols"
          value={deadCodeReady ? deadInRepo.length : "—"}
          color="var(--crit)"
          sub={
            !deadCodeReady
              ? deadCodeUnavailable
                ? "API not available"
                : "loading"
              : deadInRepo.length
                ? "orphaned"
                : "none in repo"
          }
        />
      </div>
      <div className="explorer-layout mt">
        <div className="gcanvas-shell">
          {selection.loading || busy ? (
            <div className="conn-state compact">
              <div className="conn-spinner" aria-hidden />
              <p>Loading code graph...</p>
            </div>
          ) : (
            <GraphCanvas
              graph={visibleGraph}
              layout="layered"
              height={560}
              selectedId={focusedNode?.id ?? selected?.entityId}
              onSelect={selectGraphNode}
            />
          )}
          {visibleGraphError ? (
            <div>
              <p className="src-err">{visibleGraphError}</p>
              <button
                className="btn-ghost"
                type="button"
                onClick={() => setGraphRetryNonce((current) => current + 1)}
              >
                Retry relationship graph
              </button>
            </div>
          ) : null}
          {selection.error ? (
            <div>
              <p className="src-err">{selection.error}</p>
              {selection.repository ? (
                <button className="btn-ghost" type="button" onClick={selection.retry}>
                  Retry repository graph
                </button>
              ) : null}
            </div>
          ) : null}
          <div className="t-mut" style={{ fontSize: ".74rem", marginTop: 8 }}>
            {selected
              ? `${symbolFromFinding(selected)} · ${selected.language ?? "code"} · ${selected.filePath ?? "source path unavailable"}`
              : selection.loading
                ? "Loading repository symbols."
                : selection.repository
                  ? `No modeled code symbols returned for ${selection.repository.name}.`
                  : "No code symbol selected."}
          </div>
          {!selection.loading &&
          !busy &&
          !visibleGraphError &&
          selected &&
          visibleGraph.edges.length === 0 ? (
            <p className="t-mut" style={{ fontSize: ".78rem", margin: "8px 0 0" }}>
              No modeled code relationships returned for{" "}
              {selection.repository?.name ?? "this repository"}.
            </p>
          ) : null}
        </div>
        <Panel title="Analyzer">
          <div className="section-label">Selected symbol</div>
          {focusedNode ? (
            <div className="selected-code-node">
              <div
                className="row"
                style={{ justifyContent: "space-between", gap: 8, alignItems: "center" }}
              >
                <strong className="mono">{focusedNode.label}</strong>
                <Badge tone={focusedFinding?.type === "Dead code" ? "crit" : "neutral"}>
                  {focusedFinding?.classification ?? focusedNode.kind}
                </Badge>
              </div>
              <div className="kv-list" style={{ marginTop: 10 }}>
                <div className="kv">
                  <span>Repository</span>
                  <strong>{focusedRepository}</strong>
                </div>
                <div className="kv">
                  <span>Location</span>
                  {focusedSourceHref ? (
                    <Link className="mono" to={focusedSourceHref}>
                      {focusedLocation}
                    </Link>
                  ) : (
                    <strong className="mono">{focusedLocation}</strong>
                  )}
                </div>
                <div className="kv">
                  <span>Graph degree</span>
                  <strong>{focusedDegree}</strong>
                </div>
                <div className="kv">
                  <span>Evidence</span>
                  <strong>{focusedFinding?.truth ?? focusedNode.truth ?? "derived"}</strong>
                </div>
              </div>
              <div className="row" style={{ gap: 8, flexWrap: "wrap", marginTop: 12 }}>
                {focusedNode.id !== (selected?.entityId ?? selected?.id) &&
                !focusedNode.id.startsWith("dead:") ? (
                  <button
                    className="btn-ghost active"
                    onClick={() => selection.selectEntity(focusedNode.id)}
                    type="button"
                  >
                    Center graph here
                  </button>
                ) : null}
                {focusedSourceHref ? (
                  <Link className="btn-ghost active" to={focusedSourceHref}>
                    Open source
                  </Link>
                ) : null}
                <Link className="btn-ghost" to={`/explorer?q=${encodeURIComponent(explorerQuery)}`}>
                  Explore repo graph
                </Link>
                {focusedFinding?.type === "Dead code" && focusedFinding.filePath ? (
                  <Link
                    className="btn-ghost"
                    to={`/dead-code?q=${encodeURIComponent(focusedFinding.filePath)}`}
                  >
                    Filter dead code
                  </Link>
                ) : null}
              </div>
              {focusedSourceStatus ? (
                <p className="t-mut" style={{ fontSize: ".78rem", margin: "8px 0 0" }}>
                  {focusedSourceStatus}
                </p>
              ) : null}
            </div>
          ) : (
            <p className="empty" style={{ textAlign: "left" }}>
              Click a graph node to inspect evidence and next actions.
            </p>
          )}

          {selection.hubFunctions.length > 0 ? (
            <>
              <div className="section-label" style={{ marginTop: 14 }}>
                Top hub functions · {selection.hubFunctions.length}
              </div>
              <div className="conn-list" data-testid="codegraph-hub-functions">
                {selection.hubFunctions.slice(0, 8).map((hub) => (
                  <button
                    className={
                      (selected?.entityId ?? selected?.id) === hub.entityId
                        ? "dead-row active"
                        : "dead-row"
                    }
                    key={hub.entityId}
                    onClick={() => selection.selectEntity(hub.entityId)}
                    type="button"
                  >
                    <span className="mono">{hub.name}</span>{" "}
                    <span className="t-mut">
                      {hub.totalDegree} {hub.totalDegree === 1 ? "call" : "calls"} (
                      {hub.incomingCalls} in · {hub.outgoingCalls} out)
                    </span>
                  </button>
                ))}
              </div>
            </>
          ) : null}

          <div className="section-label">Hotspots · most-referenced</div>
          <div className="kv-list">
            {hotspots.map((row) => (
              <div className="kv" key={row.id}>
                <span className="mono" style={{ fontSize: ".76rem" }}>
                  {row.label}
                </span>
                <strong>{row.count}</strong>
              </div>
            ))}
            {hotspots.length === 0 ? (
              <p className="empty" style={{ textAlign: "left" }}>
                No relationship hotspots returned.
              </p>
            ) : null}
          </div>
          <RelationshipTruthPanel graph={visibleGraph} coverage={visibleCoverage} />
          <ImportCyclesPanel state={visibleCycleState} />
          <div className="section-label" style={{ marginTop: 16 }}>
            Dead in this repo · {deadCodeReady ? deadInRepo.length : "—"}
          </div>
          {!deadCodeReady ? (
            <p className="empty" style={{ padding: "6px 0", textAlign: "left" }}>
              {deadCodeUnavailable
                ? "Dead-code scan unavailable from the current API backend."
                : "Loading dead-code candidates…"}
            </p>
          ) : deadInRepo.length ? (
            <div className="conn-list">
              {deadInRepo.map((finding) => (
                <button
                  type="button"
                  className="dead-row"
                  key={finding.id}
                  onClick={() => selectCandidate(finding.id)}
                >
                  <span className="mono">{symbolFromFinding(finding)}</span>{" "}
                  <span className="t-mut">{finding.classification ?? "candidate"}</span>
                </button>
              ))}
            </div>
          ) : (
            <p className="empty" style={{ padding: "6px 0", textAlign: "left" }}>
              No dead code in this repository.
            </p>
          )}
          <div className="section-label" style={{ marginTop: 16 }}>
            Scan window
          </div>
          <div className="kv-list">
            <div className="kv">
              <span>Dead candidates</span>
              <strong>{deadCodeReady ? fmt(candidates.length) : "—"}</strong>
            </div>
            <div className="kv">
              <span>Selected repo</span>
              <strong>{deadCodeReady ? deadInRepo.length : "—"}</strong>
            </div>
            {selection.truncated ? (
              <div className="kv">
                <span>Structural inventory</span>
                <strong>first 100 symbols</strong>
              </div>
            ) : null}
          </div>
        </Panel>
      </div>
    </>
  );
}

function findingBelongsToRepository(
  finding: FindingRow,
  repository: RepoListItem | undefined,
): boolean {
  if (!repository) return false;
  const scope = finding.repoId?.trim() || finding.entity.trim();
  return scope === repository.id || scope === repository.name || scope === repository.repoSlug;
}
