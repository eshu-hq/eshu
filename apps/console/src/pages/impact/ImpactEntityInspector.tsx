// pages/impact/ImpactEntityInspector.tsx
// Selected-entity inspector for the /impact workbench (#12722). Pivot links are
// built from impactEntityLinks, which offers a link only when the canonical id
// or evidence-backed kind it needs exists. Each link's accessible name carries
// the entity so it stays distinct from the deployment-pivot links that share
// its visible text.
import { Link } from "react-router";

import { impactEntityLinks, type ImpactEntityFacts } from "./impactEntityPivots";
import { Panel, TruthChip } from "../../components/atoms";
import type { GraphEdge, GraphNode } from "../../console/types";
import { ImpactSelectedEdges } from "../ImpactSelectedEdges";

export function ImpactEntityInspector({
  edges,
  facts,
  nodes,
  onSelectNode,
  search,
  selectedNode,
}: {
  readonly edges: readonly GraphEdge[];
  readonly facts: ReadonlyMap<string, ImpactEntityFacts>;
  readonly nodes: readonly GraphNode[];
  readonly onSelectNode: (entityId: string) => void;
  readonly search: URLSearchParams;
  readonly selectedNode: GraphNode | undefined;
}): React.JSX.Element {
  if (selectedNode === undefined) {
    return (
      <Panel title="Selected entity">
        <p className="empty">No selected entity.</p>
      </Panel>
    );
  }
  const links = impactEntityLinks(selectedNode, facts.get(selectedNode.id), search);
  const selectedEdges = edges.filter(
    (edge) => edge.s === selectedNode.id || edge.t === selectedNode.id,
  );
  return (
    <Panel title="Selected entity">
      <div className="impact-inspector">
        <div className="insp-head">
          <span className="cglyph">{selectedNode.kind.slice(0, 2).toUpperCase()}</span>
          <div>
            <div className="insp-kind">{selectedNode.kind}</div>
            <div className="insp-title">{selectedNode.label}</div>
          </div>
        </div>
        <p className="mono t-mut">{selectedNode.id}</p>
        {selectedNode.sub ? <p className="mono t-mut">{selectedNode.sub}</p> : null}
        {selectedNode.truth ? <TruthChip level={selectedNode.truth} /> : null}
        <nav aria-label="Selected entity pivots" className="impact-pivots">
          <Link aria-label={`Open in Graph Explorer: ${selectedNode.label}`} to={links.explorer}>
            Open in Graph Explorer
          </Link>
          {links.investigate ? (
            <Link aria-label={`Investigate impact of ${selectedNode.label}`} to={links.investigate}>
              Investigate impact
            </Link>
          ) : null}
          {links.repositorySource ? (
            <Link
              aria-label={`Repository source for ${selectedNode.label}`}
              to={links.repositorySource}
            >
              Repository source
            </Link>
          ) : null}
          {links.serviceStory ? (
            <Link aria-label={`Service story for ${selectedNode.label}`} to={links.serviceStory}>
              Service story
            </Link>
          ) : null}
        </nav>
        <div className="section-label">Impact edges</div>
        <ImpactSelectedEdges
          edges={selectedEdges}
          nodes={nodes}
          onSelectNode={onSelectNode}
          selectedID={selectedNode.id}
        />
      </div>
    </Panel>
  );
}
