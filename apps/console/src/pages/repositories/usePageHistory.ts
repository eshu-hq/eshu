// pages/repositories/usePageHistory.ts
// Effect-free page-token history for server-paginated repository surfaces
// (#12804). Cursor routes (tree, deployed-infrastructure, manifest keyset) can
// only page forward, so Previous needs the tokens already visited; offset
// routes use the same stack so Previous returns to the exact page the operator
// came from. The stack resets during render whenever `scope` (filters, path,
// ref, repository) changes -- React's "adjust state while rendering" pattern --
// so a token from one scope can never drive a read for another.
import { useState } from "react";

export interface PageHistory<T> {
  // token is the page token to read now: the last pushed token, or `first`.
  readonly token: T;
  // depth is how many pages past the first the operator has moved.
  readonly depth: number;
  readonly next: (token: T) => void;
  readonly previous: () => void;
  readonly reset: () => void;
}

interface HistoryState<T> {
  readonly scope: string;
  readonly stack: readonly T[];
}

export function usePageHistory<T>(scope: string, first: T): PageHistory<T> {
  const [state, setState] = useState<HistoryState<T>>({ scope, stack: [] });
  let current = state;
  if (state.scope !== scope) {
    current = { scope, stack: [] };
    setState(current);
  }
  const stack = current.stack;
  return {
    token: stack.length > 0 ? (stack[stack.length - 1] ?? first) : first,
    depth: stack.length,
    next: (token) => setState((prev) => ({ scope: prev.scope, stack: [...prev.stack, token] })),
    previous: () => setState((prev) => ({ scope: prev.scope, stack: prev.stack.slice(0, -1) })),
    reset: () => setState((prev) => ({ scope: prev.scope, stack: [] })),
  };
}
