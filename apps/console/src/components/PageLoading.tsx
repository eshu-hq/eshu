// PageLoading is the placeholder a route shows while its code chunk or first
// data load is pending. The data-page-loading attribute is the marker the
// per-page e2e gate waits on (apps/console/e2e/pageReady.ts), so a placeholder
// that is a route's whole content must carry it: render it through this
// component, or set the attribute where the page has its own markup.
export function PageLoading({
  title,
  message,
  className = "page-shell",
  "aria-live": ariaLive,
}: {
  readonly title: string;
  readonly message?: string;
  readonly className?: string;
  readonly "aria-live"?: "polite";
}): React.JSX.Element {
  return (
    <section className={className} aria-live={ariaLive} data-page-loading="">
      <h1>{title}</h1>
      {message === undefined ? null : <p>{message}</p>}
    </section>
  );
}
