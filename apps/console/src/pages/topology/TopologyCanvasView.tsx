// pages/topology/TopologyCanvasView.tsx
// Interactive SVG graph and evidence inspector for the /topology canvas tab.
// Node colors reference CSS design tokens so dark and light themes preserve
// WCAG AA contrast with zero hardcoded hex values.

import type { KeyboardEvent } from "react";

import type {
  ServiceTopology,
  TopologyEdge,
  TopologyKind,
  TopologyNode,
} from "../../api/serviceTopology";
import { LAYER_COLOR } from "../../console/types";

const KIND_COLOR: Record<TopologyKind, string> = {
  edge: "var(--ember)",
  hostname: "var(--teal)",
  origin: "var(--violet)",
  pending: "var(--muted)",
  repo: "var(--bone)",
  runtime: "var(--blue)",
  service: "var(--ember)",
  workload: "var(--teal)",
};

export function TopologyCanvas({
  graph,
  onSelect,
  selectedId,
}: {
  readonly graph: ServiceTopology;
  readonly onSelect: (node: TopologyNode) => void;
  readonly selectedId?: string;
}): React.JSX.Element {
  const byId = new Map(graph.nodes.map((node) => [node.id, node]));
  const activeEdges =
    selectedId === undefined
      ? new Set<string>()
      : new Set(
          graph.edges
            .filter((edge) => edge.s === selectedId || edge.t === selectedId)
            .flatMap((edge) => [edge.s, edge.t]),
        );

  return (
    <div className="topology-canvas" tabIndex={0}>
      <svg aria-label={`${graph.meta.serviceName} topology`} viewBox="0 0 1360 560">
        <defs>
          <marker
            id="topology-arrow"
            markerHeight="9"
            markerWidth="9"
            orient="auto"
            refX="7.5"
            refY="4"
          >
            <path d="M0 0 L8 4 L0 8 Z" fill="var(--edge)" />
          </marker>
        </defs>
        <text className="topology-lane" x="40" y="46">
          TRAFFIC PATH
        </text>
        <line className="topology-lane-line" x1="40" x2="1240" y1="60" y2="60" />
        <text className="topology-lane" x="40" y="332">
          SUPPLY CHAIN
        </text>
        <line className="topology-lane-line" x1="40" x2="1240" y1="346" y2="346" />
        {graph.edges.map((edge) => {
          const source = byId.get(edge.s);
          const target = byId.get(edge.t);
          if (source === undefined || target === undefined) return null;
          return (
            <TopologyEdgePath
              edge={edge}
              key={`${edge.s}:${edge.t}:${edge.verb}`}
              source={source}
              target={target}
            />
          );
        })}
        {graph.nodes.map((node) => (
          <TopologyNodeView
            active={selectedId === undefined || selectedId === node.id || activeEdges.has(node.id)}
            key={node.id}
            node={node}
            onSelect={onSelect}
            selected={selectedId === node.id}
          />
        ))}
      </svg>
      <div className="topology-legend">
        {(["infra", "runtime", "deploy", "code"] as const).map((layer) => (
          <span key={layer}>
            <i style={{ background: LAYER_COLOR[layer] }} />
            {layer}
          </span>
        ))}
      </div>
    </div>
  );
}

function TopologyEdgePath({
  edge,
  source,
  target,
}: {
  readonly edge: TopologyEdge;
  readonly source: TopologyNode;
  readonly target: TopologyNode;
}): React.JSX.Element {
  const startX = source.x + (target.x >= source.x ? source.w / 2 : -source.w / 2);
  const endX = target.x + (target.x >= source.x ? -target.w / 2 : target.w / 2);
  const midX = startX + (endX - startX) * 0.5;
  const path = `M${startX} ${source.y} C${midX} ${source.y} ${midX} ${target.y} ${endX} ${target.y}`;
  const color = LAYER_COLOR[edge.layer];
  return (
    <g className="topology-edge">
      <path
        d={path}
        markerEnd="url(#topology-arrow)"
        style={{ "--edge-color": color } as React.CSSProperties}
      />
      <text
        className="topology-edge-label"
        style={{ fill: color }}
        x={(source.x + target.x) / 2}
        y={(source.y + target.y) / 2 - 10}
      >
        {edge.verb}
      </text>
    </g>
  );
}

