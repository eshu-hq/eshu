// pages/codeGraph/CodeGraphWorkbenchShared.tsx
// Shared filter, pagination, and error UI for /code-graph tabs (#12805).

import type { ReactNode } from "react";

export function FilterField({
  children,
  label,
}: {
  readonly children: ReactNode;
  readonly label: string;
}): React.JSX.Element {
  return (
    <label className="codegraph-filter-field">
      <span>{label}</span>
      {children}
    </label>
  );
}

export function CheckboxField({
  checked,
  label,
  onChange,
}: {
  readonly checked: boolean;
  readonly label: string;
  readonly onChange: (value: boolean) => void;
}): React.JSX.Element {
  return (
    <label className="codegraph-filter-field codegraph-checkbox-field">
      <span>{label}</span>
      <input
        aria-label={label}
        checked={checked}
        onChange={(event) => onChange(event.target.checked)}
        type="checkbox"
      />
    </label>
  );
}

export function FilterActions({
  applyLabel,
  onApply,
  onClear,
}: {
  readonly applyLabel: string;
  readonly onApply: () => void;
  readonly onClear: () => void;
}): React.JSX.Element {
  return (
    <div className="codegraph-filter-actions">
      <button className="btn-ghost" onClick={onClear} type="button">
        Clear
      </button>
      <button className="btn-ghost active" onClick={onApply} type="button">
        {applyLabel}
      </button>
    </div>
  );
}

export function WorkbenchError({
  error,
  onRetry,
  retryLabel,
}: {
  readonly error: string;
  readonly onRetry?: () => void;
  readonly retryLabel?: string;
}): React.JSX.Element {
  return (
    <div className="codegraph-error-bar" role="alert">
      <span>{error}</span>
      {onRetry ? (
        <button className="btn-ghost" onClick={onRetry} type="button">
          {retryLabel ?? "Retry"}
        </button>
      ) : null}
    </div>
  );
}

export function OffsetPagination({
  canNext,
  canPrevious,
  label,
  loading,
  offset,
  onNext,
  onPrevious,
}: {
  readonly canNext: boolean;
  readonly canPrevious: boolean;
  readonly label: string;
  readonly loading: boolean;
  readonly offset: number;
  readonly onNext: () => void;
  readonly onPrevious: () => void;
}): React.JSX.Element {
  return (
    <div className="codegraph-pagination">
      <span>
        {label} offset {offset}
      </span>
      <button
        className="btn-ghost"
        disabled={!canPrevious || loading}
        onClick={onPrevious}
        type="button"
      >
        Previous
      </button>
      <button className="btn-ghost" disabled={!canNext || loading} onClick={onNext} type="button">
        Next
      </button>
    </div>
  );
}

export function CursorPagination({
  canNext,
  canPrevious,
  label,
  loading,
  onNext,
  onPrevious,
  pageIndex,
}: {
  readonly canNext: boolean;
  readonly canPrevious: boolean;
  readonly label: string;
  readonly loading: boolean;
  readonly onNext: () => void;
  readonly onPrevious: () => void;
  readonly pageIndex: number;
}): React.JSX.Element {
  return (
    <div className="codegraph-pagination">
      <span>
        {label} page {pageIndex + 1}
      </span>
      <button
        className="btn-ghost"
        disabled={!canPrevious || loading}
        onClick={onPrevious}
        type="button"
      >
        Previous
      </button>
      <button className="btn-ghost" disabled={!canNext || loading} onClick={onNext} type="button">
        Next
      </button>
    </div>
  );
}

export function chainLabel(
  nodes: readonly { readonly name: string; readonly id: string }[],
): string {
  if (nodes.length === 0) return "empty chain";
  return nodes.map((node) => node.name || node.id).join(" → ");
}
