// hooks/useTransientFlag.ts
// Sanctioned transient boolean timer hook for console copy/feedback controls.
// Keeps raw setTimeout lifecycle and unmount cleanup outside page components
// (#12038 ESLint ratchet).
import { useCallback, useEffect, useRef, useState } from "react";

export function useTransientFlag(durationMs: number): readonly [boolean, () => void, () => void] {
  const [active, setActive] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clear = useCallback(() => {
    if (timerRef.current !== null) {
      clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    setActive(false);
  }, []);

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        clearTimeout(timerRef.current);
        timerRef.current = null;
      }
    };
  }, []);

  const trigger = useCallback(() => {
    if (timerRef.current !== null) {
      clearTimeout(timerRef.current);
    }
    setActive(true);
    timerRef.current = setTimeout(() => {
      timerRef.current = null;
      setActive(false);
    }, durationMs);
  }, [durationMs]);

  return [active, trigger, clear] as const;
}
