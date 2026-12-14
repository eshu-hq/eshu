// pages/replatforming/ReplatformingSectionChrome.tsx
// Shared presentation for the /replatforming workbench tabs (#12820): truth
// summary, gate/loading/error+Retry states, Previous/Next pagination over Go's
// offset contract, and the honest truncation disclosure every tab carries.

import type { ReactNode } from "react";

import { previousReplatformingOffset } from "./replatformingTabState";
import type { ReplatformingSectionState } from "./useReplatformingSection";
import type { EshuTruth } from "../../api/envelope";
import type { ReplatformingRollupBucket, ReplatformingSectionPage } from "../../api/replatforming";
import { FreshDot, TruthChip } from "../../components/atoms";
import { fmt, uiFresh, uiTruth } from "../../console/types";
import { classToken, formatLabel } from "../replatformingPageModel";

/** Go's offset paging fields, shared by every replatforming route response. */
export interface ReplatformingPageWindow {
  readonly limit: number;
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly returned: number;
  readonly totalFindingsCount: number;
  readonly truncated: boolean;
}

export function TruthSummary({ truth }: { readonly truth: EshuTruth | null }): React.JSX.Element {
  if (truth === null) return <span className="t-mut">truth envelope unavailable</span>;
  return (
    <span className="replatforming-truth">
      <span className="mono">{truth.capability}</span>
      <TruthChip level={uiTruth(truth.level)} />
      <FreshDot state={uiFresh(truth.freshness.state)} />
    </span>
  );
}

export function ReplatformingSectionBody<TData>({
  children,
  loadingLabel,
  section,
}: {
  readonly children: (page: ReplatformingSectionPage<TData>) => ReactNode;
  readonly loadingLabel: string;
  readonly section: ReplatformingSectionState<TData>;
}): React.JSX.Element {
  if (!section.canLoad) {
    return <p className="empty">Not queried: no Eshu API client is configured.</p>;
  }
  if (!section.anchored) {
    return <p className="empty">Choose a bounded scope to query this section.</p>;
  }
  return (
    <>
      {section.error !== null ? (
        <div className="replatforming-error-bar" role="alert">
          <span className="src-err">{section.error}</span>
          <button className="btn-ghost" onClick={section.retry} type="button">
            Retry
          </button>
        </div>
      ) : null}
      {section.loading && section.page === null ? (
        <div className="conn-state compact" role="status">
          <div aria-hidden className="conn-spinner" />
          <p>{loadingLabel}</p>
        </div>
      ) : null}
      {section.page !== null ? children(section.page) : null}
    </>
  );
}

export function ReplatformingPager({
  busy,
  onPageOffset,
  window,
}: {
  readonly busy: boolean;
  readonly onPageOffset: (offset: number) => void;
  readonly window: ReplatformingPageWindow;
}): React.JSX.Element {
  const { limit, nextOffset, offset, returned, totalFindingsCount, truncated } = window;
  const remaining = Math.max(0, totalFindingsCount - offset - returned);
  return (
    <div className="replatforming-pager">
      <p className="replatforming-page-note" data-testid="replatforming-page-window">
        {returned > 0
          ? `Findings ${fmt(offset + 1)}–${fmt(offset + returned)} of ${fmt(totalFindingsCount)}`
          : `No findings on this page (offset ${fmt(offset)} of ${fmt(totalFindingsCount)})`}
        {` · page size ${fmt(limit)}.`}
        {truncated ? (
          <strong className="replatforming-truncated">
            {` Truncated: ${fmt(remaining)} more findings beyond this page.`}
          </strong>
        ) : null}
      </p>
      <nav aria-label="Replatforming result pages" className="replatforming-pagination">
        <button
          className="btn-ghost"
          disabled={busy || offset <= 0}
          onClick={() => onPageOffset(previousReplatformingOffset(offset, limit))}
          type="button"
        >
          Previous page
        </button>
        <button
          className="btn-ghost"
          disabled={busy || nextOffset === null}
          onClick={() => {
            if (nextOffset !== null) onPageOffset(nextOffset);
          }}
          type="button"
        >
          Next page
        </button>
      </nav>
    </div>
  );
}

export function Readiness({
  label,
  value,
}: {
  readonly label: string;
  readonly value: number;
}): React.JSX.Element {
  return (
    <div>
      <strong>{fmt(value)}</strong>
      <span>{label}</span>
    </div>
  );
}

export function BucketGroup({
  buckets,
  title,
}: {
  readonly buckets: readonly ReplatformingRollupBucket[];
  readonly title: string;
}): React.JSX.Element {
  return (
    <div className="replatforming-buckets">
      <strong>{title}</strong>
      {buckets.map((bucket) => (
        <span key={`${title}:${bucket.key}`}>
          {formatLabel(bucket.key)} <b>{fmt(bucket.total)}</b>
        </span>
      ))}
      {buckets.length === 0 ? <span>no buckets</span> : null}
    </div>
  );
}

export function StatusPill({ value }: { readonly value: string }): React.JSX.Element {
  return (
    <span className={`replatforming-state replatforming-state-${classToken(value)}`}>
      {formatLabel(value)}
    </span>
  );
}

export function CellStack({
  sub,
  title,
}: {
  readonly sub: string;
  readonly title: string;
}): React.JSX.Element {
  return (
    <span className="cell-stack">
      <span className="t-name">{title}</span>
      {sub ? <small className="mono">{sub}</small> : null}
    </span>
  );
}

/** The zero-finding note: an anchored, loaded scope that Go says is empty. */
export function ZeroFindingsNote({ total }: { readonly total: number }): React.JSX.Element | null {
  if (total !== 0) return null;
  return (
    <p className="inline-state">
      The selected active collector scope is authoritative and currently has zero replatforming
      findings.
    </p>
  );
}
