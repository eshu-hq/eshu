// pages/changedSince/RouterSafeLink.tsx
// Renders a react-router <Link> inside a Router context and falls back to a
// plain anchor when ChangedSincePage is mounted standalone without a Router.
import type { ReactNode } from "react";
import { Link, useInRouterContext } from "react-router";

export interface RouterSafeLinkProps {
  readonly "aria-label"?: string;
  readonly children: ReactNode;
  readonly className?: string;
  readonly to: string;
}

export function RouterSafeLink({
  "aria-label": ariaLabel,
  children,
  className,
  to,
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
