// pages/explorer/ExplorerPager.tsx
// Previous/Next row shared by the /explorer companion tabs (#12816). The
// caller decides what "next" means (Go's next_offset or a client window), so
// this component never invents a continuation.

export function ExplorerPager({
  busy = false,
  label,
  onNext,
  onPrevious,
  summary,
}: {
  readonly busy?: boolean;
  readonly label: string;
  readonly onNext: (() => void) | null;
  readonly onPrevious: (() => void) | null;
  readonly summary: string;
}): React.JSX.Element {
  return (
    <div aria-label={`${label} pagination`} className="pager-row explorer-pager">
      <span className="t-mut">{summary}</span>
      <button
        className="btn-ghost"
        disabled={onPrevious === null || busy}
        onClick={() => onPrevious?.()}
        type="button"
      >
        Previous
      </button>
      <button
        className="btn-ghost"
        disabled={onNext === null || busy}
        onClick={() => onNext?.()}
        type="button"
      >
        Next
      </button>
    </div>
  );
}
