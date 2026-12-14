// pages/changedSince/ChangedSinceDeltaPanel.tsx
// Delta evidence panel with server pagination, stale-row-clearing error banner,
// and honest truncation disclosure for Tab 1 (#12821).

import { RouterSafeLink } from "./RouterSafeLink";
import type { ChangedSincePageData } from "../../api/changedSince";
import { FreshDot, Panel, TruthChip } from "../../components/atoms";
import { fmt, uiFresh, uiTruth } from "../../console/types";
import {
  ChangedSinceCategoryRows,
  ChangedSinceTruncationBanner,
  generationPair,
  impactLink,
} from "../ChangedSincePresentation";

export interface ChangedSinceDeltaPanelProps {
  readonly busy: boolean;
  readonly error: string;
  readonly offset: number;
  readonly onNextPage: () => void;
  readonly onPrevPage: () => void;
  readonly onRetry: () => void;
  readonly page: ChangedSincePageData | null;
  readonly panelScopeLabel: string;
  readonly repositoryId: string;
}

export function ChangedSinceDeltaPanel({
  busy,
  error,
  offset,
  onNextPage,
  onPrevPage,
  onRetry,
  page,
  panelScopeLabel,
  repositoryId,
}: ChangedSinceDeltaPanelProps): React.JSX.Element {
  const impactHref = page ? impactLink(page) : "";

  return (
    <Panel
      title="Delta evidence"
      sub={panelScopeLabel}
      action={
        page ? (
          <span className="panel-action-stack">
            <TruthChip level={uiTruth(page.truth.level)} />
            <FreshDot state={uiFresh(page.truth.freshness.state)} />
          </span>
        ) : null
      }
    >
      {error ? (
        <div className="changed-since-error-bar" role="alert">
          <span>{error}</span>
          <button className="btn-ghost" onClick={onRetry} type="button">
            Retry
          </button>
        </div>
      ) : null}
      {page?.unavailable ? (
        <div className="changed-since-unavailable">
          <strong>Changed-since data unavailable</strong>
          <span className={page.unavailableReason ? "mono" : undefined}>
            {page.unavailableReason || page.truth.freshness.detail?.trim() || "unavailable"}
          </span>
        </div>
      ) : null}
      {page && !page.unavailable ? (
        <>
          <div className="changed-since-summary">
            <span className="mono">{generationPair(page)}</span>
            <RouterSafeLink className="btn-ghost" to={impactHref} aria-label="Open blast radius">
              Blast radius
            </RouterSafeLink>
          </div>
          <ChangedSinceTruncationBanner page={page} />
          <div className="table-scroll" tabIndex={0}>
            <table className="tbl wide" data-testid="changed-since-delta-table">
              <thead>
                <tr>
                  <th>Category</th>
                  <th>Counts</th>
                  <th>Evidence samples</th>
                </tr>
              </thead>
              <tbody>
                <ChangedSinceCategoryRows
                  categories={page.categories}
                  repositoryId={page.scopeLabel || repositoryId}
                />
              </tbody>
            </table>
          </div>
          {page.hasMore || offset > 0 ? (
            <nav aria-label="Generation delta pagination" className="pager-row">
              <span className="t-mut changed-since-pager-meta">
                Offset {fmt(offset)} · limit {fmt(page.sampleLimit)}
                {page.pagination && page.pagination.totalPages > 0
                  ? ` · page ${fmt(page.pagination.currentPage)} of ${fmt(page.pagination.totalPages)}`
                  : ""}
              </span>
              <button
                className="btn-ghost"
                disabled={offset <= 0 || busy}
                onClick={onPrevPage}
                type="button"
              >
                Previous
              </button>
              <button
                className="btn-ghost"
                disabled={!page.hasMore || page.nextOffset === null || busy}
                onClick={onNextPage}
                type="button"
              >
                Next
              </button>
            </nav>
          ) : null}
        </>
      ) : null}
      {!page && !error ? (
        <p className="empty">
          {busy ? "Loading changed-since evidence..." : "No changed-since data loaded."}
        </p>
      ) : null}
    </Panel>
  );
}
