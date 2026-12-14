// pages/changedSince/ChangedSinceServiceTab.tsx
// Tab 2 (Service Changes): lazy, zero-useEffect server-paginated service delta
// wired to GET /api/v0/freshness/services/changed-since (#12821).

import { useState } from "react";

import {
  extractAmbiguousScopeIds,
  parseBoundedDeltaOffset,
  type ChangedSinceTabId,
} from "./changedSinceTabState";
import { RouterSafeLink } from "./RouterSafeLink";
import { loadServiceChangedSince, type ChangedSincePageData } from "../../api/changedSince";
import type { EshuApiClient } from "../../api/client";
import type { RepoListItem } from "../../api/repoCatalog";
import { FreshDot, Panel, StatTile, TruthChip } from "../../components/atoms";
import { fmt, uiFresh, uiTruth, type ServiceRow } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import {
  ChangedSinceCategoryRows,
  ChangedSinceTruncationBanner,
  generationPair,
  impactLink,
  sampleTotal,
} from "../ChangedSincePresentation";
import {
  addChangedSinceParam,
  changedSinceDefaultLimit,
  changedSinceFormFromSearch,
  isBoundedChangedSince,
  optionalChangedSinceValue,
  parseChangedSinceLimit,
  type ChangedSinceFormState,
} from "../changedSinceQuery";
import { ChangedSinceQueryForm } from "../ChangedSinceQueryForm";

