// pages/iac/useTerraformCatalogPager.ts
// Keyset pager for one Terraform catalog read (#12728). The opaque
// next_cursor is bound to group_by on the server, so scopeKey must cover
// every applied filter and the grouping: any change restarts at page 1. A 501
// unsupported_capability or 503 backend_unavailable becomes an "unavailable"
// outcome so the panel can render an inline banner with the server's code and
// message; every other failure stays an error.
import type { EshuError } from "../../api/envelope";
import { terraformCatalogUnavailable } from "../../api/terraformCatalog";
import { useKeysetPager } from "../cloud/useKeysetPager";
import type { KeysetPager } from "../cloud/useKeysetPager";

export type CatalogOutcome<P> =
  | { readonly kind: "ready"; readonly page: P }
  | { readonly kind: "unavailable"; readonly error: EshuError };

export function useTerraformCatalogPager<P extends { readonly nextCursor: string | null }>({
  enabled,
  fallbackError,
  load,
  scopeKey,
}: {
  readonly enabled: boolean;
  readonly fallbackError: string;
  readonly load: (cursor: string | null, signal: AbortSignal) => Promise<P>;
  readonly scopeKey: string;
}): KeysetPager<CatalogOutcome<P>> {
  return useKeysetPager<string, CatalogOutcome<P>>({
    enabled,
    scopeKey,
    load: async (cursor, signal) => {
      try {
        return { kind: "ready", page: await load(cursor, signal) };
      } catch (error) {
        const unavailable = terraformCatalogUnavailable(error);
        if (unavailable === null) throw error;
        return { error: unavailable, kind: "unavailable" };
      }
    },
    nextCursor: (outcome) => (outcome.kind === "ready" ? outcome.page.nextCursor : null),
    cursorKey: (cursor) => cursor ?? "",
    fallbackError,
    resetDataOnReload: true,
  });
}
