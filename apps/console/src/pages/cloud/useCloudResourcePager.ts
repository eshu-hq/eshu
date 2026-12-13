// pages/cloud/useCloudResourcePager.ts
// Keyset pager over GET /api/v0/cloud/resources for the applied filter scope,
// shared by the Resources and Topology tabs.
import { cloudResourceFilter } from "./cloudFilters";
import type { CloudFilters } from "./cloudFilters";
import { useKeysetPager } from "./useKeysetPager";
import type { KeysetPager } from "./useKeysetPager";
import type { EshuApiClient } from "../../api/client";
import type { CloudResourceCursor, CloudResourcePage } from "../../api/cloudResources";
import { cloudResourceCursorKey, loadCloudResources } from "../../api/cloudResources";

export const CLOUD_PAGE_LIMIT = 50;

export function useCloudResourcePager(
  client: EshuApiClient | undefined,
  filters: CloudFilters,
  filterKey: string,
): KeysetPager<CloudResourcePage> {
  return useKeysetPager<CloudResourceCursor, CloudResourcePage>({
    enabled: Boolean(client),
    scopeKey: filterKey,
    load: (cursor) =>
      loadCloudResources(client as EshuApiClient, {
        ...cloudResourceFilter(filters),
        limit: CLOUD_PAGE_LIMIT,
        cursor: cursor ?? undefined,
      }),
    nextCursor: (page) => page.nextCursor,
    cursorKey: cloudResourceCursorKey,
    fallbackError: "failed to load cloud resources",
  });
}
