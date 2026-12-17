// components/studio/StudioDrawer.tsx
// Accessible modal slide-over inspector drawer. Zero raw useEffect:
// focuses once on open via callback ref, traps Tab/Shift+Tab inside the
// dialog, restores prior focus on close, guards against drag-to-backdrop
// closes, and handles Escape directly.

import { X } from "lucide-react";
import { useCallback, useId, useRef, type KeyboardEvent, type ReactNode } from "react";

import "./studioOverlays.css";

const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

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
  const panelRef = useRef<HTMLDivElement | null>(null);
  const openerRef = useRef<HTMLElement | null>(null);
  const mouseDownOnBackdropRef = useRef(false);

  const attachPanelRef = useCallback((node: HTMLDivElement | null) => {
    panelRef.current = node;
    if (node) {
      const active = document.activeElement;
      if (active instanceof HTMLElement && !node.contains(active)) {
        openerRef.current = active;
      }
      if (!node.contains(document.activeElement)) {
        node.focus();
      }
    } else if (openerRef.current?.isConnected) {
      const opener = openerRef.current;
      openerRef.current = null;
      opener.focus();
    }
  }, []);

  if (!open) return null;

  function closeDrawer(): void {
    onClose();
  }

  function handleKeyDown(event: KeyboardEvent<HTMLDivElement>): void {
    if (event.key === "Escape") {
      event.stopPropagation();
      closeDrawer();
      return;
    }
    if (event.key === "Tab" && panelRef.current) {
      const focusables = Array.from(
        panelRef.current.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR),
      );
      if (focusables.length === 0) {
        event.preventDefault();
        panelRef.current.focus();
        return;
      }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      if (!first || !last) return;
      const active = document.activeElement;
      if (event.shiftKey) {
        if (active === first || active === panelRef.current) {
          event.preventDefault();
          last.focus();
        }
      } else if (active === last) {
        event.preventDefault();
        first.focus();
      }
    }
  }

  return (
    <div
      className="studio-drawer-backdrop"
      onMouseDown={(event) => {
        mouseDownOnBackdropRef.current = event.target === event.currentTarget;
      }}
      onClick={(event) => {
        if (mouseDownOnBackdropRef.current && event.target === event.currentTarget) {
          closeDrawer();
        }
        mouseDownOnBackdropRef.current = false;
      }}
      onKeyDown={handleKeyDown}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        tabIndex={-1}
        className={wide ? "studio-drawer-panel wide" : "studio-drawer-panel"}
        ref={attachPanelRef}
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
            onClick={closeDrawer}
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
