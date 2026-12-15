// hooks/useModalBehavior.ts
// Sanctioned dialog/drawer keyboard & initial-focus hook. Focuses the supplied
// control on mount and invokes onClose when Escape is pressed, keeping raw
// DOM effects outside page components (#12038 ESLint ratchet).
import { useEffect } from "react";
import type { RefObject } from "react";

export function useModalBehavior(
  initialFocusRef: RefObject<HTMLElement | null>,
  onClose: () => void,
): void {
  useEffect(() => {
    initialFocusRef.current?.focus();
  }, [initialFocusRef]);

  useEffect(() => {
    function onKey(event: globalThis.KeyboardEvent): void {
      if (event.key === "Escape") {
        onClose();
      }
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
}
