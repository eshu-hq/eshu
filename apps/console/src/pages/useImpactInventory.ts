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
export function useImpactInventory(client?: EshuApiClient) {
  const [query, setQuery] = useState<QueryState>(initialQuery);
  const { groupBy, profile, offsets } = query;
  const offset = offsets[offsets.length - 1] ?? 0;
  const queryKey = `${groupBy}|${profile}|${offset}`;

  const resource = useAsyncResource<{
    readonly client: EshuApiClient;
    readonly key: string;
    readonly page: InventoryPage;
  }>(
    async (signal) => ({
      client: client!,
      key: queryKey,
      page: await loadImpactInventory(client!, { groupBy, profile, offset }, { signal }),
    }),
    [client, groupBy, profile, offset],
    {
      enabled: Boolean(client),
      resetDataOnReload: true,
      fallbackError: "Unable to load grouped inventory.",
    },
  );

  // Tag loaded pages by (client, groupBy, profile, offset) so a query switch
  // clears the previous group's buckets synchronously rather than flashing old
  // buckets under the new group/profile label for a frame.
  const isCurrent =
    resource.data !== null && resource.data.client === client && resource.data.key === queryKey;
  const page = client && isCurrent ? resource.data.page : null;
  const loading = client ? resource.loading || (!isCurrent && resource.error === null) : false;
  const error = client ? resource.error : null;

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
