import { useCallback, useMemo, useRef, useState } from "react";

import type { EshuApiClient } from "../api/client";
import {
  loadVulnerabilityStatusPage,
  type ImpactListFilter,
  type ImpactListStatus,
  type VulnerabilityPage,
} from "../api/eshuConsoleVulnerabilities";
import type { ConsoleModel } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import { useUnmountCleanup } from "../hooks/usePageLifecycle";

interface PageState {
  readonly status: ImpactListStatus;
  readonly index: number;
  readonly cursors: readonly (string | null)[];
  readonly page: VulnerabilityPage | null;
  readonly loading: boolean;
  readonly error: string | null;
}

// seededPage returns the preloaded snapshot page for a status. The snapshot was
// read without a filter and without possibly_affected, so it only answers an
// unfiltered exact or derived list.
function seededPage(
  model: ConsoleModel,
  status: ImpactListStatus,
  filter: ImpactListFilter | null,
): VulnerabilityPage | null {
  if (filter !== null || status === "possibly_affected") return null;
  return model.vulnerabilityPages?.[status] ?? null;
}

function initialState(
  model: ConsoleModel,
  filter: ImpactListFilter | null,
  client?: EshuApiClient,
): PageState {
  return {
    status: "affected_exact",
    index: 0,
    cursors: [null],
    page: seededPage(model, "affected_exact", filter),
    loading: filter !== null && client !== undefined,
    error: null,
  };
}

