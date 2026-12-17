// components/studio/StudioDrawer.tsx
// Accessible glassmorphic slide-over inspector drawer. Zero raw useEffect:
// focuses the dialog surface on mount via callback ref and handles Escape
// and backdrop clicks directly.

import { X } from "lucide-react";
import { useId, type KeyboardEvent, type ReactNode } from "react";

import "./studioOverlays.css";

export interface StudioDrawerProps {
  readonly children: ReactNode;
  readonly footer?: ReactNode;
  readonly onClose: () => void;
  readonly open: boolean;
  readonly subtitle?: ReactNode;
  readonly title: string;
  readonly wide?: boolean;
}

export function StudioDrawer({
  children,
  footer,
  onClose,
  open,
  subtitle,
  title,
  wide = false,
}: StudioDrawerProps): React.JSX.Element | null {
  const titleId = useId();
  if (!open) return null;

  function handleKeyDown(event: KeyboardEvent<HTMLDivElement>): void {
    if (event.key === "Escape") {
      event.stopPropagation();
      onClose();
    }
  }

  return (
    <div
      className="studio-drawer-backdrop"
      onClick={(event) => {
        if (event.target === event.currentTarget) onClose();
      }}
      onKeyDown={handleKeyDown}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        className={wide ? "studio-drawer-panel wide" : "studio-drawer-panel"}
        ref={(node) => {
          if (node && !node.contains(document.activeElement)) {
            node.focus();
          }
        }}
      >
        <header className="studio-drawer-head">
          <div>
            <h3 id={titleId}>{title}</h3>
            {subtitle ? <div className="studio-drawer-subtitle">{subtitle}</div> : null}
          </div>
          <button
            type="button"
            className="studio-drawer-close"
            aria-label={`Close ${title}`}
            onClick={onClose}
          >
            <X size={16} aria-hidden="true" />
          </button>
        </header>
        <div className="studio-drawer-body">{children}</div>
        {footer ? <footer className="studio-drawer-footer">{footer}</footer> : null}
      </div>
    </div>
  );
}
