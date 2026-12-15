// Sanctioned polling loader hook for console pages (#12804).
// Companion to useAsyncResource for reads whose answer is expected to change
// soon (for example repository freshness while a build is running). The hook
// owns the effect lifecycle and the re-poll timer so page components stay
// free of raw useEffect/setTimeout calls (#12038 ratchet).
//
// Semantics:
//   - Each deps version starts one foreground load: loading=true until it
//     settles. Prior data stays visible so a same-scope refetch never blanks
//     the caller; callers that change scope tag their data and compare.
//   - After a successful load, shouldPoll(value) decides whether to schedule
//     a background tick after intervalMs. Ticks keep loading=false.
//   - A failed load surfaces its error and stops polling.
//   - Deps changes, enabled=false, and unmount abort the in-flight request
//     (AbortSignal) and clear any pending timer.
import { useEffect, useRef, useState } from "react";
import type { DependencyList } from "react";

import type { AsyncResourceState } from "./useAsyncResource";

export interface PolledResourceOptions<T> {
  readonly enabled: boolean;
  readonly intervalMs: number;
  readonly shouldPoll: (value: T) => boolean;
  readonly fallbackError: string;
}

export function usePolledResource<T>(
  fetcher: (signal: AbortSignal) => Promise<T>,
  deps: DependencyList,
  options: PolledResourceOptions<T>,
): AsyncResourceState<T> {
  const { enabled, intervalMs, shouldPoll, fallbackError } = options;

  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const fetcherRef = useRef(fetcher);
  fetcherRef.current = fetcher;
  const shouldPollRef = useRef(shouldPoll);
  shouldPollRef.current = shouldPoll;
  const fallbackErrorRef = useRef(fallbackError);
  fallbackErrorRef.current = fallbackError;

  const prevDepsRef = useRef<DependencyList | null>(null);
  const depsVersionRef = useRef(0);
  if (
    prevDepsRef.current === null ||
    prevDepsRef.current.length !== deps.length ||
    deps.some((dep, idx) => !Object.is(dep, prevDepsRef.current?.[idx]))
  ) {
    prevDepsRef.current = deps;
    depsVersionRef.current += 1;
  }
  const depsVersion = depsVersionRef.current;

  useEffect(() => {
    if (!enabled) {
      setLoading(false);
      setError(null);
      return;
    }
    let active = true;
    let controller: AbortController | null = null;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const run = (foreground: boolean): void => {
      controller = new AbortController();
      if (foreground) {
        setLoading(true);
        setError(null);
      }
      fetcherRef
        .current(controller.signal)
        .then((value) => {
          if (!active) return;
          setData(value);
          setLoaded(true);
          setError(null);
          setLoading(false);
          if (shouldPollRef.current(value)) {
            timer = setTimeout(() => {
              if (!active || !shouldPollRef.current(value)) return;
              run(false);
            }, intervalMs);
          }
        })
        .catch((err: unknown) => {
          if (!active) return;
          setError(err instanceof Error ? err.message : fallbackErrorRef.current);
          setLoading(false);
        });
    };
    run(true);

    return () => {
      active = false;
      controller?.abort();
      if (timer !== undefined) clearTimeout(timer);
    };
  }, [enabled, intervalMs, depsVersion]);

  return { data, loading, loaded, error };
}