export function useReachableFindingPage(
  model: ConsoleModel,
  client?: EshuApiClient,
  filter: ImpactListFilter | null = null,
) {
  const filterPropKey = filter?.key;
  const filterPropValue = filter?.value;
  const filterPropProfile = filter?.profile;
  // stableFilter keeps object identity stable across renders with identical
  // filter values so downstream hooks and callbacks do not refetch needlessly.
  const stableFilter = useMemo<ImpactListFilter | null>(
    () =>
      filterPropKey !== undefined && filterPropValue !== undefined
        ? { key: filterPropKey, value: filterPropValue, profile: filterPropProfile }
        : null,
    [filterPropKey, filterPropValue, filterPropProfile],
  );
  const filterKey =
    stableFilter === null
      ? ""
      : `${stableFilter.key}=${stableFilter.value}&profile=${stableFilter.profile ?? "precise"}`;

  const [trackedScope, setTrackedScope] = useState<{
    readonly model: ConsoleModel;
    readonly client: EshuApiClient | undefined;
    readonly filterKey: string;
  }>({ model, client, filterKey });
  const [scopeEpoch, setScopeEpoch] = useState(0);
  const [override, setOverride] = useState<PageState | null>(null);
  const requestSequence = useRef(0);
  const controller = useRef<AbortController | null>(null);
  const scopeEpochRef = useRef(scopeEpoch);

  if (
    trackedScope.model !== model ||
    trackedScope.client !== client ||
    trackedScope.filterKey !== filterKey
  ) {
    setTrackedScope({ model, client, filterKey });
    setScopeEpoch((epoch) => epoch + 1);
    setOverride(null);
  }
  scopeEpochRef.current = scopeEpoch;

  const cancel = useCallback(() => {
    requestSequence.current += 1;
    controller.current?.abort();
    controller.current = null;
  }, []);

  useUnmountCleanup(cancel);

  const initialFilteredEnabled = Boolean(client && stableFilter !== null && override === null);
  const initialFilteredRes = useAsyncResource<VulnerabilityPage>(
    (signal) => {
      const names = new Map(Object.entries(model.repositoryNames ?? {}));
      return loadVulnerabilityStatusPage(
        client!,
        names,
        "affected_exact",
        null,
        { signal },
        stableFilter,
      );
    },
    [client, model, filterKey],
    {
      enabled: initialFilteredEnabled,
      initialLoading: initialFilteredEnabled,
      resetDataOnReload: true,
      fallbackError: "Unable to load findings page.",
    },
  );

  const state: PageState =
    override !== null
      ? override
      : initialFilteredEnabled
        ? {
            status: "affected_exact",
            index: 0,
            cursors: [null],
            page: initialFilteredRes.data,
            loading: initialFilteredRes.loading,
            error: initialFilteredRes.error,
          }
        : initialState(model, stableFilter, client);

  const latestStateRef = useRef(state);
  latestStateRef.current = state;

  // loadFirstPage reads page one for a status when the snapshot cannot answer.
  const loadFirstPage = useCallback(
    async (status: ImpactListStatus) => {
      if (!client) return;
      cancel();
      const request = requestSequence.current;
      const startedEpoch = scopeEpochRef.current;
      const abort = new AbortController();
      controller.current = abort;
      setOverride({ status, index: 0, cursors: [null], page: null, loading: true, error: null });
      try {
        const names = new Map(Object.entries(model.repositoryNames ?? {}));
        const page = await loadVulnerabilityStatusPage(
          client,
          names,
          status,
          null,
          { signal: abort.signal },
          stableFilter,
        );
        if (request !== requestSequence.current || scopeEpochRef.current !== startedEpoch) return;
        setOverride((current) => (current ? { ...current, page, loading: false } : current));
      } catch (error) {
        if (request !== requestSequence.current || scopeEpochRef.current !== startedEpoch) return;
        setOverride((current) =>
          current
            ? {
                ...current,
                loading: false,
                error: error instanceof Error ? error.message : "Unable to load findings page.",
              }
            : current,
        );
      }
    },
    [cancel, client, model.repositoryNames, stableFilter],
  );

  const selectStatus = useCallback(
    (status: ImpactListStatus) => {
      const seeded = seededPage(model, status, stableFilter);
      if (seeded === null && client) {
        void loadFirstPage(status);
        return;
      }
      cancel();
      setOverride({
        status,
        index: 0,
        cursors: [null],
        page: seeded,
        loading: false,
        error: null,
      });
    },
    [cancel, client, loadFirstPage, model, stableFilter],
  );

  const loadPage = useCallback(
    async (direction: "next" | "previous") => {
      const current = latestStateRef.current;
      if (!client || !current.page || current.loading) return;
      const targetIndex = current.index + (direction === "next" ? 1 : -1);
      if (targetIndex < 0 || (direction === "next" && !current.page.truncated)) return;
      const cursor = direction === "next" ? current.page.nextCursor : current.cursors[targetIndex];
      if (direction === "next" && !cursor) {
        setOverride({ ...current, error: "The next findings cursor did not advance." });
        return;
      }
      cancel();
      const request = requestSequence.current;
      const startedEpoch = scopeEpochRef.current;
      const abort = new AbortController();
      controller.current = abort;
      setOverride({ ...current, loading: true, error: null });
      try {
        const names = new Map(Object.entries(model.repositoryNames ?? {}));
        const page = await loadVulnerabilityStatusPage(
          client,
          names,
          current.status,
          cursor,
          { signal: abort.signal },
          stableFilter,
        );
        if (request !== requestSequence.current || scopeEpochRef.current !== startedEpoch) return;
        setOverride((prev) => {
          const base = prev ?? current;
          return {
            ...base,
            index: targetIndex,
            cursors:
              direction === "next" ? [...base.cursors.slice(0, targetIndex), cursor] : base.cursors,
            page,
            loading: false,
          };
        });
      } catch (error) {
        if (request !== requestSequence.current || scopeEpochRef.current !== startedEpoch) return;
        setOverride((prev) => ({
          ...(prev ?? current),
          loading: false,
          error: error instanceof Error ? error.message : "Unable to load findings page.",
        }));
      }
    },
    [cancel, client, model.repositoryNames, stableFilter],
  );

  return { ...state, filter: stableFilter, selectStatus, loadPage };
}
