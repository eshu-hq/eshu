// pages/changedSince/ChangedSinceDeltaTab.tsx
// Tab 1 (Generation Delta): zero-useEffect server-paginated repository delta
// wired to GET /api/v0/freshness/changed-since + bounded generation picker
// wired to GET /api/v0/freshness/generations (#12821).

import { useMemo, useState } from "react";

import { ChangedSinceDeltaPanel } from "./ChangedSinceDeltaPanel";
import { ChangedSinceGenerationsPanel } from "./ChangedSinceGenerationsPanel";
import {
  parseBoundedDeltaOffset,
  parseBoundedGenerationLimit,
  parseBoundedGenerationOffset,
  parseBoundedSampleLimit,
  parseGenerationStatus,
  type ChangedSinceTabId,
} from "./changedSinceTabState";
import {
  CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT,
  GENERATION_LIFECYCLE_DEFAULT_LIMIT,
  loadGenerationLifecycle,
  loadRepositoryChangedSince,
  type ChangedSincePageData,
  type GenerationLifecyclePage,
} from "../../api/changedSince";
import type { EshuApiClient } from "../../api/client";
import type { RepoListItem } from "../../api/repoCatalog";
import { StudioBentoStrip } from "../../components/studio";
import type { DefaultChangedSinceParams } from "../../console/defaultEntity";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import {
  discoverDefaultChangedSinceParams,
  resolveChangedSinceBaseline,
} from "../changedSinceDefault";
import { sampleTotal } from "../ChangedSincePresentation";
import {
  addChangedSinceParam,
  changedSinceFormFromSearch,
  hasChangedSincePriorReference,
  hasChangedSinceRepositoryScope,
  hasChangedSinceUserScope,
  isBoundedChangedSince,
  optionalChangedSinceValue,
  type ChangedSinceFormState,
} from "../changedSinceQuery";
import { ChangedSinceQueryForm } from "../ChangedSinceQueryForm";
import { changedSinceRepositoryLabel } from "../ChangedSinceRepositorySelector";

