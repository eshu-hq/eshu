// components/studio/StudioTableRegion.tsx
// Accessible horizontal-scroll table container (role="region" tabIndex={0})
// with keyboard focus ring so wide data tables never cause page-level overflow.

import type { ReactNode } from "react";

import "./studioPrimitives.css";

export interface StudioTableRegionProps {
  readonly ariaLabel: string;
  readonly children: ReactNode;
  readonly className?: string;
}

export function StudioTableRegion({
  ariaLabel,
  children,
  className,
}: StudioTableRegionProps): React.JSX.Element {
  return (
    <div
      className={className ? `studio-table-region ${className}` : "studio-table-region"}
      role="region"
      aria-label={ariaLabel}
      tabIndex={0}
    >
      {children}
    </div>
  );
}