function TopologyNodeView({
  active,
  node,
  onSelect,
  selected,
}: {
  readonly active: boolean;
  readonly node: TopologyNode;
  readonly onSelect: (node: TopologyNode) => void;
  readonly selected: boolean;
}): React.JSX.Element {
  const color = KIND_COLOR[node.kind];
  const clipId = `topology-clip-${node.id.replace(/[^a-zA-Z0-9_-]/g, "-")}`;

  function handleKeyDown(event: KeyboardEvent<SVGGElement>): void {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      onSelect(node);
    }
  }

  return (
    <g
      className={`topology-node${selected ? " is-selected" : ""}${node.hero ? " is-hero" : ""}${active ? "" : " is-faded"}`}
      onClick={() => onSelect(node)}
      onKeyDown={handleKeyDown}
      role="button"
      style={{ "--node-color": color } as React.CSSProperties}
      tabIndex={0}
      transform={`translate(${node.x - node.w / 2} ${node.y - node.h / 2})`}
    >
      <rect className="topology-node-box" height={node.h} rx="12" width={node.w} />
      <rect className="topology-node-accent" height={node.h} rx="2" width="4" />
      <clipPath id={clipId}>
        <rect height={node.h} width={node.w - 18} x="0" y="0" />
      </clipPath>
      <circle
        className="topology-node-dot"
        cx="22"
        cy={node.h / 2 - (node.hero ? 10 : 0)}
        r="5.5"
      />
      <g clipPath={`url(#${clipId})`}>
        <text
          className="topology-node-label"
          x="40"
          y={node.h / 2 - (node.sub ? 4 : -4) - (node.hero ? 10 : 0)}
        >
          {node.label}
        </text>
        <text className="topology-node-sub" x="40" y={node.h / 2 + 14 - (node.hero ? 10 : 0)}>
          {node.sub}
        </text>
      </g>
      <text className="topology-node-provenance" x={node.w - 14} y={node.h - 12}>
        {node.provenance}
      </text>
    </g>
  );
}

export function TopologyInspector({
  graph,
  node,
  onClose,
}: {
  readonly graph: ServiceTopology;
  readonly node: TopologyNode;
  readonly onClose: () => void;
}): React.JSX.Element {
  const inbound = graph.edges.filter((edge) => edge.t === node.id);
  const outbound = graph.edges.filter((edge) => edge.s === node.id);
  const byId = new Map(graph.nodes.map((item) => [item.id, item]));
  return (
    <aside
      aria-label="Topology node inspector"
      className="topology-inspector"
      style={{ "--node-color": KIND_COLOR[node.kind] } as React.CSSProperties}
    >
      <button
        aria-label="Close topology inspector"
        className="topology-inspector-close"
        onClick={onClose}
        type="button"
      >
        ×
      </button>
      <span className="topology-inspector-kind">{node.kind}</span>
      <h3>{node.label}</h3>
      <p>{node.sub}</p>
      <dl>
        <div>
          <dt>Provenance</dt>
          <dd>{node.provenance}</dd>
        </div>
        <div>
          <dt>Inbound</dt>
          <dd>{inbound.length}</dd>
        </div>
        <div>
          <dt>Outbound</dt>
          <dd>{outbound.length}</dd>
        </div>
      </dl>
      {[...inbound, ...outbound].length > 0 ? (
        <div className="topology-inspector-edges">
          {[...inbound, ...outbound].map((edge) => {
            const other = byId.get(edge.s === node.id ? edge.t : edge.s);
            return (
              <div key={`${edge.s}:${edge.t}:${edge.verb}`}>
                <strong>{edge.verb}</strong>
                <span>{other?.label ?? "unknown"}</span>
              </div>
            );
          })}
        </div>
      ) : null}
    </aside>
  );
}
