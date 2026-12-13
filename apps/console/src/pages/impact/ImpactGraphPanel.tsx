// pages/impact/ImpactGraphPanel.tsx
// Impact graph panel (#12722): a segmented graph-mode switcher when the review
// can render two or more graphs, provenance for the active mode, and the
// canvas. Deployment chain is offered only when availableImpactGraphs clears
// the trace's identity check, so the switcher never presents an unverified
// deployment graph.
import type { ImpactGraphWorkbench } from "./useImpactGraphWorkbench";
import type { ImpactReview } from "../../api/impactReviewTypes";
import { Panel } from "../../components/atoms";
import { GraphCanvas } from "../../components/GraphCanvas";
import { ImpactGraphProvenance } from "../ImpactDeploymentSummary";

export function ImpactGraphPanel({
  busy,
  review,
  workbench,
}: {
  readonly busy: boolean;
  readonly review: ImpactReview | null;
  readonly workbench: ImpactGraphWorkbench;
}): React.JSX.Element {
  const { options, presentation } = workbench;
  return (
    <div id="impact-graph-panel">
      <Panel
        className="flush impact-graph-panel"
        sub={
          review
            ? `${review.input.targetKind.replace(/_/g, " ")} · ${review.input.target}`
            : "No impact graph loaded"
        }
        title={presentation?.title ?? "Impact graph"}
      >
        {options.length > 1 ? (
          <div aria-label="Graph mode" className="seg impact-graph-modes" role="group">
            {options.map((option) => (
              <button
                aria-pressed={option.mode === workbench.activeMode}
                className={option.mode === workbench.activeMode ? "active" : ""}
                key={option.mode}
                onClick={() => workbench.selectMode(option.mode)}
                type="button"
              >
                {option.label}
              </button>
            ))}
          </div>
        ) : null}
        {presentation !== null ? <ImpactGraphProvenance presentation={presentation} /> : null}
        {busy ? (
          <div className="conn-state compact" role="status">
            <div aria-hidden className="conn-spinner" />
            <p>Loading impact review...</p>
          </div>
        ) : (
          <GraphCanvas
            graph={workbench.graph}
            height={590}
            layout="layered"
            onSelect={workbench.selectNode}
            selectedId={workbench.selectedNode?.id}
          />
        )}
      </Panel>
    </div>
  );
}
