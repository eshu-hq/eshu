// pages/nodes/useUrlSyncedValue.ts
// Effect-free local mirror of a URL-owned value for the /nodes workbench
// (#12818). An input keeps its own state so typing never waits on the router,
// yet an external URL change (back/forward, a pasted deep link) must still
// replace it. During render the hook compares the URL value with the last URL
// value it adopted and, when they differ, adopts the new one -- React's
// "adjust state while rendering" pattern, the same idiom as
// repositories/usePageHistory.ts, so no effect is needed.
//
// A local edit records its own value as the acknowledged URL value. The
// router echo of that edit then matches and is ignored, so the echo of an
// older keystroke can never clobber a newer one typed in the same render.
import { useState } from "react";

interface SyncedState {
  // fromUrl is the URL value this state last adopted or wrote.
  readonly fromUrl: string;
  readonly value: string;
}

// useUrlSyncedValue returns the current local value and a setter. setValue
// marks the new value as already acknowledged, so pass `mirrorToUrl: false`
// for a draft that is written to the URL only later (on submit): the URL then
// stays the source of truth until it changes.
export function useUrlSyncedValue(
  urlValue: string,
  options: { readonly mirrorToUrl?: boolean } = {},
): readonly [string, (next: string) => void] {
  const mirror = options.mirrorToUrl ?? true;
  const [state, setState] = useState<SyncedState>({ fromUrl: urlValue, value: urlValue });
  let current = state;
  if (state.fromUrl !== urlValue) {
    current = { fromUrl: urlValue, value: urlValue };
    setState(current);
  }
  const setValue = (next: string): void =>
    setState((prev) => ({ fromUrl: mirror ? next : prev.fromUrl, value: next }));
  return [current.value, setValue] as const;
}