export interface ChangedSinceServiceTabProps {
  readonly client?: EshuApiClient;
  readonly onSwitchTab: (tab: ChangedSinceTabId) => void;
  readonly repositories: readonly RepoListItem[];
  readonly searchParams: URLSearchParams;
  readonly services: readonly ServiceRow[];
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

interface LoadedServiceDelta {
  readonly key: string;
  readonly page: ChangedSincePageData;
}

export function ChangedSinceServiceTab({
  client,
  onSwitchTab,
  repositories,
  searchParams,
  services,
  setSearchParams,
}: ChangedSinceServiceTabProps): React.JSX.Element {
  const baseRequest = changedSinceFormFromSearch(searchParams);
  const request: ChangedSinceFormState = { ...baseRequest, mode: "service" };
  const offset = parseBoundedDeltaOffset(searchParams.get("offset"));

  const requestSig = [
    request.serviceId,
    request.scopeId,
    request.sinceGenerationId,
    request.sampleLimit,
  ].join("|");
  const [prevRequestSig, setPrevRequestSig] = useState(requestSig);
  const [form, setForm] = useState<ChangedSinceFormState>(() => request);
  const [selectedCategory, setSelectedCategory] = useState("all");
  const [offsetHistory, setOffsetHistory] = useState<readonly number[]>([]);
  const [reloadNonce, setReloadNonce] = useState(0);
  const [ambiguousScopeIds, setAmbiguousScopeIds] = useState<readonly string[]>([]);

  if (prevRequestSig !== requestSig) {
    setPrevRequestSig(requestSig);
    setForm(request);
    setSelectedCategory("all");
    setOffsetHistory([]);
    setAmbiguousScopeIds([]);
  }

  const hasLiveClient = client !== undefined;
  const canLoad = hasLiveClient && isBoundedChangedSince(request);
  const serviceRequestKey = [
    request.serviceId.trim(),
    request.scopeId.trim(),
    request.sinceGenerationId.trim(),
    request.sampleLimit.trim(),
    String(offset),
    String(reloadNonce),
  ].join("|");

  const resource = useAsyncResource<LoadedServiceDelta>(
    async (signal) => {
      if (!client) throw new Error("Live Eshu API connection unavailable.");
      try {
        const loaded = await loadServiceChangedSince(
          client,
          {
            offset: offset > 0 ? offset : undefined,
            sampleLimit: parseChangedSinceLimit(request.sampleLimit),
            scopeId: optionalChangedSinceValue(request.scopeId),
            serviceId: request.serviceId.trim(),
            sinceGenerationId: request.sinceGenerationId.trim(),
          },
          { signal },
        );
        setAmbiguousScopeIds([]);
        return { key: serviceRequestKey, page: loaded };
      } catch (err: unknown) {
        setAmbiguousScopeIds(extractAmbiguousScopeIds(err));
        throw err;
      }
    },
    [client, serviceRequestKey],
    {
      enabled: canLoad,
      fallbackError: "failed to load service changed-since data",
      resetDataOnReload: true,
    },
  );

  const page = canLoad && resource.data?.key === serviceRequestKey ? resource.data.page : null;
  const busy = canLoad && resource.loading;
  const error = canLoad ? (resource.error ?? "") : "";

  function submit(scopeOverride?: string): void {
    const params = new URLSearchParams();
    params.set("tab", "service");
    params.set("mode", "service");
    addChangedSinceParam(params, "service_id", form.serviceId);
    addChangedSinceParam(params, "scope_id", scopeOverride ?? form.scopeId);
    addChangedSinceParam(params, "since_generation_id", form.sinceGenerationId);
    if (form.sampleLimit.trim() !== "" && form.sampleLimit.trim() !== changedSinceDefaultLimit) {
      params.set("sample_limit", form.sampleLimit.trim());
    }
    setOffsetHistory([]);
    setAmbiguousScopeIds([]);
    setReloadNonce((n) => n + 1);
    setSearchParams(params);
  }

  function setPageOffset(nextOffset: number): void {
    const params = new URLSearchParams(searchParams);
    params.set("tab", "service");
    params.set("mode", "service");
    if (nextOffset > 0) params.set("offset", String(nextOffset));
    else params.delete("offset");
    setSearchParams(params);
  }

  function goPrevPage(): void {
    if (offsetHistory.length > 0) {
      const nextHistory = [...offsetHistory];
      const prevOffset = nextHistory.pop() ?? 0;
      setOffsetHistory(nextHistory);
      setPageOffset(prevOffset);
      return;
    }
    const step = page?.sampleLimit || parseChangedSinceLimit(request.sampleLimit) || 25;
    setPageOffset(Math.max(0, offset - step));
  }

  function goNextPage(): void {
    if (!page || page.nextOffset === null || !page.hasMore) return;
    setOffsetHistory((prev) => [...prev, offset]);
    setPageOffset(page.nextOffset);
  }

  const allCategories = page?.categories ?? [];
  const categoryNames = allCategories
    .map((category) => category.category)
    .filter((name) => name.length > 0);
  const visibleCategories =
    selectedCategory === "all"
      ? allCategories
      : allCategories.filter((category) => category.category === selectedCategory);
  const sampleCount = visibleCategories.reduce((sum, category) => sum + sampleTotal(category), 0);
  const impactHref = page ? impactLink(page) : "";

  return (
    <div className="changed-since-tab-body" data-testid="changed-since-service-tab">
      <ChangedSinceQueryForm
        busy={busy}
        form={form}
        hasLiveClient={hasLiveClient}
        onChange={setForm}
        onModeChange={(nextMode) => {
          if (nextMode === "repository") {
            onSwitchTab("delta");
          }
        }}
        onSelectRepository={() => undefined}
        onSubmit={() => submit()}
        repositories={repositories}
        selectedRepositoryId=""
        services={services}
        showScopeIdInput
      />

      {!hasLiveClient ? (
        <p className="inline-state">Live Eshu API connection unavailable.</p>
      ) : null}
      {!isBoundedChangedSince(request) ? (
        <p className="inline-state">
          Enter a service ID and prior service generation ID to load service evidence changes.
        </p>
      ) : null}

      <div className="grid g-4 mt">
        <StatTile
          label="Changed"
          value={fmt(page?.changedCount ?? 0)}
          color="var(--teal)"
          sub={page ? "selected service lineage window" : "no service baseline loaded"}
        />
        <StatTile
          label="Unchanged"
          value={fmt(page?.unchangedCount ?? 0)}
          color="var(--blue)"
          sub="stable service evidence snapshots"
        />
        <StatTile
          label="Evidence families"
          value={fmt(visibleCategories.length)}
          color="var(--violet)"
          sub={
            selectedCategory === "all"
              ? "bounded service families"
              : `filtered: ${selectedCategory}`
          }
        />
        <StatTile
          label="Samples"
          value={fmt(sampleCount)}
          color="var(--ember)"
          sub={page ? `${page.sampleLimit} max per verdict` : "not loaded"}
        />
      </div>

      <Panel
        className="mt"
        title="Service delta evidence"
        sub={
          page ? page.scopeLabel || page.scopeId || "selected service" : "No service delta loaded"
        }
        action={
          page ? (
            <span className="panel-action-stack">
              <TruthChip level={uiTruth(page.truth.level)} />
              <FreshDot state={uiFresh(page.truth.freshness.state)} />
            </span>
          ) : null
        }
      >
        {error ? (
          <div className="changed-since-error-stack">
            <div className="changed-since-error-bar" role="alert">
              <span>{error}</span>
              <button
                className="btn-ghost"
                onClick={() => setReloadNonce((n) => n + 1)}
                type="button"
              >
                Retry
              </button>
            </div>
            {ambiguousScopeIds.length > 0 ? (
              <div
                className="changed-since-ambiguous-scopes"
                aria-label="Admitted ingestion scopes"
              >
                <span className="t-mut">Select an ingestion scope to disambiguate:</span>
                <div className="changed-since-filter-pills">
                  {ambiguousScopeIds.map((scopeId) => (
                    <button
                      className="btn-ghost mono"
                      key={scopeId}
                      onClick={() => {
                        setForm((current) => ({ ...current, scopeId }));
                        submit(scopeId);
                      }}
                      type="button"
                    >
                      {scopeId}
                    </button>
                  ))}
                </div>
              </div>
            ) : null}
          </div>
        ) : null}

        {page?.unavailable ? (
          <div className="changed-since-unavailable">
            <strong>Changed-since data unavailable</strong>
            <span className="mono">{page.unavailableReason || "no_active_generation"}</span>
          </div>
        ) : null}

        {page && !page.unavailable ? (
          <>
            <div className="changed-since-summary">
              <span className="mono">{generationPair(page)}</span>
              <RouterSafeLink
                className="btn-ghost"
                to={impactHref}
                aria-label="Open service impact"
              >
                Service impact
              </RouterSafeLink>
            </div>

            <ChangedSinceTruncationBanner page={page} />

            {categoryNames.length > 1 ? (
              <div className="changed-since-filter-pills" aria-label="Filter evidence families">
                <button
                  className={selectedCategory === "all" ? "btn-ghost active" : "btn-ghost"}
                  onClick={() => setSelectedCategory("all")}
                  type="button"
                >
                  All ({categoryNames.length})
                </button>
                {categoryNames.map((name) => (
                  <button
                    className={selectedCategory === name ? "btn-ghost active" : "btn-ghost"}
                    key={name}
                    onClick={() => setSelectedCategory(name)}
                    type="button"
                  >
                    {name}
                  </button>
                ))}
              </div>
            ) : null}

            <div className="table-scroll" tabIndex={0}>
              <table className="tbl wide" data-testid="changed-since-service-table">
                <thead>
                  <tr>
                    <th>Category</th>
                    <th>Counts</th>
                    <th>Evidence samples</th>
                  </tr>
                </thead>
                <tbody>
                  <ChangedSinceCategoryRows categories={visibleCategories} />
                </tbody>
              </table>
            </div>

            {page.hasMore || offset > 0 ? (
              <nav aria-label="Service changes pagination" className="pager-row">
                <span className="t-mut changed-since-pager-meta">
                  Offset {fmt(offset)} · limit {fmt(page.sampleLimit)}
                  {page.pagination && page.pagination.totalPages > 0
                    ? ` · page ${fmt(page.pagination.currentPage)} of ${fmt(page.pagination.totalPages)}`
                    : ""}
                </span>
                <button
                  className="btn-ghost"
                  disabled={offset <= 0 || busy}
                  onClick={goPrevPage}
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn-ghost"
                  disabled={!page.hasMore || page.nextOffset === null || busy}
                  onClick={goNextPage}
                  type="button"
                >
                  Next
                </button>
              </nav>
            ) : null}
          </>
        ) : null}

        {!page && !error ? (
          <p className="empty">
            {busy ? "Loading service changed-since evidence..." : "No service delta loaded."}
          </p>
        ) : null}
      </Panel>
    </div>
  );
}
