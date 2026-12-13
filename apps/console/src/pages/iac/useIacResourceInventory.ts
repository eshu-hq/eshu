// pages/iac/useIacResourceInventory.ts
// Data source for the Resources tab (#12728). Live mode pages
// GET /api/v0/iac/resources through useKeysetPager, so every request carries
// an AbortSignal that is cancelled when the applied URL view changes, when
// the page leaves live mode (demo or model-only), and on unmount. The pager
// resets its data whenever it is disabled, so a private live page never
// renders after the client is removed. Demo and model-only modes read the
// bounded bootstrap rows from the console model and never call the API.
import type { IacFilters } from "./iacFilters";
import type { EshuApiClient } from "../../api/client";
import type { FreshnessState, TruthLevel } from "../../api/envelope";
import { loadIacResourcesPage } from "../../api/iacResources";
import type { IacResourceCursor, IacResourcePage } from "../../api/iacResources";
import type { ConsoleModel, IacResourceRow } from "../../console/types";
import { useKeysetPager } from "../cloud/useKeysetPager";
import type { KeysetPager } from "../cloud/useKeysetPager";

export const IAC_LIVE_PAGE_LIMIT = 50;

export interface IacResourceInventory {
  readonly live: boolean;
  readonly rows: readonly IacResourceRow[];
  readonly page: IacResourcePage | null;
  readonly pager: KeysetPager<IacResourcePage>;
  readonly provenance: string;
  readonly truthLevel: TruthLevel | undefined;
  readonly freshnessState: FreshnessState | undefined;
}

function cursorKey(cursor: IacResourceCursor | null): string {
  return cursor ? `${cursor.afterName}\u0001${cursor.afterId}` : "";
}

export function useIacResourceInventory({
  client,
  filters,
  model,
  query,
  scopeKey,
  sourceLabel,
}: {
  readonly client: EshuApiClient | undefined;
  readonly filters: IacFilters;
  readonly model: ConsoleModel;
  readonly query: string;
  // scopeKey is the applied URL view plus the retry nonce; a new key starts
  // a fresh first-page read.
  readonly scopeKey: string;
  readonly sourceLabel: string;
}): IacResourceInventory {
  const live = client !== undefined && sourceLabel !== "demo fixtures";
  const pager = useKeysetPager<IacResourceCursor, IacResourcePage>({
    enabled: live,
    scopeKey,
    load: (cursor, signal) => {
      if (client === undefined) return Promise.reject(new Error("IaC inventory needs a client"));
      return loadIacResourcesPage(
        client,
        {
          cursor,
          includeFacets: true,
          kind: filters.kind,
          limit: IAC_LIVE_PAGE_LIMIT,
          module: filters.module.trim() || undefined,
          provider: filters.provider.trim() || undefined,
          query: query.trim() || undefined,
          repository: filters.repository.trim() || undefined,
          type: filters.type.trim() || undefined,
        },
        { signal },
      );
    },
    nextCursor: (page) => page.nextCursor,
    cursorKey,
    fallbackError: "failed to load IaC resources",
    resetDataOnReload: true,
  });

  if (!live) {
    return {
      freshnessState: model.truth.iacResources?.freshness.state,
      live,
      page: null,
      pager,
      provenance: model.provenance.iacResources,
      rows: model.iacResources,
      truthLevel: model.truth.iacResources?.level,
    };
  }
  const page = pager.page;
  const rows = page?.rows ?? [];
  return {
    freshnessState: page?.truth?.freshness,
    live,
    page,
    pager,
    provenance: page && rows.length > 0 ? "live" : "empty",
    rows,
    truthLevel: page?.truth?.level,
  };
}
