// pages/cloud/CloudPagerBar.tsx
// Shared keyset Prev/Next bar and loading shell for the Cloud workbench tabs.
// Buttons are disabled while a page is loading, so a click can never act on a
// page that is not the one on screen.
import type { KeysetPager } from "./useKeysetPager";

export function CloudLoading({ label }: { readonly label: string }): React.JSX.Element {
  return (
    <div className="conn-state compact" role="status">
      <div className="conn-spinner" aria-hidden />
      <p>{label}</p>
    </div>
  );
}

export function CloudPagerBar<P>({
  pager,
  count,
  more,
  label,
}: {
  readonly pager: KeysetPager<P>;
  readonly count: number | null;
  readonly more: boolean;
  readonly label: string;
}): React.JSX.Element {
  return (
    <nav className="cloud-pager" aria-label={`${label} pages`}>
      <span className="t-mut">
        {pager.loading
          ? `Loading page ${pager.pageNumber}…`
          : count === null
            ? "—"
            : `Page ${pager.pageNumber} · ${count} on this page${more ? " · more available" : ""}`}
      </span>
      <div className="row cloud-pager-buttons">
        <button type="button" className="btn-ghost" disabled={!pager.canPrev} onClick={pager.prev}>
          ← Prev
        </button>
        <button
          type="button"
          className="btn-ghost active"
          disabled={!pager.canNext}
          onClick={pager.next}
        >
          Next →
        </button>
      </div>
    </nav>
  );
}
