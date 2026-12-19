// components/studio/StudioHeader.tsx
// Human-first header for Console Studio workbenches: crisp title, optional
// status badge, concise human description (no raw API endpoint noise), and
// right-aligned workbench actions or tab controls.

import type { ReactNode } from "react";

import "./studioPrimitives.css";

export interface StudioHeaderProps {
  readonly actions?: ReactNode;
  readonly badge?: ReactNode;
  readonly description?: ReactNode;
  readonly eyebrow?: string;
  readonly headingLevel?: 1 | 2;
  readonly title: string;
}

export function StudioHeader({
  actions,
  badge,
  description,
  eyebrow,
  headingLevel = 2,
  title,
}: StudioHeaderProps): React.JSX.Element {
  return (
    <header className="studio-header">
      <div className="studio-header-copy">
        {eyebrow ? <div className="studio-header-eyebrow">{eyebrow}</div> : null}
        <div className="studio-header-title-row">
          {headingLevel === 1 ? <h1>{title}</h1> : <h2>{title}</h2>}
          {badge}
        </div>
        {description ? <p className="studio-header-desc">{description}</p> : null}
      </div>
      {actions ? <div className="studio-header-actions">{actions}</div> : null}
    </header>
  );
}