export interface ChangedSinceDeltaTabProps {
  readonly client?: EshuApiClient;
  readonly onSwitchTab: (tab: ChangedSinceTabId) => void;
  readonly repositories: readonly RepoListItem[];
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

interface LoadedDelta {
  readonly key: string;
  readonly page: ChangedSincePageData;
}

interface LoadedGenerations {
  readonly baseline: DefaultChangedSinceParams | null;
  readonly key: string;
  readonly page: GenerationLifecyclePage;
}

export function ChangedSinceDeltaTab({
  client,
  onSwitchTab,
  repositories,
  searchParams,
  setSearchParams,
}: ChangedSinceDeltaTabProps): React.JSX.Element {
  const baseRequest = changedSinceFormFromSearch(searchParams);
  const request: ChangedSinceFormState =
    baseRequest.mode === "repository" ? baseRequest : { ...baseRequest, mode: "repository" };
  const userScoped = hasChangedSinceUserScope(searchParams);
  const sampleLimit = parseBoundedSampleLimit(searchParams.get("sample_limit"));
  const deltaOffset = parseBoundedDeltaOffset(searchParams.get("offset"));
  const genLimit = parseBoundedGenerationLimit(searchParams.get("gen_limit"));
  const genOffset = parseBoundedGenerationOffset(searchParams.get("gen_offset"));
  const genStatus = parseGenerationStatus(searchParams.get("gen_status"));

  const requestSig = [
    request.repository,
    request.scopeId,
    request.sinceGenerationId,
    request.sinceObservedAt,
    request.sampleLimit,
  ].join("|");
  const [prevRequestSig, setPrevRequestSig] = useState(requestSig);
  const [form, setForm] = useState<ChangedSinceFormState>(() => request);
  const [deltaOffsetHistory, setDeltaOffsetHistory] = useState<readonly number[]>([]);
  const [genOffsetHistory, setGenOffsetHistory] = useState<readonly number[]>([]);
  const [deltaReloadNonce, setDeltaReloadNonce] = useState(0);
  const [genReloadNonce, setGenReloadNonce] = useState(0);

  if (prevRequestSig !== requestSig) {
    setPrevRequestSig(requestSig);
    setForm(request);
    setDeltaOffsetHistory([]);
  }

  const defaultRepositoryKey = useMemo(
    () => JSON.stringify(repositories.map((repository) => repository.id.trim())),
    [repositories],
  );

  const hasLiveClient = client !== undefined;
  const canDiscover = hasLiveClient && !userScoped && repositories.length > 0;
  const canLoadChanges = hasLiveClient && isBoundedChangedSince(request);
  const canLoadGenerations = hasLiveClient && hasChangedSinceRepositoryScope(request);
  const hasPrior = hasChangedSincePriorReference(request);

  useAsyncResource(
    (signal) => {
      if (!client) return Promise.resolve(null);
      return discoverDefaultChangedSinceParams(client, repositories, { signal });
    },
    [client, defaultRepositoryKey],
    {
      enabled: canDiscover,
      fallbackError: "failed to discover default changed-since baseline",
      resetDataOnReload: true,
      onSuccess: (selected) => {
        if (!selected) return;
        const params = new URLSearchParams();
        params.set("mode", "repository");
        params.set("repository", selected.repository);
        params.set("since_generation_id", selected.sinceGenerationId);
        setSearchParams(params, { replace: true });
      },
    },
  );

  const deltaRequestKey = [
    request.repository.trim(),
    request.scopeId.trim(),
    request.sinceGenerationId.trim(),
    request.sinceObservedAt.trim(),
    String(sampleLimit),
    String(deltaOffset),
    String(deltaReloadNonce),
  ].join("|");

  const deltaResource = useAsyncResource<LoadedDelta>(
    async (signal) => {
      if (!client) throw new Error("Live Eshu API connection unavailable.");
      const loaded = await loadRepositoryChangedSince(
        client,
        {
          offset: deltaOffset > 0 ? deltaOffset : undefined,
          repository: optionalChangedSinceValue(request.repository),
          sampleLimit,
          scopeId: optionalChangedSinceValue(request.scopeId),
          sinceGenerationId: optionalChangedSinceValue(request.sinceGenerationId),
          sinceObservedAt: optionalChangedSinceValue(request.sinceObservedAt),
        },
        { signal },
      );
      return { key: deltaRequestKey, page: loaded };
    },
    [client, deltaRequestKey],
    {
      enabled: canLoadChanges,
      fallbackError: "failed to load changed-since data",
      resetDataOnReload: true,
    },
  );

  const generationsRequestKey = [
    request.repository.trim(),
    request.scopeId.trim(),
    genStatus,
    String(genLimit),
    String(genOffset),
    String(genReloadNonce),
  ].join("|");

  const generationsResource = useAsyncResource<LoadedGenerations>(
    async (signal) => {
      if (!client) throw new Error("Live Eshu API connection unavailable.");
      const selector = {
        repository: optionalChangedSinceValue(request.repository),
        scopeId: optionalChangedSinceValue(request.scopeId),
      };
      const loaded = await loadGenerationLifecycle(
        client,
        {
          ...selector,
          limit: genLimit,
          offset: genOffset > 0 ? genOffset : undefined,
          status: optionalChangedSinceValue(genStatus),
        },
        { signal },
      );
      if (hasPrior || genOffset > 0 || genStatus !== "") {
        return { baseline: null, key: generationsRequestKey, page: loaded };
      }
      const baseline = await resolveChangedSinceBaseline(client, selector, loaded, { signal });
      return { baseline, key: generationsRequestKey, page: loaded };
    },
    [client, generationsRequestKey],
    {
      enabled: canLoadGenerations,
      fallbackError: "Repository generation history could not be loaded.",
      resetDataOnReload: true,
      onSuccess: (loaded) => {
        if (hasPrior || genOffset > 0 || genStatus !== "" || !loaded.baseline) return;
        const params = new URLSearchParams();
        params.set("mode", "repository");
        if (request.repository.trim() !== "") {
          params.set("repository", request.repository.trim());
        } else {
          params.set("scope_id", loaded.baseline.scopeId);
        }
        params.set("since_generation_id", loaded.baseline.sinceGenerationId);
        if (sampleLimit !== CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT) {
          params.set("sample_limit", String(sampleLimit));
        }
        if (genLimit !== GENERATION_LIFECYCLE_DEFAULT_LIMIT) {
          params.set("gen_limit", String(genLimit));
        }
        setSearchParams(params, { replace: true });
      },
    },
  );

  const page =
    canLoadChanges && deltaResource.data?.key === deltaRequestKey ? deltaResource.data.page : null;
  const deltaBusy = canLoadChanges && deltaResource.loading;
  const deltaError = canLoadChanges ? (deltaResource.error ?? "") : "";

  const generationsResult =
    canLoadGenerations && generationsResource.data?.key === generationsRequestKey
      ? generationsResource.data
      : null;
  const generations = generationsResult?.page ?? null;
  const generationsBusy = canLoadGenerations && generationsResource.loading;
  const generationsError = canLoadGenerations ? (generationsResource.error ?? "") : "";

  const noRetainedBaseline =
    canLoadGenerations &&
    !hasPrior &&
    genOffset === 0 &&
    genStatus === "" &&
    !generationsBusy &&
    generationsError === "" &&
    generationsResult !== null &&
    generationsResult.baseline === null;

  function submit(): void {
    const params = new URLSearchParams();
    params.set("mode", "repository");
    addChangedSinceParam(params, "repository", form.repository);
    addChangedSinceParam(params, "scope_id", form.scopeId);
    addChangedSinceParam(params, "since_generation_id", form.sinceGenerationId);
    addChangedSinceParam(params, "since_observed_at", form.sinceObservedAt);
    const boundedSampleLimit = parseBoundedSampleLimit(form.sampleLimit);
    if (boundedSampleLimit !== CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT) {
      params.set("sample_limit", String(boundedSampleLimit));
    }
    if (genLimit !== GENERATION_LIFECYCLE_DEFAULT_LIMIT) {
      params.set("gen_limit", String(genLimit));
    }
    if (genStatus !== "") params.set("gen_status", genStatus);
    setDeltaOffsetHistory([]);
    setDeltaReloadNonce((n) => n + 1);
    setSearchParams(params);
  }

  function selectRepository(repository: string): void {
    setDeltaOffsetHistory([]);
    setGenOffsetHistory([]);
    const params = new URLSearchParams();
    params.set("mode", "repository");
    addChangedSinceParam(params, "repository", repository);
    const boundedSampleLimit = parseBoundedSampleLimit(form.sampleLimit);
    if (boundedSampleLimit !== CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT) {
      params.set("sample_limit", String(boundedSampleLimit));
    }
    if (genLimit !== GENERATION_LIFECYCLE_DEFAULT_LIMIT) {
      params.set("gen_limit", String(genLimit));
    }
    setSearchParams(params);
  }

  function selectBaselineFromPicker(generationId: string): void {
    const params = new URLSearchParams(searchParams);
    params.delete("tab");
    params.set("mode", "repository");
    params.set("since_generation_id", generationId);
    params.delete("since_observed_at");
    params.delete("offset");
    setDeltaOffsetHistory([]);
    setSearchParams(params);
  }

  function setDeltaOffset(nextOffset: number): void {
    const params = new URLSearchParams(searchParams);
    params.delete("tab");
    if (nextOffset > 0) params.set("offset", String(nextOffset));
    else params.delete("offset");
    setSearchParams(params);
  }

  function goPrevDeltaPage(): void {
    if (deltaOffsetHistory.length > 0) {
      const nextHistory = [...deltaOffsetHistory];
      const prevOffset = nextHistory.pop() ?? 0;
      setDeltaOffsetHistory(nextHistory);
      setDeltaOffset(prevOffset);
      return;
    }
    const step = page?.sampleLimit || sampleLimit;
    setDeltaOffset(Math.max(0, deltaOffset - step));
  }

  function goNextDeltaPage(): void {
    if (!page || page.nextOffset === null || !page.hasMore) return;
    setDeltaOffsetHistory((prev) => [...prev, deltaOffset]);
    setDeltaOffset(page.nextOffset);
  }

  function updateGenerationPicker(next: {
    readonly limit?: number;
    readonly offset?: number;
    readonly status?: string;
  }): void {
    const params = new URLSearchParams(searchParams);
    params.delete("tab");
    const resolvedLimit = next.limit ?? genLimit;
    const resolvedOffset = next.offset ?? genOffset;
    const resolvedStatus = next.status ?? genStatus;
    if (resolvedLimit !== GENERATION_LIFECYCLE_DEFAULT_LIMIT) {
      params.set("gen_limit", String(resolvedLimit));
    } else {
      params.delete("gen_limit");
    }
    if (resolvedOffset > 0) params.set("gen_offset", String(resolvedOffset));
    else params.delete("gen_offset");
    if (resolvedStatus !== "") params.set("gen_status", resolvedStatus);
    else params.delete("gen_status");
    setSearchParams(params, { replace: true });
  }

  function goPrevGenPage(): void {
    if (genOffsetHistory.length > 0) {
      const nextHistory = [...genOffsetHistory];
      const prevOffset = nextHistory.pop() ?? 0;
      setGenOffsetHistory(nextHistory);
      updateGenerationPicker({ offset: prevOffset });
      return;
    }
    const step = generations?.limit || genLimit;
    updateGenerationPicker({ offset: Math.max(0, genOffset - step) });
  }

  function goNextGenPage(): void {
    if (!generations || generations.nextOffset === null || !generations.hasMore) return;
    setGenOffsetHistory((prev) => [...prev, genOffset]);
    updateGenerationPicker({ offset: generations.nextOffset });
  }

  const categoryCount = page?.categories.length ?? 0;
  const sampleCount =
    page?.categories.reduce((sum, category) => sum + sampleTotal(category), 0) ?? 0;
  const panelScopeLabel = page
    ? changedSinceRepositoryLabel(repositories, page.scopeLabel || request.repository)
    : "No changed-since data loaded";
  const selectedRepositoryId =
    form.repository.trim() !== ""
      ? form.repository
      : request.scopeId.trim() !== "" && page?.mode === "repository"
        ? page.scopeLabel
        : "";

  const deltaPendingSub = deltaError
    ? "failed to load"
    : deltaBusy
      ? "loading"
      : "no baseline loaded";

  return (
    <div className="changed-since-tab-body" data-testid="changed-since-delta-tab">
      <ChangedSinceQueryForm
        busy={deltaBusy}
        form={form}
        hasLiveClient={hasLiveClient}
        onChange={setForm}
        onModeChange={(nextMode) => {
          if (nextMode === "service") onSwitchTab("service");
        }}
        onSelectRepository={selectRepository}
        onSubmit={submit}
        repositories={repositories}
        selectedRepositoryId={selectedRepositoryId}
      />

      {!hasLiveClient ? (
        <p className="inline-state">Live Eshu API connection unavailable.</p>
      ) : null}
      {!isBoundedChangedSince(request) ? (
        <p className="inline-state">
          Choose a repository/scope or service and a baseline to load changed-since evidence.
        </p>
      ) : null}
      {noRetainedBaseline ? (
        <p className="inline-state">
          No retained prior generation is available for this repository.
        </p>
      ) : null}

      <div className="mt">
        <StudioBentoStrip
          ariaLabel="Changed-since delta posture"
          tiles={[
            {
              id: "changed",
              kicker: "Changed",
              sub: page ? "selected retained window" : deltaPendingSub,
              tone: "teal",
              value: page ? fmt(page.changedCount) : "—",
            },
            {
              id: "unchanged",
              kicker: "Unchanged",
              sub: page ? "stable across the selected window" : deltaPendingSub,
              tone: "teal",
              value: page ? fmt(page.unchangedCount) : "—",
            },
            {
              id: "categories",
              kicker: "Categories",
              sub: page ? "bounded endpoint categories" : deltaPendingSub,
              tone: "violet",
              value: page ? fmt(categoryCount) : "—",
            },
            {
              id: "samples",
              kicker: "Samples",
              sub: page ? `${page.sampleLimit} max per verdict` : deltaPendingSub,
              tone: "ember",
              value: page ? fmt(sampleCount) : "—",
            },
          ]}
        />
      </div>

      <div className="changed-since-grid mt">
        <ChangedSinceDeltaPanel
          busy={deltaBusy}
          error={deltaError}
          offset={deltaOffset}
          onNextPage={goNextDeltaPage}
          onPrevPage={goPrevDeltaPage}
          onRetry={() => setDeltaReloadNonce((n) => n + 1)}
          page={page}
          panelScopeLabel={panelScopeLabel}
          repositoryId={request.repository}
        />
        <ChangedSinceGenerationsPanel
          busy={generationsBusy}
          canLoad={canLoadGenerations}
          error={generationsError}
          generations={generations}
          limit={genLimit}
          offset={genOffset}
          onChangeLimit={(nextLimit) => {
            setGenOffsetHistory([]);
            updateGenerationPicker({ limit: nextLimit, offset: 0 });
          }}
          onChangeStatus={(nextStatus) => {
            setGenOffsetHistory([]);
            updateGenerationPicker({ offset: 0, status: nextStatus });
          }}
          onNextPage={goNextGenPage}
          onPrevPage={goPrevGenPage}
          onRetry={() => setGenReloadNonce((n) => n + 1)}
          onSelectBaseline={selectBaselineFromPicker}
          selectedBaselineId={request.sinceGenerationId}
          status={genStatus}
        />
      </div>
    </div>
  );
}
