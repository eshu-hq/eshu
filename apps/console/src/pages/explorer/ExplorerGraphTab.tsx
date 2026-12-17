// pages/explorer/ExplorerGraphTab.tsx
// Default /explorer tab (#12816): search box, Direct/Neighborhood modes, layer
// filters, the graph canvas, and the inspector. Live reads go through
// useExplorerGraph (useAsyncResource), so the tab holds no effects. Selection
// and open evidence are tagged with the result they belong to, so a new load
// never shows the previous graph's selection.
import { useMemo, useState } from "react";

import { useExplorerGraph, type GraphResult } from "./useExplorerGraph";
import type { EshuApiClient } from "../../api/client";
import type { EvidencePanelData } from "../../components/EvidencePanel";
import { GraphCanvas } from "../../components/GraphCanvas";
import { graphNodeEvidencePanelData } from "../../components/graphEvidencePanel";
import { StudioAmbiguousPicker } from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import type { ConsoleModel, GraphLayer, GraphModel, GraphNode } from "../../console/types";
import {
  DeploymentDetailButton,
  EXPLORER_LAYERS,
  ExplorerLayerFilters,
} from "../ExplorerGraphControls";
import { currentCenterId, hasDeploymentEvidence } from "../ExplorerGraphHelpers";
import { ExplorerInspector } from "../ExplorerInspector";

const EMPTY_GRAPH: GraphModel = { nodes: [], edges: [] };

interface Tagged<T> {
  readonly owner: GraphResult | GraphModel | null;
  readonly value: T;
}

