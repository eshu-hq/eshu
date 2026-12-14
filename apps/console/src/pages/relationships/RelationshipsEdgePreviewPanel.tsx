// pages/relationships/RelationshipsEdgePreviewPanel.tsx
// Inline concrete-edge preview panel paired with the Relationship Catalog tab.
// Supports keyset cursor pagination, stale-row clearing on error, cursor-
// preserving Retry, and direct handoff to the Sampled Edges workbench tab.

import { ToolLegend } from "./RelationshipsShared";
import type { EshuApiClient } from "../../api/client";
import type { RelationshipEdges } from "../../api/relationshipsCatalog";
import { Badge, Panel } from "../../components/atoms";
import type { AsyncResourceState } from "../../hooks/useAsyncResource";

export interface RelationshipsEdgePreviewPanelProps {
  readonly client?: EshuApiClient;
  readonly selectedVerb: string | null;
  readonly sourceTool: string;
  readonly edgesRes: AsyncResourceState<RelationshipEdges>;
  readonly edgePageNumber: number;
  readonly onRetry: () => void;
  readonly onPrevious: () => void;
  readonly onNext: (nextCursor: string) => void;
  readonly onOpenSampledEdges: () => void;
}

export function RelationshipsEdgePreviewPanel({
  client,
  selectedVerb,
  sourceTool,
  edgesRes,
  edgePageNumber,
  onRetry,
  onPrevious,
  onNext,
  onOpenSampledEdges,
}: RelationshipsEdgePreviewPanelProps): React.JSX.Element {
  const edgesData = edgesRes.data;
  const edgesHasMore = edgesData?.hasMore === true && edgesData.nextCursor !== null;

  return (
    <Panel
      title={selectedVerb ? `${selectedVerb} edges` : "Concrete edges"}
      sub={selectedVerb ? "endpoints + evidence" : "Select a verb to list its edges"}
      action={
        selectedVerb ? (
          <button className="btn ghost" onClick={onOpenSampledEdges} type="button">
            Open in Sampled Edges →
          </button>
        ) : undefined
      }
    >
      {selectedVerb === null ? (
        <p className="empty">
          Select a verb to list its concrete relationships with endpoints and evidence.
        </p>
      ) : !client ? (
        <p className="empty">Live Eshu API connection unavailable.</p>
      ) : edgesRes.loading ? (
        <p className="empty" role="status">
          Loading edges…
        </p>
      ) : edgesRes.error ? (
        <div className="rel-wb-error-bar" role="alert">
          <span>{edgesRes.error}</span>
          <button className="btn ghost" onClick={onRetry} type="button">
            Retry
          </button>
        </div>
      ) : edgesData ? (
        edgesData.edges.length === 0 ? (
          <p className="empty">
            {sourceTool
              ? `No edges stamped by "${sourceTool}" for this verb.`
              : "No concrete edges recorded for this verb yet."}
          </p>
        ) : (
          <>
            {edgesData.sourceTool ? (
              <p className="rel-tool-active t-mut">
                Filtered to <Badge tone="teal">{edgesData.sourceTool}</Badge> edges
              </p>
            ) : null}
            <ul className="rel-edge-list">
              {edgesData.edges.map((edge, index) => (
                <li className="rel-edge-row" key={`${edge.sourceId}-${edge.targetId}-${index}`}>
                  <span className="rel-edge-endpoints">
                    <span className="rel-edge-node mono" title={edge.sourceId}>
                      {edge.sourceName}
                    </span>
                    <span className="rel-edge-arrow">→</span>
                    <span className="rel-edge-node mono" title={edge.targetId}>
                      {edge.targetName}
                    </span>
                    {edge.sourceTool ? <Badge tone="teal">{edge.sourceTool}</Badge> : null}
                  </span>
                  {edge.evidence ? (
                    <span className="rel-edge-evidence t-mut">{edge.evidence}</span>
                  ) : null}
                </li>
              ))}
            </ul>
            {edgesData.truncated ? (
              <p className="t-mut rel-edge-trunc">
                Showing page {edgePageNumber} ({edgesData.edges.length} edges, limit{" "}
                {edgesData.limit}); more edges exist past this slice.
              </p>
            ) : null}
            <ToolLegend />
          </>
        )
      ) : (
        <p className="empty">Select a verb to begin.</p>
      )}

      {selectedVerb && client && (edgePageNumber > 1 || edgesHasMore) ? (
        <div className="rel-wb-pager" aria-label="Preview edge pagination">
          <span className="t-mut">
            {`Page ${edgePageNumber}${edgesHasMore ? " (more available)" : ""}`}
          </span>
          <div className="rel-wb-pager-actions">
            <button
              className="btn ghost"
              disabled={edgePageNumber <= 1 || edgesRes.loading}
              onClick={onPrevious}
              type="button"
            >
              Previous
            </button>
            <button
              className="btn ghost"
              disabled={!edgesHasMore || edgesRes.loading}
              onClick={() => {
                if (edgesData?.nextCursor) onNext(edgesData.nextCursor);
              }}
              type="button"
            >
              Next
            </button>
          </div>
        </div>
      ) : null}
    </Panel>
  );
}
