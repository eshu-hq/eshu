// pages/images/ImagesShared.tsx
// Shared truth bar, token list, pager bar, and row inspector frame for the
// 3-tab Container Images & Identities Workbench (#12771).

import { formatImageLabel } from "./imagesTabState";
import type { EshuTruth } from "../../api/envelope";
import { Badge, FreshDot, TruthChip } from "../../components/atoms";
import { fmt, uiFresh, uiTruth } from "../../console/types";

export function ImagesTruthBar({ truth }: { readonly truth: EshuTruth | null }): React.JSX.Element {
  if (truth === null) return <span className="t-mut">truth envelope unavailable</span>;
  return (
    <span className="images-truth">
      <span className="mono">{truth.capability}</span>
      {truth.basis ? <Badge tone="neutral">{formatImageLabel(truth.basis)}</Badge> : null}
      <TruthChip level={uiTruth(truth.level)} />
      <FreshDot state={uiFresh(truth.freshness.state)} />
    </span>
  );
}

export function ImagesTokenList({
  raw = false,
  values,
}: {
  readonly raw?: boolean;
  readonly values: readonly string[];
}): React.JSX.Element {
  if (values.length === 0) return <span className="t-mut">none</span>;
  return (
    <span className="images-token-list">
      {values.slice(0, 6).map((value) => (
        <span className="mono" key={value}>
          {raw ? value : formatImageLabel(value)}
        </span>
      ))}
      {values.length > 6 ? <span className="mono">+{fmt(values.length - 6)}</span> : null}
    </span>
  );
}

export function ImagesPagerBar({
  ariaLabel,
  canNext,
  canPrev,
  error,
  loading,
  onNext,
  onPrev,
  onRetry,
  summary,
}: {
  readonly ariaLabel: string;
  readonly canNext: boolean;
  readonly canPrev: boolean;
  readonly error: string | null;
  readonly loading: boolean;
  readonly onNext: () => void;
  readonly onPrev: () => void;
  readonly onRetry: () => void;
  readonly summary: string;
}): React.JSX.Element {
  return (
    <nav aria-label={ariaLabel} className="images-pager">
      <span className="t-mut">{summary}</span>
      <div className="images-pager-buttons">
        <button className="btn-ghost" disabled={!canPrev} onClick={onPrev} type="button">
          Previous
        </button>
        {error ? (
          <button className="btn-ghost" disabled={loading} onClick={onRetry} type="button">
            Retry page
          </button>
        ) : null}
        <button
          className={canNext ? "btn-ghost active" : "btn-ghost"}
          disabled={!canNext}
          onClick={onNext}
          type="button"
        >
          Next
        </button>
      </div>
    </nav>
  );
}

export function ImagesInspectorShell({
  actions,
  children,
  kicker,
  onClose,
  testId,
  title,
}: {
  readonly actions?: React.ReactNode;
  readonly children: React.ReactNode;
  readonly kicker: string;
  readonly onClose: () => void;
  readonly testId: string;
  readonly title: string;
}): React.JSX.Element {
  return (
    <aside className="images-inspector" data-testid={testId}>
      <div className="images-inspector-head">
        <div className="images-inspector-title">
          <p className="images-kicker">{kicker}</p>
          <h4 className="mono">{title}</h4>
        </div>
        <div className="images-inspector-actions">
          {actions}
          <button className="btn-ghost" onClick={onClose} type="button">
            Close
          </button>
        </div>
      </div>
      <dl className="images-inspector-fields">{children}</dl>
    </aside>
  );
}
