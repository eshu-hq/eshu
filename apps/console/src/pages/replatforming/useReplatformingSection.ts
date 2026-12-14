// pages/replatforming/useReplatformingSection.ts
// One bounded replatforming section read per active tab (#12820). Wraps the
// sanctioned useAsyncResource hook: the request is aborted when the scope,
// offset, reload key, or retry nonce changes; stale rows are cleared on reload
// and on error (resetDataOnReload); nothing is requested until the submitted
// scope carries the anchor Go's normalizeIaCManagementRequest requires.

import { useState } from "react";

import type { EshuApiClient, EshuApiRequestOptions } from "../../api/client";
import type { ReplatformingInput, ReplatformingSectionPage } from "../../api/replatforming";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import type { ReplatformingFormState } from "../ReplatformingFilters";
import { hasAnchor, inputFromForm } from "../replatformingPageModel";

export type ReplatformingSectionLoader<TData> = (
  client: EshuApiClient,
  input: ReplatformingInput,
  options?: EshuApiRequestOptions,
) => Promise<ReplatformingSectionPage<TData>>;

export interface ReplatformingSectionArgs<TData> {
  readonly applied: ReplatformingFormState;
  readonly client?: EshuApiClient;
  readonly fallbackError: string;
  readonly load: ReplatformingSectionLoader<TData>;
  readonly offset: number;
  readonly reloadKey: number;
}

export interface ReplatformingSectionState<TData> {
  readonly anchored: boolean;
  readonly canLoad: boolean;
  readonly error: string | null;
  readonly loading: boolean;
  readonly page: ReplatformingSectionPage<TData> | null;
  readonly retry: () => void;
}

export function useReplatformingSection<TData>({
  applied,
  client,
  fallbackError,
  load,
  offset,
  reloadKey,
}: ReplatformingSectionArgs<TData>): ReplatformingSectionState<TData> {
  const [retryNonce, setRetryNonce] = useState(0);
  const canLoad = client !== undefined;
  const anchored = hasAnchor(applied);
  const input = inputFromForm({ ...applied, offset: String(offset) });
  const signature = JSON.stringify(input);

  const res = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Live Eshu API client unavailable."));
      return load(client, input, { signal });
    },
    [client, load, signature, reloadKey, retryNonce],
    {
      enabled: canLoad && anchored,
      fallbackError,
      initialLoading: canLoad && anchored,
      resetDataOnReload: true,
    },
  );

  return {
    anchored,
    canLoad,
    error: res.error,
    loading: res.loading,
    page: res.data,
    retry: () => setRetryNonce((nonce) => nonce + 1),
  };
}
