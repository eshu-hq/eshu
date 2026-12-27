// pages/impact/ImpactSectionPanel.tsx
// Shared evidence-section chrome for the /impact tabs: route status, the truth
// envelope summary (`.impact-truth`, the live route-workflow probe target), and
// actionable entity rows.
import { Link } from "react-router";

import type { EshuTruth } from "../../api/envelope";
import type { ImpactSection } from "../../api/impactReviewTypes";
import { FreshDot, Panel, TruthChip } from "../../components/atoms";
import { uiFresh, uiTruth } from "../../console/types";

export function ImpactSectionPanel<TData>({
  children,
  section,
  title,
}: {
  readonly children: React.ReactNode;
  readonly section: ImpactSection<TData> | null;
  readonly title: string;
}): React.JSX.Element {
  return (
    <Panel title={title}>
      <div className="impact-section-head">
        <span className={`impact-status impact-status-${section?.status ?? "idle"}`}>
          {section?.status ?? "idle"}
        </span>
        {section?.status === "ready" ? <TruthSummary truth={section.truth} /> : null}
      </div>
      {section === null ? <p className="empty">No route evidence loaded.</p> : null}
      {section?.status === "skipped" ? <p className="inline-state">{section.reason}</p> : null}
      {section?.status === "unavailable" ? <p className="src-err">{section.error}</p> : null}
      {section?.status === "ready" ? (
        <>
          <p className="mono impact-source">{section.source}</p>
          {children}
        </>
      ) : null}
    </Panel>
  );
}

export function TruthSummary({ truth }: { readonly truth: EshuTruth | null }): React.JSX.Element {
  if (truth === null) {
    return <span className="t-mut">truth envelope unavailable</span>;
  }
  return (
    <span className="impact-truth">
      <span className="mono">{truth.capability}</span>
      <TruthChip level={uiTruth(truth.level)} />
      <FreshDot state={uiFresh(truth.freshness.state)} />
    </span>
  );
}

export interface ImpactEntityRow {
  readonly detail?: string;
  /** Graph node id to inspect, when the entity is on a switchable graph. */
  readonly inspectId?: string;
  /** /impact deep link that re-targets the review at this entity. */
  readonly investigateHref?: string;
  readonly name: string;
  readonly sourceHref?: string;
}

export function ImpactEntityList({
  canInspectEntity,
  empty,
  onInspectEntity,
  rows,
}: {
  readonly canInspectEntity?: (entityId: string) => boolean;
  readonly empty: string;
  readonly onInspectEntity?: (entityId: string) => void;
  readonly rows: readonly ImpactEntityRow[];
}): React.JSX.Element {
  if (rows.length === 0) {
    return <p className="empty">{empty}</p>;
  }
  return (
    <div className="impact-entity-list">
      {rows.map((row, index) => {
        const inspectId =
          row.inspectId !== undefined &&
          onInspectEntity !== undefined &&
          (canInspectEntity?.(row.inspectId) ?? false)
            ? row.inspectId
            : undefined;
        return (
          <article key={`${row.name}:${row.detail ?? ""}:${index}`}>
            <strong>{row.name}</strong>
            {row.detail ? <span>{row.detail}</span> : null}
            {inspectId !== undefined || row.investigateHref || row.sourceHref ? (
              <span className="impact-row-actions">
                {inspectId !== undefined ? (
                  <button
                    aria-label={`Inspect graph for ${row.name}`}
                    className="btn-ghost"
                    onClick={() => onInspectEntity?.(inspectId)}
                    type="button"
                  >
                    Inspect graph
                  </button>
                ) : null}
                {row.investigateHref ? (
                  <Link aria-label={`Investigate impact of ${row.name}`} to={row.investigateHref}>
                    Investigate impact
                  </Link>
                ) : null}
                {row.sourceHref ? (
                  <Link aria-label={`Repository source for ${row.name}`} to={row.sourceHref}>
                    Repository source
                  </Link>
                ) : null}
              </span>
            ) : null}
          </article>
        );
      })}
    </div>
  );
}
