// pages/repositories/RouterSafeLink.tsx
// A <Link> that also renders outside a <Router> (#12804): inside a router it
// is a client-side react-router Link; standalone it falls back to a plain
// anchor with the same href, so the /repositories workbench can render without
// a router the way FindingsPage and CatalogPage already do.
import type { ReactNode } from "react";
import { Link, useInRouterContext } from "react-router";

export interface RouterSafeLinkProps {
  readonly to: string;
  readonly className?: string;
  readonly "aria-label"?: string;
  readonly children: ReactNode;
}

export function RouterSafeLink({
  to,
  className,
  "aria-label": ariaLabel,
  children,
}: RouterSafeLinkProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <Link aria-label={ariaLabel} className={className} to={to}>
      {children}
    </Link>
  ) : (
    <a aria-label={ariaLabel} className={className} href={to}>
      {children}
    </a>
  );
}
