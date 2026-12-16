// Shared lifecycle and UI side-effect hooks for console pages.
// Keeps unmount cleanup, focus transfer, and URL search-param canonicalization
// outside page components so pages stay declarative.
import { useEffect, useRef, type RefObject } from "react";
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
 * Tracks whether the component is currently mounted.
 * Resets `current` to `true` on effect mount so React StrictMode's
 * mount -> cleanup -> remount verification cycle leaves it `true`.
 */
export function useIsMountedRef(): RefObject<boolean> {
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  return mountedRef;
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
