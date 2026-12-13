// pages/secretsIam/SecretsIamShared.tsx
// Shared truth bar, token badges, keyset pagination bar, and inspector frame
// across all 5 Secrets & IAM Posture Workbench tabs.

import { formatSecretsLabel } from "./secretsIamTabState";
import type { EshuTruth } from "../../api/envelope";
import { Badge, FreshDot, TruthChip } from "../../components/atoms";
import { fmt, uiFresh, uiTruth } from "../../console/types";

export function SecretsIamTruthBar({
  truth,
}: {
  readonly truth: EshuTruth | null;
}): React.JSX.Element {
  if (truth === null) return <span className="t-mut">truth envelope unavailable</span>;
  return (
    <span className="secrets-iam-truth">
      <span className="mono">{truth.capability}</span>
      {truth.basis ? <Badge tone="neutral">{formatSecretsLabel(truth.basis)}</Badge> : null}
      <TruthChip level={uiTruth(truth.level)} />
      <FreshDot state={uiFresh(truth.freshness.state)} />
    </span>
  );
}

export function SecretsIamTokenList({
  raw = false,
  values,
}: {
  readonly raw?: boolean;
  readonly values: readonly string[];
}): React.JSX.Element {
  if (values.length === 0) return <span className="t-mut">none</span>;
  return (
    <span className="secrets-iam-token-list">
      {values.slice(0, 4).map((value) => (
        <span className="mono" key={value}>
          {raw ? value : formatSecretsLabel(value)}
        </span>
      ))}
      {values.length > 4 ? <span className="mono">+{fmt(values.length - 4)}</span> : null}
    </span>
  );
}

export function SecretsIamKeysetPager({
  ariaLabel,
  canNext,
  canPrev,
  error,
  loading,
  onNext,
  onPrev,
  onRetry,
  pageNumber,
  rowCount,
  truncated,
}: {
  readonly ariaLabel: string;
  readonly canNext: boolean;
  readonly canPrev: boolean;
  readonly error: string | null;
  readonly loading: boolean;
  readonly onNext: () => void;
  readonly onPrev: () => void;
  readonly onRetry: () => void;
  readonly pageNumber: number;
  readonly rowCount: number | null;
  readonly truncated: boolean;
}): React.JSX.Element {
  return (
    <nav aria-label={ariaLabel} className="secrets-iam-pager">
      <span className="t-mut">
        {rowCount !== null
          ? `Page ${pageNumber} · ${fmt(rowCount)} rows${truncated ? " · more available" : ""}`
          : `Page ${pageNumber}`}
      </span>
      <div className="secrets-iam-pager-buttons">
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

export function SecretsIamInspectorShell({
  kicker,
  onClose,
  testId,
  title,
  actions,
  children,
}: {
  readonly actions?: React.ReactNode;
  readonly children: React.ReactNode;
  readonly kicker: string;
  readonly onClose: () => void;
  readonly testId: string;
  readonly title: string;
}): React.JSX.Element {
  return (
    <aside className="secrets-iam-inspector" data-testid={testId}>
      <div className="secrets-iam-inspector-head">
        <div className="secrets-iam-inspector-title">
          <p className="secrets-iam-kicker">{kicker}</p>
          <h4 className="mono">{title}</h4>
        </div>
        <div className="secrets-iam-inspector-actions">
          {actions}
          <button className="btn-ghost" onClick={onClose} type="button">
            Close
          </button>
        </div>
      </div>
      <dl className="secrets-iam-inspector-fields">{children}</dl>
    </aside>
  );
}
