// pages/topology/TopologySharedParts.tsx
// Shared truth, truncation, loading, error, and pagination primitives for the
// /topology workbench tabs (#12819).

import { TOPOLOGY_PAGE_SIZES, type PageWindow } from "./topologyTabState";
import type { EshuTruth } from "../../api/envelope";
import {
  SERVICE_CONTEXT_SECTIONS,
  type ServiceContextSectionId,
} from "../../api/serviceContextWorkbench";
import type { TopologyTruncationSummary } from "../../api/topologyWorkbench";
import { Badge, FreshDot, TruthChip } from "../../components/atoms";
import { uiFresh, uiTruth } from "../../console/types";

export type SetSearchParams = (
  next: URLSearchParams,
  options?: { readonly replace?: boolean },
) => void;

function sectionLabel(id: ServiceContextSectionId): string {
  return SERVICE_CONTEXT_SECTIONS.find((entry) => entry.id === id)?.label ?? id;
}

export function formatTruncationMessages(truncation: TopologyTruncationSummary): readonly string[] {
  const notes: string[] = [];
  const exactListCap = truncation.listCapSections.filter(
    (id) => !truncation.upstreamBoundSections.includes(id),
  );
  const boundedListCap = truncation.listCapSections.filter((id) =>
    truncation.upstreamBoundSections.includes(id),
  );
  if (exactListCap.length > 0) {
    notes.push(
      `Server cap (${truncation.serverRowCap} rows per list) cut ${exactListCap.map(sectionLabel).join(", ")}; counts are exact pre-cut totals.`,
    );
  }
  if (boundedListCap.length > 0) {
    notes.push(
      `Server cap (${truncation.serverRowCap} rows per list) cut ${boundedListCap.map(sectionLabel).join(", ")}; counts remain lower bounds because an upstream read bound also fired.`,
    );
  }
  if (truncation.upstreamBoundReasons.length > 0) {
    const limitNote =
      truncation.downstreamReadLimit === null
        ? ""
        : ` (downstream_read_limit=${truncation.downstreamReadLimit})`;
    const affected =
      truncation.upstreamBoundSections.length > 0
        ? `${truncation.upstreamBoundSections.map(sectionLabel).join(", ")} rows and counts`
        : "affected rows and counts";
    notes.push(
      `Upstream read bound reached${limitNote}: ${affected} are lower bounds, not complete totals.`,
    );
  }
  if (notes.length === 0 && truncation.truncated) {
    notes.push("Server reported this service view as truncated without naming a specific list.");
  }
  return notes;
}

export function TopologyTruthBar({
  truth,
  truncation,
}: {
  readonly truth: EshuTruth | null;
  readonly truncation?: TopologyTruncationSummary;
}): React.JSX.Element {
  return (
    <div className="topology-wb-truth">
      {truth === null ? (
        <Badge tone="warn">truth unavailable</Badge>
      ) : (
        <>
          {truth.capability ? <span className="mono">{truth.capability}</span> : null}
          <TruthChip level={uiTruth(truth.level)} />
          <FreshDot state={uiFresh(truth.freshness.state)} />
        </>
      )}
      {truncation?.truncated ? (
        <Badge tone="warn">
          {truncation.upstreamBoundReasons.length > 0
            ? "upstream read bound"
            : `server cap (${truncation.serverRowCap})`}
        </Badge>
      ) : null}
    </div>
  );
}

export function TopologyTruncationBanner({
  partialReasons,
  sourcePartialNotice,
  testId,
  truncation,
}: {
  readonly partialReasons: readonly string[];
  readonly sourcePartialNotice?: string | null;
  readonly testId?: string;
  readonly truncation: TopologyTruncationSummary;
}): React.JSX.Element | null {
  const messages = formatTruncationMessages(truncation);
  if (messages.length === 0 && !sourcePartialNotice) {
    return null;
  }
  return (
    <div className="topology-wb-trunc" data-testid={testId} role="status">
      {sourcePartialNotice ? <span>{sourcePartialNotice} </span> : null}
      {messages.join(" ")}
      {partialReasons.length > 0 ? ` Reasons: ${partialReasons.join(", ")}.` : ""}
    </div>
  );
}

export function TopologyLoadingState({ message }: { readonly message: string }): React.JSX.Element {
  return (
    <div className="conn-state compact" role="status">
      <div aria-hidden className="conn-spinner" />
      <p>{message}</p>
    </div>
  );
}

export function TopologyErrorBar({
  children,
  onRetry,
}: {
  readonly children: React.ReactNode;
  readonly onRetry: () => void;
}): React.JSX.Element {
  return (
    <div className="topology-wb-error" role="alert">
      <strong>{children}</strong>
      <button className="btn-ghost" onClick={onRetry} type="button">
        Retry
      </button>
    </div>
  );
}

export function TopologyPager({
  busy = false,
  label,
  onOffset,
  onPageSize,
  pageSize,
  window: win,
}: {
  readonly busy?: boolean;
  readonly label: string;
  readonly onOffset: (offset: number) => void;
  readonly onPageSize: (size: number) => void;
  readonly pageSize: number;
  readonly window: PageWindow;
}): React.JSX.Element | null {
  if (win.total === 0) {
    return null;
  }
  return (
    <div aria-label={`${label} pagination`} className="topology-wb-pager">
      <span className="t-mut">
        Showing {win.start + 1}–{win.end} of {win.total}
      </span>
      <div className="topology-wb-pager-controls">
        <label className="topology-wb-inline-field">
          <span>Page size</span>
          <select
            aria-label={`${label} page size`}
            onChange={(e) => onPageSize(Number.parseInt(e.target.value, 10))}
            value={pageSize}
          >
            {TOPOLOGY_PAGE_SIZES.map((size) => (
              <option key={size} value={size}>
                {size}
              </option>
            ))}
          </select>
        </label>
        <button
          className="btn-ghost"
          disabled={!win.hasPrevious || busy}
          onClick={() => onOffset(win.previousOffset)}
          type="button"
        >
          Previous
        </button>
        <button
          className="btn-ghost"
          disabled={!win.hasNext || busy}
          onClick={() => onOffset(win.nextOffset)}
          type="button"
        >
          Next
        </button>
      </div>
    </div>
  );
}

export function TopologyLimitations({
  values,
}: {
  readonly values: readonly string[];
}): React.JSX.Element | null {
  const uniqueValues = [...new Set(values.map((v) => v.trim()).filter(Boolean))];
  if (uniqueValues.length === 0) return null;
  return (
    <section aria-label="Limitations" className="topology-wb-limitations">
      <h3>Limitations</h3>
      <ul>
        {uniqueValues.map((item) => (
          <li key={item}>{item}</li>
        ))}
      </ul>
    </section>
  );
}
