// pages/topology/TopologyCanvasTab.tsx
// Tab 1 (default, eager): Service Topology Canvas.
// Zero-useEffect loader over GET /api/v0/services/{name}/story and
// GET /api/v0/services/{name}/context via useAsyncResource (AbortSignal,
// resetDataOnReload: true).

import { useState } from "react";

import { TopologyCanvas, TopologyInspector } from "./TopologyCanvasView";
import {
  TopologyErrorBar,
  TopologyLimitations,
  TopologyLoadingState,
  TopologyTruncationBanner,
  TopologyTruthBar,
} from "./TopologySharedParts";
import type { EshuApiClient } from "../../api/client";
import { buildServiceTopology, type TopologyNode } from "../../api/serviceTopology";
import { loadTopologyCanvasData } from "../../api/topologyWorkbench";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { fmt, type ServiceRow } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { RouterSafeLink } from "../repositories/RouterSafeLink";

export interface TopologyCanvasTabProps {
  readonly client?: EshuApiClient;
  readonly onOpenService: (name: string) => void;
  readonly service: ServiceRow;
}

export function TopologyCanvasTab({
  client,
  onOpenService,
  service,
}: TopologyCanvasTabProps): React.JSX.Element {
  const [reloadNonce, setReloadNonce] = useState(0);
  const [selectedNode, setSelectedNode] = useState<TopologyNode | null>(null);
  const [prevServiceKey, setPrevServiceKey] = useState(service.name);

  if (prevServiceKey !== service.name) {
    setPrevServiceKey(service.name);
    setSelectedNode(null);
  }

  const canFetch = client !== undefined && service.name.length > 0;
  const res = useAsyncResource(
    (signal) =>
      client === undefined
        ? Promise.reject(new Error("Eshu API client unavailable"))
        : loadTopologyCanvasData(client, service, { signal }),
    [client, service.name, reloadNonce],
    {
      enabled: canFetch,
      fallbackError: "Failed to load service topology.",
      initialLoading: canFetch,
      resetDataOnReload: true,
    },
  );

  const offlineTopology = canFetch ? null : buildServiceTopology({ service, trafficPaths: [] });
  const topology = res.data?.topology ?? offlineTopology;
  const loadState = res.loading
    ? "loading"
    : res.error !== null
      ? "error"
      : topology?.meta.provenance === "live"
        ? "ready"
        : "unavailable";
  const enc = encodeURIComponent(service.name);

  return (
    <div className="topology-wb-tab-body" data-testid="topology-canvas-tab">
      <div className="topology-wb-status-row">
        <Badge tone={loadState === "ready" ? "teal" : loadState === "error" ? "crit" : "warn"} dot>
          {loadState}
        </Badge>
        {res.data ? (
          <TopologyTruthBar truncation={res.data.truncation} truth={res.data.truth} />
        ) : null}
      </div>

      {res.error !== null ? (
        <TopologyErrorBar onRetry={() => setReloadNonce((n) => n + 1)}>
          {res.error}
        </TopologyErrorBar>
      ) : null}

      {res.loading && res.data === null && res.error === null ? (
        <TopologyLoadingState message={`Loading topology for ${service.name}…`} />
      ) : null}

      {res.data ? (
        <TopologyTruncationBanner
          partialReasons={res.data.partialReasons}
          sourcePartialNotice={res.data.sourcePartialNotice}
          testId="topology-canvas-trunc"
          truncation={res.data.truncation}
        />
      ) : null}

      {topology !== null ? (
        <>
          <div className="grid g-4">
            <StatTile
              color={topology.meta.provenance === "live" ? "var(--teal)" : "var(--ember)"}
              label="Exposure"
              sub={topology.meta.environment}
              value={topology.meta.exposure}
            />
            <StatTile
              color="var(--blue)"
              label="Nodes"
              sub={`${fmt(topology.edges.length)} typed edges`}
              value={fmt(topology.nodes.length)}
            />
            <StatTile
              color="var(--violet)"
              label="Dependencies"
              sub="upstream relationship evidence"
              value={fmt(topology.meta.dependencyCount)}
            />
            <StatTile
              color="var(--ember)"
              label="Service"
              sub={service.repo || "repo pending"}
              value={topology.meta.serviceName}
            />
          </div>

          <Panel
            className="flush"
            title={`${service.name} topology`}
            sub="Click a node for evidence. Open service jumps to the Service Atlas."
            action={
              <div className="topology-wb-panel-actions">
                <RouterSafeLink className="btn-ghost" to={`/service-story/${enc}`}>
                  Service story
                </RouterSafeLink>
                <RouterSafeLink className="btn-ghost" to={`/service-report/${enc}`}>
                  Service report
                </RouterSafeLink>
                <button
                  className="btn-ghost active"
                  onClick={() => onOpenService(service.name)}
                  type="button"
                >
                  Open service
                </button>
              </div>
            }
          >
            <div className="topology-stage">
              <TopologyCanvas
                graph={topology}
                onSelect={setSelectedNode}
                selectedId={selectedNode?.id}
              />
              {selectedNode ? (
                <TopologyInspector
                  graph={topology}
                  node={selectedNode}
                  onClose={() => setSelectedNode(null)}
                />
              ) : null}
            </div>
          </Panel>

          {res.data ? <TopologyLimitations values={res.data.limitations} /> : null}
        </>
      ) : null}
    </div>
  );
}
