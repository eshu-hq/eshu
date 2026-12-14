// pages/repositories/RepositoryPagerParts.tsx
// Shared presentation for the /repositories workbench's server-paged panels
// (#12804): the Previous/Next pager row and the error bar with Retry. Both are
// stateless; each panel owns its page history (usePageHistory) and read.

export interface PagerRowProps {
  readonly label: string;
  readonly summary: string;
  readonly canPrevious: boolean;
  readonly canNext: boolean;
  readonly busy: boolean;
  readonly onPrevious: () => void;
  readonly onNext: () => void;
}

export function PagerRow({
  label,
  summary,
  canPrevious,
  canNext,
  busy,
  onPrevious,
  onNext,
}: PagerRowProps): React.JSX.Element | null {
  if (!canPrevious && !canNext) return null;
  return (
    <div className="pager-row" aria-label={label}>
      <span className="t-mut repo-pager-label">{summary}</span>
      <button
        className="btn-ghost"
        disabled={!canPrevious || busy}
        onClick={onPrevious}
        type="button"
      >
        Previous
      </button>
      <button className="btn-ghost" disabled={!canNext || busy} onClick={onNext} type="button">
        Next
      </button>
    </div>
  );
}

export function RetryErrorBar({
  message,
  onRetry,
}: {
  readonly message: string;
  readonly onRetry: () => void;
}): React.JSX.Element {
  return (
    <div className="repo-error-pad">
      <div className="repo-error-bar" role="alert">
        <span>{message}</span>
        <button className="btn-ghost" onClick={onRetry} type="button">
          Retry
        </button>
      </div>
    </div>
  );
}

export function LoadingState({ message }: { readonly message: string }): React.JSX.Element {
  return (
    <div className="conn-state compact" role="status">
      <div aria-hidden className="conn-spinner" />
      <p>{message}</p>
    </div>
  );
}
