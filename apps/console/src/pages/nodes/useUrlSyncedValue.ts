// pages/nodes/useUrlSyncedValue.ts
// Effect-free local mirror of a URL-owned value for the /nodes workbench
// (#12818). An input keeps its own state so typing never waits on the router,
// yet an external URL change (back/forward, a pasted deep link) must still
// replace it. During render the hook compares the URL value with the last URL
// value it adopted and, when they differ, adopts the new one -- React's
// "adjust state while rendering" pattern, the same idiom as
// repositories/usePageHistory.ts, so no effect is needed.
//
// A local edit appends its value to pendingEchoes while keeping lastUrl pinned
// to the last URL prop observed. When React Router commits a transition echo
// for an earlier keystroke, the hook consumes that echo without clobbering a
// newer local keystroke, while any unrelated URL change replaces local state.
import { useState } from "react";

interface SyncedState {
  // lastUrl is strictly the last urlValue prop observed by this hook.
  readonly lastUrl: string;
  readonly pendingEchoes: readonly string[];
  readonly value: string;
}

// useUrlSyncedValue returns the current local value and a setter. Pass
// `mirrorToUrl: false` for a draft that is written to the URL only later (on
// submit): local edits do not enqueue URL echoes, and any URL change adopts the
// new URL value.
export function useUrlSyncedValue(
  urlValue: string,
  options: { readonly mirrorToUrl?: boolean } = {},
): readonly [string, (next: string) => void] {
  const mirror = options.mirrorToUrl ?? true;
  const [state, setState] = useState<SyncedState>({
    lastUrl: urlValue,
    pendingEchoes: [],
    value: urlValue,
  });
  let current = state;
  if (urlValue !== state.lastUrl) {
    const echoIndex = mirror ? state.pendingEchoes.indexOf(urlValue) : -1;
    current =
      echoIndex >= 0
        ? {
            lastUrl: urlValue,
            pendingEchoes: state.pendingEchoes.slice(echoIndex + 1),
            value: state.value,
          }
        : { lastUrl: urlValue, pendingEchoes: [], value: urlValue };
    setState(current);
  }
  const setValue = (next: string): void =>
    setState((prev) => ({
      lastUrl: prev.lastUrl,
      pendingEchoes: mirror ? [...prev.pendingEchoes, next] : prev.pendingEchoes,
      value: next,
    }));
  return [current.value, setValue] as const;
}
