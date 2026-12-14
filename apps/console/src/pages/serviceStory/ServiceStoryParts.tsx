// pages/serviceStory/ServiceStoryParts.tsx
// Presentation helpers shared by the /service-story workbench tabs (#12802).

import type { AnswerNextCall } from "../../api/answerPacket";
import type { VisualizationNode, VisualizationPacket } from "../../api/answerVisualization";
import type { EshuTruth } from "../../api/envelope";
import { Badge, FreshDot, TruthChip } from "../../components/atoms";
import { uiFresh, uiTruth } from "../../console/types";

export function TruthLine({ truth }: { readonly truth: EshuTruth | null }): React.JSX.Element {
  return (
    <div className="seg-truth">
      {truth === null ? (
        <Badge tone="warn">truth unavailable</Badge>
      ) : (
        <>
          {truth.capability ? <span className="mono">{truth.capability}</span> : null}
          <TruthChip level={uiTruth(truth.level)} />
          <FreshDot state={uiFresh(truth.freshness.state)} />
        </>
      )}
    </div>
  );
}

export function TruncationNotice({
  packet,
}: {
  readonly packet: VisualizationPacket;
}): React.JSX.Element | null {
  if (!packet.supported || !packet.truncation.truncated) {
    return null;
  }
  const { droppedEdgeCount, droppedNodeCount } = packet.truncation;
  return (
    <div className="seg-trunc" role="status">
      {droppedNodeCount === 0 && droppedEdgeCount === 0
        ? "Source story was already truncated; this visualization is a bounded subset."
        : `Subgraph truncated to stay within bounds — ${droppedNodeCount} nodes and ${droppedEdgeCount} edges dropped.`}
    </div>
  );
}

export function NextCalls({
  calls,
}: {
  readonly calls: readonly AnswerNextCall[];
}): React.JSX.Element | null {
  if (calls.length === 0) {
    return null;
  }
  return (
    <section className="seg-next" aria-label="Recommended next calls">
      <h3>Recommended next calls</h3>
      <ul>
        {calls.map((call, index) => (
          <li key={`${call.tool}-${call.route ?? ""}-${index}`}>
            <span className="mono">{call.tool || call.route}</span>
            {call.reason.length > 0 ? <span className="seg-next-reason">{call.reason}</span> : null}
          </li>
        ))}
      </ul>
    </section>
  );
}

export function StateList({
  title,
  values,
}: {
  readonly title: string;
  readonly values: readonly string[];
}): React.JSX.Element | null {
  const unique = [
    ...new Set(values.map((value) => value.trim()).filter((value) => value.length > 0)),
  ];
  if (unique.length === 0) {
    return null;
  }
  return (
    <section className="seg-statelist">
      <h3>{title}</h3>
      <ul>
        {unique.map((value) => (
          <li key={value}>{value}</li>
        ))}
      </ul>
    </section>
  );
}

// limitsLine reports how much of the bounded subgraph is shown. It only asserts
// an "up to N" cap when the server actually returned one, so the UI never claims
// a false bound (e.g. "of up to 0 nodes") when the limits block is omitted.
export function limitsLine(
  limits: VisualizationPacket["limits"],
  nodesShown: number,
  edgesShown: number,
): string {
  const nodeCount = limits.nodeCount || nodesShown;
  const edgeCount = limits.edgeCount || edgesShown;
  const nodeCap = limits.maxNodes > 0 ? `of up to ${limits.maxNodes} ` : "";
  const edgeCap = limits.maxEdges > 0 ? `of up to ${limits.maxEdges} ` : "";
  return `Showing ${nodeCount} ${nodeCap}nodes and ${edgeCount} ${edgeCap}edges.`;
}

export function uniqueNodeTypes(nodes: readonly VisualizationNode[]): readonly string[] {
  return [...new Set(nodes.map((node) => node.type).filter((type) => type.length > 0))].sort();
}

export function NodeTypeLegend({
  types,
}: {
  readonly types: readonly string[];
}): React.JSX.Element | null {
  if (types.length === 0) {
    return null;
  }
  return (
    <div className="seg-legend" aria-label="Node types present">
      <span className="seg-legend-label">Node types:</span>
      {types.map((type) => (
        <span key={type} className={`seg-kind seg-kind-${type}`}>
          {type}
        </span>
      ))}
    </div>
  );
}

export function LoadingState({ message }: { readonly message: string }): React.JSX.Element {
  return (
    <div className="conn-state compact" role="status">
      <div aria-hidden className="conn-spinner" />
      <p>{message}</p>
    </div>
  );
}

export function ErrorBar({
  children,
  onRetry,
}: {
  readonly children: React.ReactNode;
  readonly onRetry: () => void;
}): React.JSX.Element {
  return (
    <div className="seg-state seg-error" role="alert">
      <div className="seg-error-line">
        <strong>{children}</strong>
        <button className="btn-ghost" onClick={onRetry} type="button">
          Retry
        </button>
      </div>
    </div>
  );
}
