// Shared lifecycle and UI side-effect hooks for console pages.
// Keeps unmount cleanup, focus transfer, transient validation flags, and URL
// search-param canonicalization outside page components so pages stay declarative.
import { useCallback, useEffect, useRef, useState, type RefObject } from "react";
import type { SetURLSearchParams } from "react-router";

/** Invokes the latest cleanup callback when the component unmounts. */
export function useUnmountCleanup(cleanup: () => void): void {
  const ref = useRef(cleanup);
  ref.current = cleanup;
  useEffect(
    () => () => {
      ref.current();
    },
    [],
  );
}

/**
 * Moves focus to `ref.current` whenever `active` is true and either `active`
 * transitions from false to true or `triggerKey` changes while active.
 */
export function useFocusWhen(
  ref: RefObject<HTMLElement | null>,
  active: boolean,
  triggerKey?: unknown,
): void {
  useEffect(() => {
    if (active) {
      ref.current?.focus();
    }
  }, [ref, active, triggerKey]);
}

/**
 * Boolean flag that turns true on `trigger()` and automatically resets after
 * `durationMs`, cancelling any pending timer on re-trigger, `clear()`, or unmount.
 */
export function useTransientFlag(durationMs: number): {
  readonly active: boolean;
  readonly trigger: () => void;
  readonly clear: () => void;
} {
  const [active, setActive] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearTimer = useCallback(() => {
    if (timerRef.current !== null) {
      clearTimeout(timerRef.current);
      timerRef.current = null;
    }
  }, []);

  const clear = useCallback(() => {
    clearTimer();
    setActive(false);
  }, [clearTimer]);

  const trigger = useCallback(() => {
    clearTimer();
    setActive(true);
    timerRef.current = setTimeout(() => {
      timerRef.current = null;
      setActive(false);
    }, durationMs);
  }, [clearTimer, durationMs]);

  useUnmountCleanup(clearTimer);

  return { active, trigger, clear };
}

/**
 * Replaces a URL query parameter in-place when `canonicalValue` is resolved and
 * differs from the current parameter value.
 */
export function useCanonicalSearchParam(
  param: string,
  canonicalValue: string | undefined,
  searchParams: URLSearchParams,
  setSearchParams: SetURLSearchParams,
): void {
  const currentValue = searchParams.get(param) ?? "";
  useEffect(() => {
    if (!canonicalValue || currentValue === canonicalValue) return;
    const next = new URLSearchParams(searchParams);
    next.set(param, canonicalValue);
    setSearchParams(next, { replace: true });
  }, [param, canonicalValue, currentValue, searchParams, setSearchParams]);
}
