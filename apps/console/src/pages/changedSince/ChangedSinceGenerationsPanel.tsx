// pages/changedSince/ChangedSinceGenerationsPanel.tsx
// Bounded generation lifecycle picker panel with status filter, bounded page
// size selector, server pagination, and baseline selection for Tab 1 (#12821).

import {
  GENERATION_LIFECYCLE_PAGE_SIZE_OPTIONS,
  GENERATION_LIFECYCLE_STATUS_OPTIONS,
} from "./changedSinceTabState";
import type { GenerationLifecyclePage } from "../../api/changedSince";
import { Badge, Panel } from "../../components/atoms";
import { fmt } from "../../console/types";
import { GenerationLifecycleRows } from "../ChangedSincePresentation";

export interface ChangedSinceGenerationsPanelProps {
  readonly busy: boolean;
  readonly canLoad: boolean;
  readonly error: string;
  readonly generations: GenerationLifecyclePage | null;
  readonly limit: number;
  readonly offset: number;
  readonly onChangeLimit: (limit: number) => void;
  readonly onChangeStatus: (status: string) => void;
  readonly onNextPage: () => void;
  readonly onPrevPage: () => void;
  readonly onRetry: () => void;
  readonly onSelectBaseline: (generationId: string) => void;
  readonly selectedBaselineId: string;
  readonly status: string;
}

export function ChangedSinceGenerationsPanel({
  busy,
  canLoad,
  error,
  generations,
  limit,
  offset,
  onChangeLimit,
  onChangeStatus,
  onNextPage,
  onPrevPage,
  onRetry,
  onSelectBaseline,
  selectedBaselineId,
  status,
}: ChangedSinceGenerationsPanelProps): React.JSX.Element {
  return (
    <Panel
      title="Generation lifecycle"
      sub="Bounded repository freshness baselines"
      action={generations?.truncated ? <Badge tone="warn">more pages available</Badge> : undefined}
    >
      {canLoad ? (
        <div className="changed-since-picker-bar">
          <label>
            <span>Status</span>
            <select
              aria-label="Generation status"
              className="popover-input"
              value={status}
              onChange={(event) => onChangeStatus(event.target.value)}
            >
              {GENERATION_LIFECYCLE_STATUS_OPTIONS.map((option) => (
                <option key={option.value || "all"} value={option.value}>
                  {option.label}
                </option>
              ))}
            </select>
          </label>
          <label>
            <span>Page size</span>
            <select
              aria-label="Generation page size"
              className="popover-input"
              value={String(limit)}
              onChange={(event) => onChangeLimit(Number.parseInt(event.target.value, 10))}
            >
              {GENERATION_LIFECYCLE_PAGE_SIZE_OPTIONS.map((size) => (
                <option key={size} value={String(size)}>
                  {size} rows
                </option>
              ))}
            </select>
          </label>
        </div>
      ) : null}

      {error ? (
        <div className="changed-since-error-bar" role="alert">
          <span>Repository generation history could not be loaded.</span>
          <button className="btn-ghost" onClick={onRetry} type="button">
            Retry
          </button>
        </div>
      ) : null}

      {generations ? (
        <>
          <div
            aria-label="Generation lifecycle table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table
              className="tbl changed-since-gen-table"
              data-testid="changed-since-generations-table"
            >
              <thead>
                <tr>
                  <th>Generation</th>
                  <th>Status</th>
                  <th>Observed</th>
                  <th>Queue</th>
                  <th>Baseline</th>
                </tr>
              </thead>
              <tbody>
                <GenerationLifecycleRows
                  generations={generations}
                  onSelectBaseline={onSelectBaseline}
                  selectedBaselineId={selectedBaselineId}
                />
              </tbody>
            </table>
          </div>
          {generations.hasMore || offset > 0 ? (
            <nav aria-label="Generation lifecycle pagination" className="pager-row">
              <span className="t-mut changed-since-pager-meta">
                Offset {fmt(offset)} · showing {fmt(generations.generations.length)} (limit{" "}
                {fmt(generations.limit || limit)})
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
                disabled={!generations.hasMore || generations.nextOffset === null || busy}
                onClick={onNextPage}
                type="button"
              >
                Next
              </button>
            </nav>
          ) : null}
        </>
      ) : !error ? (
        <p className="empty">
          {busy
            ? "Loading repository generation history..."
            : "Repository lifecycle context loads after a repository or scope is selected."}
        </p>
      ) : null}
    </Panel>
  );
}
