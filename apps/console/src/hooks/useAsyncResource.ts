// Sanctioned async-loader hook for console pages (#12038).
// Keeps effect lifecycle, cancellation, and error handling outside page components.
// Each request gets its own AbortSignal; the hook aborts it when deps change,
// when enabled flips false, and on unmount, so an in-flight HTTP read is
// cancelled rather than merely ignored. Zero-argument fetchers stay valid.
import { useEffect, useRef, useState } from "react";
import type { DependencyList } from "react";

export interface AsyncResourceState<T> {
  readonly data: T | null;
  readonly loading: boolean;
  readonly loaded: boolean;
  readonly error: string | null;
}

export interface AsyncResourceOptions<T> {
  readonly enabled: boolean;
  readonly initialLoading?: boolean;
  readonly resetDataOnReload?: boolean;
  readonly fallbackError: string;
  readonly onSuccess?: (value: T) => void;
}

export function useAsyncResource<T>(
  fetcher: (signal: AbortSignal) => Promise<T>,
  deps: DependencyList,
  options: AsyncResourceOptions<T>,
): AsyncResourceState<T> {
  const {
    enabled,
    initialLoading = false,
    resetDataOnReload = false,
    fallbackError,
    onSuccess,
  } = options;

  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState<boolean>(initialLoading);
  const [loaded, setLoaded] = useState<boolean>(false);
  const [error, setError] = useState<string | null>(null);

  const fetcherRef = useRef(fetcher);
  fetcherRef.current = fetcher;
  const onSuccessRef = useRef(onSuccess);
  onSuccessRef.current = onSuccess;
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
      if (resetDataOnReload) {
        setData(null);
      }
      return;
    }
    let active = true;
    const controller = new AbortController();
    setLoading(true);
    setError(null);
    if (resetDataOnReload) {
      setData(null);
    }

    fetcherRef
      .current(controller.signal)
      .then((res) => {
        if (!active) return;
        setData(res);
        setLoaded(true);
        onSuccessRef.current?.(res);
      })
      .catch((err: unknown) => {
        if (!active) return;
        if (resetDataOnReload) {
          setData(null);
        }
        setError(err instanceof Error ? err.message : fallbackErrorRef.current);
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
      controller.abort();
    };
  }, [enabled, resetDataOnReload, depsVersion]);

  return { data, loading, loaded, error };
}
