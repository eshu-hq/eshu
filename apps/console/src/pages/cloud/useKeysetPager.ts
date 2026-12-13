// pages/cloud/useKeysetPager.ts
// Race-safe keyset pagination for the Cloud workbench (#12705). The old page
// kept the cursor stack in state but fired Next/Prev fetches whose cancel
// handles were discarded, so a slow Next response could land after a filter
// change and overwrite the new first page. Here every fetch goes through
// useAsyncResource keyed by (scope, cursor): the hook drops responses from
// superseded requests, and each result is tagged with its request key so a
// page is only shown while it still matches the current scope and cursor.
// The cursor stack is stored with the scope it belongs to, so a scope change
// resets paging to page 1 without an effect. Every request receives the
// AbortSignal useAsyncResource owns, so a scope change, a disable (for
// example live -> demo), or unmount cancels the in-flight HTTP read.
import { useState } from "react";

import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface KeysetPagerOptions<C, P> {
  readonly enabled: boolean;
  // scopeKey identifies the filter scope; changing it resets to page 1.
  readonly scopeKey: string;
  readonly load: (cursor: C | null, signal: AbortSignal) => Promise<P>;
  readonly nextCursor: (page: P) => C | null;
  readonly cursorKey: (cursor: C | null) => string;
  readonly fallbackError: string;
  // resetDataOnReload drops the last page whenever the pager is disabled or
  // reloads, so a page read while live never reappears after the pager is
  // disabled and re-enabled with the same scope. Defaults to false.
  readonly resetDataOnReload?: boolean;
}

export interface KeysetPager<P> {
  // page is the response for the current scope and cursor, or null while it
  // is loading or failed; a stale page is never returned.
  readonly page: P | null;
  readonly loading: boolean;
  readonly error: string | null;
  readonly pageNumber: number;
  readonly canPrev: boolean;
  readonly canNext: boolean;
  readonly next: () => void;
  readonly prev: () => void;
  // retry re-issues the current cursor request without resetting the cursor
  // stack so a transient page-N failure can be retried in place.
  readonly retry: () => void;
}

interface NavState<C> {
  readonly scopeKey: string;
  readonly stack: readonly (C | null)[];
  readonly retryNonce: number;
}

interface Tagged<P> {
  readonly key: string;
  readonly page: P;
}

export function useKeysetPager<C, P>(options: KeysetPagerOptions<C, P>): KeysetPager<P> {
  const { enabled, scopeKey, load, nextCursor, cursorKey, fallbackError } = options;
  const resetDataOnReload = options.resetDataOnReload === true;
  const [nav, setNav] = useState<NavState<C>>({ scopeKey, stack: [null], retryNonce: 0 });
  // A scope change resets paging during render (React's pattern for
  // resetting state on a prop change, no effect). Storing the reset matters:
  // otherwise returning to an earlier scope would revive its old stack.
  if (nav.scopeKey !== scopeKey) setNav({ scopeKey, stack: [null], retryNonce: 0 });
  const stack: readonly (C | null)[] = nav.scopeKey === scopeKey ? nav.stack : [null];
  const retryNonce = nav.scopeKey === scopeKey ? nav.retryNonce : 0;
  const cursor = stack[stack.length - 1] ?? null;
  const requestKey = `${scopeKey}\u0001${cursorKey(cursor)}\u0001${retryNonce}`;

  const resource = useAsyncResource<Tagged<P>>(
    async (signal) => ({ key: requestKey, page: await load(cursor, signal) }),
    [requestKey],
    { enabled, initialLoading: enabled, fallbackError, resetDataOnReload },
  );
  const current = resource.data !== null && resource.data.key === requestKey;
  const page = current ? (resource.data?.page ?? null) : null;
  // Until the response for this exact request lands, treat the pager as busy
  // so Prev/Next cannot act on a page that is not on screen.
  const loading = enabled && resource.error === null && (resource.loading || !current);
  const next = page !== null ? nextCursor(page) : null;

  return {
    page,
    loading,
    error: resource.error,
    pageNumber: stack.length,
    canPrev: !loading && stack.length > 1,
    canNext: !loading && next !== null,
    next: () => {
      if (loading || next === null) return;
      setNav({ scopeKey, stack: [...stack, next], retryNonce: 0 });
    },
    prev: () => {
      if (loading || stack.length <= 1) return;
      setNav({ scopeKey, stack: stack.slice(0, -1), retryNonce: 0 });
    },
    retry: () => {
      if (loading) return;
      setNav({ scopeKey, stack, retryNonce: retryNonce + 1 });
    },
  };
}
