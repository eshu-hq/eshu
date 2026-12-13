import type { GraphEdge, GraphNode } from "../console/types";

export function ImpactSelectedEdges({
  edges,
  nodes,
  onSelectNode,
  selectedID,
}: {
  readonly edges: readonly GraphEdge[];
  readonly nodes: readonly GraphNode[];
  /** Selects an edge endpoint on the graph; offered only for rendered nodes. */
  readonly onSelectNode?: (nodeId: string) => void;
  readonly selectedID: string;
}): React.JSX.Element {
  const nodesByID = new Map(nodes.map((node) => [node.id, node]));
  if (edges.length === 0) return <p className="empty">No edges selected yet.</p>;
  const endpoint = (id: string): React.JSX.Element => {
    const label = nodeLabel(nodesByID, id);
    if (onSelectNode === undefined || id === selectedID || !nodesByID.has(id)) {
      return <span>{label}</span>;
    }
    return (
      <button
        aria-label={`Select ${label} on graph`}
        className="btn-ghost impact-edge-endpoint"
        onClick={() => onSelectNode(id)}
        type="button"
      >
        {label}
      </button>
    );
  };
  return (
    <ul className="impact-edge-list">
      {edges.map((edge, index) => {
        const sourceLabel = nodeLabel(nodesByID, edge.s);
        const targetLabel = nodeLabel(nodesByID, edge.t);
        return (
          <li
            aria-label={`${sourceLabel} ${humanRelationshipVerb(edge.verb)} ${targetLabel}`}
            className="insp-evi-row"
            key={`${edge.s}:${edge.t}:${edge.verb}:${index}`}
          >
            {endpoint(edge.s)}
            <span>{humanRelationshipVerb(edge.verb)}</span>
            {endpoint(edge.t)}
            <span className="t-mut">{edge.s === selectedID ? "outgoing" : "incoming"}</span>
            <span className="mono t-mut">
              {edge.s} → {edge.t}
            </span>
          </li>
        );
      })}
    </ul>
  );
}

function nodeLabel(nodesByID: ReadonlyMap<string, GraphNode>, id: string): string {
  return nodesByID.get(id)?.label ?? id;
}

function humanRelationshipVerb(verb: string): string {
  return verb.toLowerCase().replace(/_/g, " ");
}
