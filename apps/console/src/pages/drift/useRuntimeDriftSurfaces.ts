// pages/drift/useRuntimeDriftSurfaces.ts
// Loads the four runtime-tab surfaces (provider-neutral drift, AWS drift,
// unmanaged resources, import-plan candidates) and pages the provider-neutral
// table, all through useAsyncResource, so each read carries an AbortSignal
// and is cancelled on unmount. The caller mounts the consumer under a key of
// (applied filters, retry counter): a new scope or a deliberate re-submit
// remounts it, which aborts every in-flight read and drops stale results
// without any request-id bookkeeping. Paging keeps the base load intact, so
// a failed page never blanks the summary tiles.
import { useState } from "react";

import type { EshuApiClient } from "../../api/client";
import { loadCloudRuntimeDriftFindings } from "../../api/cloudDrift";
import type { CloudRuntimeDriftPage } from "../../api/cloudDrift";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import {
  EMPTY_DRIFT_ERRORS,
  EMPTY_DRIFT_STATE,
  loadCloudDriftSurfaces,
  type DriftState,
  type DriftSurfaceErrors,
} from "../cloudDriftLoad";
import {
  hasBoundedScope,
  queryFor,
  shouldLoadAwsSurfaces,
  type DriftFilters,
} from "../CloudDriftQuery";

export interface RuntimeDriftSurfaces {
  readonly awsEnabled: boolean;
  readonly busy: boolean;
  readonly errors: DriftSurfaceErrors;
  readonly hasScope: boolean;
  readonly multiEnabled: boolean;
  /** The provider-neutral page on screen: the base page or a paged one. */
  readonly multiPage: CloudRuntimeDriftPage | null;
  readonly pageBusy: boolean;
  readonly pageError: string;
  readonly pageOffset: number;
  readonly nextPage: () => void;
  readonly previousPage: () => void;
  /** Base-load results; the summary tiles always read these. */
  readonly state: DriftState;
}

interface PageRequest {
  readonly offset: number;
  readonly nonce: number;
}

function requireClient(client: EshuApiClient | undefined): EshuApiClient {
  if (client === undefined) throw new Error("drift API client is not configured");
  return client;
}

export function useRuntimeDriftSurfaces(
  client: EshuApiClient | undefined,
  applied: DriftFilters,
): RuntimeDriftSurfaces {
  const hasScope = hasBoundedScope(applied);
  const multiEnabled = Boolean(client && hasScope);
  const awsEnabled = multiEnabled && shouldLoadAwsSurfaces(applied);
  const [page, setPage] = useState<PageRequest>({ nonce: 0, offset: 0 });

  const base = useAsyncResource(
    (signal) =>
      loadCloudDriftSurfaces(requireClient(client), queryFor(applied, 0), awsEnabled, signal),
    [],
    {
      enabled: multiEnabled,
      fallbackError: "failed to load drift findings",
      initialLoading: multiEnabled,
    },
  );
  const paged = useAsyncResource(
    (signal) =>
      loadCloudRuntimeDriftFindings(requireClient(client), queryFor(applied, page.offset), {
        signal,
      }),
    [page],
    {
      enabled: multiEnabled && page.offset > 0,
      fallbackError: "failed to load multi-cloud drift page",
    },
  );

  const state = base.data?.state ?? EMPTY_DRIFT_STATE;
  const errors = base.data?.errors ?? EMPTY_DRIFT_ERRORS;
  const multiPage = page.offset > 0 ? (paged.data ?? state.multi) : state.multi;
  const pageSize = multiPage?.limit && multiPage.limit > 0 ? multiPage.limit : 50;
  const pageBusy = page.offset > 0 && paged.loading;

  return {
    awsEnabled,
    busy: base.loading || pageBusy,
    errors,
    hasScope,
    multiEnabled,
    multiPage,
    nextPage: () => {
      const next = multiPage?.nextOffset;
      if (!multiEnabled || next === null || next === undefined || next <= 0) return;
      setPage((current) => ({ nonce: current.nonce + 1, offset: next }));
    },
    pageBusy,
    pageError: page.offset > 0 ? (paged.error ?? "") : "",
    pageOffset: page.offset,
    previousPage: () => {
      if (page.offset <= 0) return;
      const previous = Math.max(0, page.offset - pageSize);
      setPage((current) => ({ nonce: current.nonce + 1, offset: previous }));
    },
    state,
  };
}