export function ExplorerGraphTab({
  client,
  layout,
  live,
  model,
  onOpenService,
  onSearch,
  seed,
}: {
  readonly client?: EshuApiClient;
  readonly layout: "layered" | "radial";
  readonly live: boolean;
  readonly model: ConsoleModel;
  readonly onOpenService?: (name: string) => void;
  // onSearch mirrors a submitted search into the URL (?q=) for deep links.
  readonly onSearch: (query: string) => void;
  readonly seed: string;
}): React.JSX.Element {
  const graphState = useExplorerGraph({ client, live, model, seed });
  // draft is the operator's unsubmitted input, tagged with the seed it was
  // typed under so an external ?q= change shows the new query instead.
  const [draft, setDraft] = useState<{ readonly seed: string; readonly value: string } | null>(
    null,
  );
  const [on, setOn] = useState<Record<GraphLayer, boolean>>(
    () =>
      Object.fromEntries(EXPLORER_LAYERS.map((layer) => [layer, true])) as Record<
        GraphLayer,
        boolean
      >,
  );
  const [picked, setPicked] = useState<Tagged<GraphNode> | null>(null);
  // evidence holds the inline evidence-panel data for the node or edge the
  // operator is inspecting. It is decoupled from the selection so opening edge
  // evidence does not recenter the graph.
  const [evidence, setEvidence] = useState<Tagged<EvidencePanelData | null> | null>(null);

  const result = graphState.result;
  const base: GraphModel = live ? (result?.graph ?? EMPTY_GRAPH) : model.graph;
  const owner: GraphResult | GraphModel | null = live ? result : model.graph;
  const query =
    (draft !== null && draft.seed === seed ? draft.value : null) ?? requestQuery(graphState) ?? "";
  const selected =
    picked !== null && picked.owner === owner
      ? picked.value
      : live
        ? result?.selected
        : model.graph.nodes.find((n) => n.hero);
  const openEvidence = evidence !== null && evidence.owner === owner ? evidence.value : null;
  const hint = live ? (result?.hint ?? "") : "";
  const busy = graphState.busy;

  const graph = useMemo(() => {
    const edges = base.edges.filter((e) => on[e.layer]);
    const keep = new Set<string>();
    const incident = new Set<string>();
    base.edges.forEach((e) => {
      incident.add(e.s);
      incident.add(e.t);
    });
    edges.forEach((e) => {
      keep.add(e.s);
      keep.add(e.t);
    });
    base.nodes.forEach((n) => {
      if (n.hero) keep.add(n.id);
    });
    return {
      nodes: base.nodes.filter((n) => keep.has(n.id) || !incident.has(n.id)),
      edges,
    };
  }, [base, on]);

  function submit(): void {
    const next = query.trim();
    if (next === "") return;
    // The submitted query becomes ?q=, so tag the request with it as its seed.
    setDraft(null);
    graphState.search(next, undefined, next);
    onSearch(next);
  }

  function onSelect(node: GraphNode): void {
    setPicked({ owner, value: node });
    setEvidence({ owner, value: graphNodeEvidencePanelData(node) });
    if ((node.kind === "service" || node.kind === "workload") && onOpenService) {
      onOpenService(node.label);
    }
  }

  function centerOnNode(node: GraphNode): void {
    if (!client || node.id === currentCenterId(base)) return;
    setDraft(null);
    graphState.center(node);
  }

  return (
    <div data-testid="explorer-graph-tab">
      {live ? (
        <div className="explorer-filters" style={{ gap: 8 }}>
          <div className="searchbox" style={{ minWidth: 280, height: 36, margin: 0 }}>
            <input
              aria-label="Entity search"
              placeholder="Entity / symbol / service name…"
              value={query}
              onChange={(e) => setDraft({ seed, value: e.target.value })}
              onKeyDown={(e) => {
                if (e.key === "Enter" && query) submit();
              }}
            />
          </div>
          <button className="btn-ghost active" onClick={submit} disabled={busy} type="button">
            {busy ? "Loading…" : "Load"}
          </button>
          <div className="seg">
            <button
              className={graphState.mode === "direct" ? "active" : ""}
              onClick={() => graphState.pickMode("direct", query)}
              type="button"
            >
              Direct
            </button>
            <button
              className={graphState.mode === "neighborhood" ? "active" : ""}
              onClick={() => graphState.pickMode("neighborhood", query)}
              type="button"
            >
              Neighborhood
            </button>
          </div>
          <DeploymentDetailButton
            busy={busy || query.trim() === ""}
            detail={graphState.detail}
            onToggle={() =>
              graphState.search(query, graphState.detail === "summary" ? "expanded" : "summary")
            }
            visible={graphState.mode === "neighborhood" && hasDeploymentEvidence(base)}
          />
          {graphState.error ? (
            <span className="src-err" role="alert" style={{ marginTop: 0 }}>
              ⚠ {graphState.error}
              <button className="btn-ghost explorer-retry" onClick={graphState.retry} type="button">
                Retry
              </button>
            </span>
          ) : null}
          {!graphState.error && hint ? (
            <span className="t-mut" style={{ marginTop: 0, fontSize: ".78rem" }}>
              {hint}
            </span>
          ) : null}
        </div>
      ) : null}

      {live && result?.ambiguousCandidates && result.ambiguousCandidates.length > 0 ? (
        <div style={{ marginBottom: 12 }}>
          <StudioAmbiguousPicker
            candidates={result.ambiguousCandidates}
            noun="workloads"
            onRetry={graphState.retry}
            onSelect={(candidate) => {
              setDraft(null);
              graphState.search(candidate.serviceId, undefined, candidate.serviceId);
              onSearch(candidate.serviceId);
            }}
            selector={result.ambiguousSelector ?? query}
          />
        </div>
      ) : null}

      <ExplorerLayerFilters
        enabled={on}
        onToggle={(layer) => setOn((current) => ({ ...current, [layer]: !current[layer] }))}
      />

      <div className="explorer-layout">
        <div className="gcanvas-shell">
          <GraphCanvas
            graph={graph}
            layout={layout}
            height={640}
            onSelect={onSelect}
            selectedId={selected?.id}
          />
        </div>
        <ExplorerInspector
          base={base}
          busy={busy}
          evidence={openEvidence}
          live={live}
          onCenter={centerOnNode}
          onEvidenceChange={(value) => setEvidence({ owner, value })}
          relationships={model.relationships}
          selected={selected}
        />
      </div>
    </div>
  );
}

function requestQuery(state: ReturnType<typeof useExplorerGraph>): string | null {
  const request = state.request;
  if (request === null) return null;
  return request.kind === "resolve" ? request.query : request.node.label;
}
