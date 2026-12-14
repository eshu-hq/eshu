// pages/serviceStory/ServiceStoryPager.tsx
// Previous/Next controls for client-side windows over bounded rows (#12802).

import type { PageWindow } from "./serviceStoryTabState";

export function ServiceStoryPager({
  busy = false,
  label,
  onOffset,
  window: win,
}: {
  readonly busy?: boolean;
  readonly label: string;
  readonly onOffset: (offset: number) => void;
  readonly window: PageWindow;
}): React.JSX.Element | null {
  if (win.total === 0) {
    return null;
  }
  return (
    <div aria-label={`${label} pagination`} className="pager-row seg-pager">
      <span className="t-mut">
        Showing {win.start + 1}–{win.end} of {win.total}
      </span>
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
  );
}
