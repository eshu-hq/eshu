// Sanctioned StrictMode-safe coalesced async-loader hook for console pages
// (#12038). Reuses a single in-flight owner promise across React StrictMode's
// mount -> unmount -> remount cycle for matching (ownerToken, key), and defers
// cancellation by one tick so a real unmount or key/token change cancels the
// prior load without triggering duplicate network probes.
import { useEffect, useRef, useState } from "react";

export interface CoalescedResourceState<T> {
  readonly data: T | null;
  readonly loading: boolean;
  readonly error: unknown;
}

interface ActiveOwner<T> {
  readonly cancellation: { cancelled: boolean };
  readonly ownerToken: unknown;
  readonly key: string;
  readonly promise: Promise<T>;
}

interface ScopedResult<T> {
  readonly ownerToken: unknown;
  readonly key: string;
  readonly data: T | null;
  readonly error: unknown;
  readonly settled: boolean;
}

export function useCoalescedResource<T>(
  load: (isCancelled: () => boolean) => Promise<T>,
  ownerToken: unknown,
  key: string,
  enabled: boolean,
): CoalescedResourceState<T> {
  const [result, setResult] = useState<ScopedResult<T> | null>(null);
  const loadRef = useRef(load);
  loadRef.current = load;
  const ownerRef = useRef<ActiveOwner<T> | null>(null);
  const abortTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    if (abortTimerRef.current !== null) {
      clearTimeout(abortTimerRef.current);
      abortTimerRef.current = null;
    }

    if (!enabled) {
      if (ownerRef.current) {
        ownerRef.current.cancellation.cancelled = true;
        ownerRef.current = null;
      }
      setResult(null);
      return;
    }

    let cancelled = false;
    let owner = ownerRef.current;
    if (!owner || owner.ownerToken !== ownerToken || owner.key !== key) {
      if (owner) owner.cancellation.cancelled = true;
      const cancellation = { cancelled: false };
      owner = {
        cancellation,
        ownerToken,
        key,
        promise: loadRef.current(() => cancellation.cancelled),
      };
      ownerRef.current = owner;
    }
    const activeOwner = owner;

    void activeOwner.promise
      .then((value) => {
        if (cancelled) return;
        setResult({
          ownerToken,
          key,
          data: value,
          error: null,
          settled: true,
        });
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        setResult({
          ownerToken,
          key,
          data: null,
          error: err,
          settled: true,
        });
      });

    return () => {
      cancelled = true;
      abortTimerRef.current = setTimeout(() => {
        activeOwner.cancellation.cancelled = true;
        if (ownerRef.current === activeOwner) ownerRef.current = null;
        abortTimerRef.current = null;
      }, 0);
    };
  }, [enabled, key, ownerToken]);

  if (!enabled) {
    return { data: null, loading: false, error: null };
  }
  const matches = result !== null && result.ownerToken === ownerToken && result.key === key;
  return {
    data: matches ? result.data : null,
    loading: !matches || !result.settled,
    error: matches ? result.error : null,
  };
}
