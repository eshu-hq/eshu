// pages/DashboardPage.tsx
import { useMemo, useRef, useState } from "react";

import {
  dashboardErrorMessage,
  filterGraphByLayer,
  graphNodeMetric,
  hotEntityRows,
  initialSelection,
  LANDING_LAYERS,
  layerCounts,
  liveAtlasSeeds,
  MAX_SEED_PROBES,
  relationshipMetric,
  relationshipRowsFor,
  selectSeedGraph,
} from "./dashboardModel";
import type { EshuApiClient } from "../api/client";
import { loadEntityMapGraph, resolveEntityName } from "../api/eshuGraph";
import type { RepoListItem } from "../api/repoCatalog";
import { StatTile, Panel, TruthChip } from "../components/atoms";
import { AreaChart, Donut, BarRows } from "../components/charts";
import { GraphCanvas } from "../components/GraphCanvas";
import { SuggestedQuestions } from "../components/SuggestedQuestions";
import { fmt, LAYER_COLOR, SEVERITY_COLOR, uiTruth } from "../console/types";
import type { ConsoleModel, GraphLayer, GraphModel, GraphNode } from "../console/types";
import { useCoalescedResource } from "../hooks/useCoalescedResource";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";
import { useDashboardSuggestedQuestions } from "./useDashboardSuggestedQuestions";
import "./dashboardLive.css";
import "./liveInventory.css";

type AtlasState =
  | { readonly kind: "idle" }
  | { readonly kind: "loading"; readonly seed: string }
  | { readonly kind: "error"; readonly message: string; readonly seed: string };

interface ExpandedAtlas {
  readonly client: EshuApiClient | undefined;
  readonly key: string;
  readonly graph: GraphModel | null;
  readonly state: AtlasState;
}

