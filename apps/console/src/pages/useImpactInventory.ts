import { useCallback, useRef, useState } from "react";

import type { EshuApiClient } from "../api/client";
import {
  loadImpactInventory,
  type InventoryDimension,
  type InventoryPage,
  type InventoryProfile,
} from "../api/eshuConsoleImpactInventory";
import { useAsyncResource } from "../hooks/useAsyncResource";

interface QueryState {
  readonly groupBy: InventoryDimension;
  readonly profile: InventoryProfile;
  // offsets holds the offset of every page visited so far; the last entry is
  // the page on screen. Previous pops it, Next pushes the server next_offset.
  readonly offsets: readonly number[];
}

const initialQuery: QueryState = {
  groupBy: "service_id",
  profile: "precise",
  offsets: [0],
};

// useImpactInventory reads one grouped-inventory page for the selected group
// and profile. It reads only while mounted, so the console does not pay for the
// grouped read until the By service view is opened. A late response from a
// superseded request is discarded.
type InventoryLoadResult =
  | {
      readonly client: EshuApiClient;
      readonly key: string;
      readonly ok: true;
      readonly page: InventoryPage;
    }
  | {
      readonly client: EshuApiClient;
      readonly key: string;
      readonly ok: false;
      readonly error: string;
    };

export function useImpactInventory(client?: EshuApiClient) {
  const [query, setQuery] = useState<QueryState>(initialQuery);
  const { groupBy, profile, offsets } = query;
  const offset = offsets[offsets.length - 1] ?? 0;
  const queryKey = `${groupBy}|${profile}|${offset}`;

  const resource = useAsyncResource<InventoryLoadResult>(
    async (signal) => {
      try {
        const page = await loadImpactInventory(client!, { groupBy, profile, offset }, { signal });
        return { client: client!, key: queryKey, ok: true, page };
      } catch (err: unknown) {
        if (signal.aborted) throw err;
        return {
          client: client!,
          key: queryKey,
          ok: false,
          error: err instanceof Error ? err.message : "Unable to load grouped inventory.",
        };
      }
    },
    [client, groupBy, profile, offset],
    {
      enabled: Boolean(client),
      resetDataOnReload: true,
      fallbackError: "Unable to load grouped inventory.",
    },
  );

  // Tag both loaded pages and query errors by (client, groupBy, profile, offset)
  // so any query transition clears prior buckets and errors synchronously instead
  // of flashing stale data or alerts under new group/profile labels for a frame.
  const current =
    resource.data !== null && resource.data.client === client && resource.data.key === queryKey
      ? resource.data
      : null;
  const page = client && current?.ok ? current.page : null;
  const error = client && current && !current.ok ? current.error : null;
  const loading = client ? resource.loading || current === null : false;

  const latestRef = useRef({ loading, nextOffset: page?.nextOffset ?? null });
  latestRef.current = { loading, nextOffset: page?.nextOffset ?? null };

  const selectGroupBy = useCallback((next: InventoryDimension) => {
    setQuery((current) => ({ ...current, groupBy: next, offsets: [0] }));
  }, []);

  const selectProfile = useCallback((next: InventoryProfile) => {
    setQuery((current) => ({ ...current, profile: next, offsets: [0] }));
  }, []);

  const nextPage = useCallback(() => {
    const { loading: isLoading, nextOffset } = latestRef.current;
    if (isLoading || nextOffset === null || nextOffset === undefined) return;
    setQuery((current) => ({ ...current, offsets: [...current.offsets, nextOffset] }));
  }, []);

  const previousPage = useCallback(() => {
    if (latestRef.current.loading) return;
    setQuery((current) =>
      current.offsets.length < 2 ? current : { ...current, offsets: current.offsets.slice(0, -1) },
    );
  }, []);

  return {
    groupBy,
    profile,
    offsets,
    page,
    loading,
    error,
    selectGroupBy,
    selectProfile,
    nextPage,
    previousPage,
  };
}