export function DashboardPage({
  model,
  client,
  onOpenService,
  repositories,
  repositoryCatalog,
}: {
  readonly model: ConsoleModel;
  readonly client?: EshuApiClient;
  readonly onOpenService?: (name: string) => void;
  readonly repositories?: readonly RepoListItem[];
  readonly repositoryCatalog?: RepositoryCatalogState;
}): React.JSX.Element {
  const r = model.runtime;
  const catalogRepositories = repositoryCatalog?.repositories ?? repositories;
  const atlasSeeds = useMemo(
    () => liveAtlasSeeds(model, catalogRepositories),
    [catalogRepositories, model],
  );
  const atlasSeed = atlasSeeds[0];
  const seededGraph = useMemo<GraphModel>(
    () => (atlasSeed ? { nodes: [atlasSeed], edges: [] } : model.graph),
    [atlasSeed, model.graph],
  );
  const [expandedAtlas, setExpandedAtlas] = useState<ExpandedAtlas | null>(null);
  const [enabledLayers, setEnabledLayers] = useState<Record<GraphLayer, boolean>>(
    () =>
      Object.fromEntries(LANDING_LAYERS.map((layer) => [layer, true])) as Record<
        GraphLayer,
        boolean
      >,
  );
  const atlasRequestRef = useRef(0);
  const atlasLoadKey = useMemo(
    () => JSON.stringify(atlasSeeds.map((seed) => [seed.id, seed.kind, seed.label])),
    [atlasSeeds],
  );
  const seedEnabled = Boolean(client && atlasSeeds.length > 0 && model.source === "live");
  const seedRes = useCoalescedResource(
    (isCancelled) => selectSeedGraph(client!, atlasSeeds, isCancelled),
    client,
    `${model.source}:${atlasLoadKey}`,
    seedEnabled,
  );
  const matchingExpanded =
    expandedAtlas && expandedAtlas.client === client && expandedAtlas.key === atlasLoadKey
      ? expandedAtlas
      : null;
  const liveGraph = matchingExpanded?.graph ?? seedRes.data?.graph ?? null;
  const atlasState: AtlasState = matchingExpanded
    ? matchingExpanded.state
    : !seedEnabled
      ? { kind: "idle" }
      : seedRes.loading
        ? { kind: "loading", seed: atlasSeeds[0]?.label ?? "live graph" }
        : seedRes.error
          ? {
              kind: "error",
              message: dashboardErrorMessage(seedRes.error),
              seed: atlasSeeds[0]?.label ?? "live graph",
            }
          : { kind: "idle" };

  const baseGraph = liveGraph ?? seededGraph;
  const graph = useMemo(
    () => filterGraphByLayer(baseGraph, enabledLayers),
    [baseGraph, enabledLayers],
  );
  const layerRows = useMemo(() => layerCounts(baseGraph), [baseGraph]);
  const hotEntities = useMemo(() => hotEntityRows(model, atlasSeeds), [atlasSeeds, model]);
  const [selectedNode, setSelectedNode] = useState<GraphNode | undefined>(undefined);
  const sel =
    selectedNode && graph.nodes.some((n) => n.id === selectedNode.id)
      ? selectedNode
      : initialSelection(graph);
  const atlasLabel = sel?.label ?? atlasSeed?.label ?? "live graph";
  const graphNodeCount = graphNodeMetric(model);
  const relationshipCount = relationshipMetric(model, baseGraph);
  const {
    error: suggestedQuestionsError,
    failures: suggestedQuestionFailures,
    questions: suggestedQuestions,
  } = useDashboardSuggestedQuestions(
    client,
    model.source === "live",
    catalogRepositories,
    repositoryCatalog,
  );
  const selectedSpotlightName =
    sel && (sel.kind === "service" || sel.kind === "workload") ? sel.label : null;
  const nodeLabels = useMemo(
    () => new Map(graph.nodes.map((node) => [node.id, node.label])),
    [graph.nodes],
  );
  const sevTotals = model.vulnerabilities.reduce(
    (a, v) => {
      const k = v.severity as keyof typeof a;
      if (k in a) a[k] += 1;
      return a;
    },
    { critical: 0, high: 0, medium: 0, low: 0 },
  );
  const relRows = useMemo(
    () => relationshipRowsFor(model.relationships, graph),
    [model.relationships, graph],
  );
  const serviceNames = new Set(model.services.map((s) => s.name));

  async function expandAtlasNode(node: GraphNode): Promise<void> {
    const requestID = atlasRequestRef.current + 1;
    atlasRequestRef.current = requestID;
    const targetClient = client;
    const targetKey = atlasLoadKey;
    setSelectedNode(node);
    if (!targetClient || model.source !== "live") return;
    setExpandedAtlas((prev) => ({
      client: targetClient,
      key: targetKey,
      graph: prev && prev.client === targetClient && prev.key === targetKey ? prev.graph : null,
      state: { kind: "loading", seed: node.label },
    }));
    try {
      const resolved = await resolveEntityName(targetClient, node.label);
      const next = await loadEntityMapGraph(targetClient, resolved);
      if (requestID !== atlasRequestRef.current) return;
      setExpandedAtlas({
        client: targetClient,
        key: targetKey,
        graph: next,
        state: { kind: "idle" },
      });
      setSelectedNode(initialSelection(next));
    } catch (error) {
      if (requestID !== atlasRequestRef.current) return;
      setExpandedAtlas((prev) => ({
        client: targetClient,
        key: targetKey,
        graph: prev && prev.client === targetClient && prev.key === targetKey ? prev.graph : null,
        state: { kind: "error", message: dashboardErrorMessage(error), seed: node.label },
      }));
    }
  }

  return (
    <div className="page">
      <Panel
        className="dashboard-atlas-panel flush"
        title="Code-to-cloud topology"
        sub={`${atlasLabel} neighbourhood — click any node or relationship edge to read its evidence`}
        action={
          selectedSpotlightName && onOpenService ? (
            <button className="btn-ghost" onClick={() => onOpenService(selectedSpotlightName)}>
              Open spotlight →
            </button>
          ) : null
        }
      >
        <div className="dashboard-atlas-controls">
          <div className="dashboard-layer-toggles" aria-label="Topology layers">
            {layerRows.map((layer) => (
              <button
                aria-pressed={enabledLayers[layer.layer]}
                className={`layer-toggle ${enabledLayers[layer.layer] ? "on" : "off"}`}
                key={layer.layer}
                onClick={() =>
                  setEnabledLayers((current) => ({
                    ...current,
                    [layer.layer]: !current[layer.layer],
                  }))
                }
                style={{ "--lc": LAYER_COLOR[layer.layer] } as React.CSSProperties}
              >
                <i style={{ background: LAYER_COLOR[layer.layer] }} />
                <span>{layer.layer}</span>
                <span className="lt-n">{fmt(layer.count)}</span>
              </button>
            ))}
          </div>
          <div className="dashboard-hot-entities">
            <span>Hot entities</span>
            {hotEntities.map((entity) => (
              <button
                disabled={!onOpenService}
                key={entity.id}
                onClick={() => onOpenService?.(entity.name)}
              >
                {entity.name}
              </button>
            ))}
            <small>
              Seeded from the live graph neighbourhood (probes capped at {MAX_SEED_PROBES}).
            </small>
          </div>
        </div>
        <div className="dashboard-atlas-layout">
          {graph.nodes.length ? (
            <GraphCanvas
              graph={graph}
              height={520}
              onSelect={(node) => {
                void expandAtlasNode(node);
              }}
              selectedId={sel?.id}
            />
          ) : (
            <div className="gcanvas" style={{ height: 520, display: "grid", placeItems: "center" }}>
              <p className="empty">No graph entities are available from the live model yet.</p>
            </div>
          )}
          <aside
            className="dashboard-atlas-inspector"
            aria-label="Relationship atlas inspector"
            tabIndex={0}
          >
            {sel ? (
              <div className="inspector">
                <div className="insp-head">
                  <div>
                    <div className="insp-kind">{sel.kind}</div>
                    <div className="insp-title">{sel.label}</div>
                  </div>
                </div>
                {sel.sub ? (
                  <div className="t-mut mono" style={{ fontSize: ".82rem" }}>
                    {sel.sub}
                  </div>
                ) : null}
                {sel.truth ? <TruthChip level={sel.truth} /> : null}
                {(sel.kind === "service" || sel.kind === "workload") && onOpenService ? (
                  <button
                    className="btn-ghost active"
                    style={{ width: "100%", justifyContent: "center" }}
                    onClick={() => onOpenService(sel.label)}
                  >
                    Open spotlight →
                  </button>
                ) : null}
                {atlasState.kind === "loading" ? (
                  <p className="empty">Loading relationships for {atlasState.seed}…</p>
                ) : null}
                {atlasState.kind === "error" ? (
                  <p className="src-err">
                    Relationship atlas unavailable for {atlasState.seed}: {atlasState.message}
                  </p>
                ) : null}
                <div className="insp-evi">
                  {graph.edges
                    .filter((e) => e.s === sel.id || e.t === sel.id)
                    .map((e, i) => {
                      const endpointID = e.s === sel.id ? e.t : e.s;
                      const endpointLabel = nodeLabels.get(endpointID) ?? endpointID;
                      return (
                        <div
                          className="insp-evi-row"
                          key={i}
                          title={endpointLabel === endpointID ? undefined : endpointID}
                        >
                          {e.verb} {e.s === sel.id ? "→" : "←"} {endpointLabel}
                        </div>
                      );
                    })}
                </div>
              </div>
            ) : (
              <p className="empty">Select a node.</p>
            )}
          </aside>
        </div>
      </Panel>

      <div className="dashboard-stat-grid grid g-4 mt">
        <StatTile
          label="Graph nodes"
          value={graphNodeCount === null ? "—" : fmt(graphNodeCount)}
          spark={model.series.graphNodes.length ? model.series.graphNodes : undefined}
          color="var(--teal)"
          sub={
            graphNodeCount === null ? "node count metric unavailable" : "graph backend node metric"
          }
        />
        <StatTile
          label="Relationships"
          value={relationshipCount === null ? "—" : fmt(relationshipCount)}
          spark={model.series.graphEdges.length ? model.series.graphEdges : undefined}
          color="var(--ember)"
          sub={
            relationshipCount === null
              ? "relationship count metric unavailable"
              : `${relRows.length} typed verbs observed`
          }
        />
        <StatTile
          label="Indexed repos"
          value={fmt(r.repositories)}
          color="var(--blue)"
          sub={`${fmt(r.workloads)} services · ${fmt(r.instances)} workloads`}
        />
        <StatTile
          label="Queue outstanding"
          value={fmt(r.queueOutstanding)}
          spark={model.series.queueDepth.length ? model.series.queueDepth : undefined}
          color="var(--violet)"
          sub={`${fmt(r.inFlight)} in-flight · ${fmt(r.deadLetters)} dead-letter`}
        />
      </div>

      <div className="dashboard-insight-grid grid mt">
        <Panel title="Ingestion throughput" sub="Facts committed per minute">
          {model.series.ingestRate.length ? (
            <AreaChart data={model.series.ingestRate} color="var(--teal)" h={190} unit=" f/m" />
          ) : (
            <p className="empty" style={{ padding: "48px 12px" }}>
              Trend history appears when a Prometheus/Mimir metrics source has recent samples.
              Current queue and runtime numbers are shown above.
            </p>
          )}
        </Panel>
        <Panel
          title="Security posture"
          sub={`${sevTotals.critical} critical · ${sevTotals.high} high`}
        >
          <div style={{ display: "grid", placeItems: "center", marginBottom: 12 }}>
            <Donut
              size={138}
              thickness={17}
              center={{ value: sevTotals.critical + sevTotals.high, label: "crit + high" }}
              segments={(["critical", "high", "medium", "low"] as const).map((k) => ({
                label: k,
                value: sevTotals[k],
                color: SEVERITY_COLOR[k],
              }))}
            />
          </div>
        </Panel>
      </div>

      <Panel className="mt" title="Relationship coverage" sub="Most-observed typed verbs">
        {relRows.length > 0 ? (
          <BarRows rows={relRows} />
        ) : (
          <p className="empty">No typed relationships loaded for the current topology selection.</p>
        )}
      </Panel>

      <Panel className="mt" title="Suggested questions" sub="Source-backed next reads">
        {suggestedQuestionsError ? (
          <p className="src-err" role="alert">
            Suggested questions are unavailable from this source.
          </p>
        ) : (
          <>
            {suggestedQuestionFailures.length > 0 ? (
              <p className="src-err" role="alert">
                Some suggested questions are unavailable: {suggestedQuestionFailures.join(", ")}.
              </p>
            ) : null}
            <SuggestedQuestions questions={suggestedQuestions} />
          </>
        )}
      </Panel>

      <Panel
        className="dashboard-findings-panel mt flush"
        title="Needs attention"
        sub="Highest-severity findings with evidence"
      >
        {model.findings.length === 0 ? (
          <p className="empty" style={{ padding: "20px 16px" }}>
            No high-severity findings in the current summary window.
          </p>
        ) : (
          <div
            aria-label="Highest-severity findings table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="tbl">
              <thead>
                <tr>
                  <th>Finding</th>
                  <th>Type</th>
                  <th>Entity</th>
                  <th>Truth</th>
                </tr>
              </thead>
              <tbody>
                {model.findings.map((f) => {
                  // Only services/workloads have a spotlight drawer. Findings keyed by
                  // a repo or other entity (e.g. dead code) must not open an empty one.
                  const canOpen = onOpenService !== undefined && serviceNames.has(f.entity);
                  return (
                    <tr
                      key={f.id}
                      onClick={canOpen ? () => onOpenService(f.entity) : undefined}
                      style={canOpen ? { cursor: "pointer" } : undefined}
                    >
                      <td className="cell-stack">
                        <span style={{ color: "var(--bone)", fontWeight: 600 }}>{f.title}</span>
                        <small>{f.detail}</small>
                      </td>
                      <td className="t-mut">{f.type}</td>
                      <td className="t-name">{f.entity}</td>
                      <td>
                        <TruthChip level={uiTruth(f.truth)} />
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </div>
  );
}
