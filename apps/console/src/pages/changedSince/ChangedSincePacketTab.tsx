// pages/changedSince/ChangedSincePacketTab.tsx
// Tab 3 (Packet Comparison): lazy, zero-useEffect evidence packet comparison
// preserving buildEvidencePacketComparison and ChangedSincePacketComparison
// with server pagination and Retry recovery (#12821).

import { useMemo, useState } from "react";

import { parseBoundedDeltaOffset, parseBoundedSampleLimit } from "./changedSinceTabState";
import { RouterSafeLink } from "./RouterSafeLink";
import {
  CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT,
  loadRepositoryChangedSince,
  loadServiceChangedSince,
  type ChangedSincePageData,
} from "../../api/changedSince";
import type { EshuApiClient } from "../../api/client";
import {
  buildEvidencePacketComparison,
  type EvidencePacketComparison,
  type EvidencePacketDeltaVerdict,
} from "../../api/evidencePacketDelta";
import type { RepoListItem } from "../../api/repoCatalog";
import { FreshDot, Panel, TruthChip } from "../../components/atoms";
import { fmt, uiFresh, uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { discoverDefaultChangedSinceParams } from "../changedSinceDefault";
import { ChangedSincePacketComparison } from "../ChangedSincePacketComparison";
import {
  ChangedSinceTruncationBanner,
  generationPair,
  impactLink,
} from "../ChangedSincePresentation";
import {
  addChangedSinceParam,
  changedSinceFormFromSearch,
  hasChangedSinceUserScope,
  isBoundedChangedSince,
  optionalChangedSinceValue,
  type ChangedSinceFormState,
} from "../changedSinceQuery";
import { ChangedSinceQueryForm } from "../ChangedSinceQueryForm";
import { changedSinceRepositoryLabel } from "../ChangedSinceRepositorySelector";

export interface ChangedSincePacketTabProps {
  readonly client?: EshuApiClient;
  readonly repositories: readonly RepoListItem[];
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

type VerdictFilter = "all" | EvidencePacketDeltaVerdict;

const VERDICT_FILTER_OPTIONS: readonly { readonly label: string; readonly value: VerdictFilter }[] =
  [
    { label: "All verdicts", value: "all" },
    { label: "Added", value: "added" },
    { label: "Changed", value: "changed" },
    { label: "Removed", value: "removed" },
    { label: "Stale", value: "stale" },
    { label: "Unchanged", value: "unchanged" },
  ];

interface LoadedPacketDelta {
  readonly key: string;
  readonly page: ChangedSincePageData;
}

export function ChangedSincePacketTab({
  client,
  repositories,
  searchParams,
  setSearchParams,
}: ChangedSincePacketTabProps): React.JSX.Element {
  const request = changedSinceFormFromSearch(searchParams);
  const userScoped = hasChangedSinceUserScope(searchParams);
  const sampleLimit = parseBoundedSampleLimit(searchParams.get("sample_limit"));
  const offset = parseBoundedDeltaOffset(searchParams.get("offset"));

  const requestSig = [
    request.mode,
    request.repository,
    request.scopeId,
    request.serviceId,
    request.sinceGenerationId,
    request.sinceObservedAt,
    request.sampleLimit,
  ].join("|");
  const [prevRequestSig, setPrevRequestSig] = useState(requestSig);
  const [form, setForm] = useState<ChangedSinceFormState>(() => request);
  const [verdictFilter, setVerdictFilter] = useState<VerdictFilter>("all");
  const [offsetHistory, setOffsetHistory] = useState<readonly number[]>([]);
  const [reloadNonce, setReloadNonce] = useState(0);

  if (prevRequestSig !== requestSig) {
    setPrevRequestSig(requestSig);
    setForm(request);
    setOffsetHistory([]);
  }

  const defaultRepositoryKey = useMemo(
    () => JSON.stringify(repositories.map((repository) => repository.id.trim())),
    [repositories],
  );

  const hasLiveClient = client !== undefined;
  const canDiscover =
    hasLiveClient && request.mode === "repository" && !userScoped && repositories.length > 0;
  const canLoad = hasLiveClient && isBoundedChangedSince(request);

  useAsyncResource(
    (signal) => {
      if (!client) return Promise.resolve(null);
      return discoverDefaultChangedSinceParams(client, repositories, { signal });
    },
    [client, defaultRepositoryKey],
    {
      enabled: canDiscover,
      fallbackError: "failed to discover default packet comparison baseline",
      resetDataOnReload: true,
      onSuccess: (selected) => {
        if (!selected) return;
        const params = new URLSearchParams();
        params.set("tab", "packet");
        params.set("mode", "repository");
        params.set("repository", selected.repository);
        params.set("since_generation_id", selected.sinceGenerationId);
        setSearchParams(params, { replace: true });
      },
    },
  );

  const packetRequestKey = [
    request.mode,
    request.repository.trim(),
    request.scopeId.trim(),
    request.serviceId.trim(),
    request.sinceGenerationId.trim(),
    request.sinceObservedAt.trim(),
    String(sampleLimit),
    String(offset),
    String(reloadNonce),
  ].join("|");

  const resource = useAsyncResource<LoadedPacketDelta>(
    async (signal) => {
      if (!client) throw new Error("Live Eshu API connection unavailable.");
      const loaded =
        request.mode === "service"
          ? await loadServiceChangedSince(
              client,
              {
                offset: offset > 0 ? offset : undefined,
                sampleLimit,
                scopeId: optionalChangedSinceValue(request.scopeId),
                serviceId: request.serviceId.trim(),
                sinceGenerationId: request.sinceGenerationId.trim(),
              },
              { signal },
            )
          : await loadRepositoryChangedSince(
              client,
              {
                offset: offset > 0 ? offset : undefined,
                repository: optionalChangedSinceValue(request.repository),
                sampleLimit,
                scopeId: optionalChangedSinceValue(request.scopeId),
                sinceGenerationId: optionalChangedSinceValue(request.sinceGenerationId),
                sinceObservedAt: optionalChangedSinceValue(request.sinceObservedAt),
              },
              { signal },
            );
      return { key: packetRequestKey, page: loaded };
    },
    [client, packetRequestKey],
    {
      enabled: canLoad,
      fallbackError: "failed to load packet comparison data",
      resetDataOnReload: true,
    },
  );

  const page = canLoad && resource.data?.key === packetRequestKey ? resource.data.page : null;
  const busy = canLoad && resource.loading;
  const error = canLoad ? (resource.error ?? "") : "";

  function submit(): void {
    const params = new URLSearchParams();
    params.set("tab", "packet");
    params.set("mode", form.mode);
    if (form.mode === "service") {
      addChangedSinceParam(params, "service_id", form.serviceId);
      addChangedSinceParam(params, "scope_id", form.scopeId);
      addChangedSinceParam(params, "since_generation_id", form.sinceGenerationId);
    } else {
      addChangedSinceParam(params, "repository", form.repository);
      addChangedSinceParam(params, "scope_id", form.scopeId);
      addChangedSinceParam(params, "since_generation_id", form.sinceGenerationId);
      addChangedSinceParam(params, "since_observed_at", form.sinceObservedAt);
    }
    const boundedSampleLimit = parseBoundedSampleLimit(form.sampleLimit);
    if (boundedSampleLimit !== CHANGED_SINCE_DEFAULT_SAMPLE_LIMIT) {
      params.set("sample_limit", String(boundedSampleLimit));
    }
    setOffsetHistory([]);
    setReloadNonce((n) => n + 1);
    setSearchParams(params);
  }

  function selectRepository(repository: string): void {
    setForm((current) => ({ ...current, mode: "repository", repository, scopeId: "" }));
  }

  function setPageOffset(nextOffset: number): void {
    const params = new URLSearchParams(searchParams);
    params.set("tab", "packet");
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
    const step = page?.sampleLimit || sampleLimit;
    setPageOffset(Math.max(0, offset - step));
  }

  function goNextPage(): void {
    if (!page || page.nextOffset === null || !page.hasMore) return;
    setOffsetHistory((prev) => [...prev, offset]);
    setPageOffset(page.nextOffset);
  }

  const comparison =
    page && !page.unavailable
      ? filterComparison(buildEvidencePacketComparison(page), verdictFilter)
      : null;
  const panelScopeLabel = page
    ? page.mode === "repository"
      ? changedSinceRepositoryLabel(repositories, page.scopeLabel || request.repository)
      : page.scopeLabel || page.scopeId || "selected service"
    : "No packet comparison loaded";
  const selectedRepositoryId =
    form.repository.trim() !== ""
      ? form.repository
      : request.scopeId.trim() !== "" && page?.mode === "repository"
        ? page.scopeLabel
        : "";
  const impactHref = page ? impactLink(page) : "";

  return (
    <div className="changed-since-tab-body" data-testid="changed-since-packet-tab">
      <ChangedSinceQueryForm
        busy={busy}
        form={form}
        hasLiveClient={hasLiveClient}
        onChange={setForm}
        onSelectRepository={selectRepository}
        onSubmit={submit}
        repositories={repositories}
        selectedRepositoryId={selectedRepositoryId}
        showScopeIdInput={form.mode === "service"}
        submitLabel="Compare packet"
      />

      {!hasLiveClient ? (
        <p className="inline-state">Live Eshu API connection unavailable.</p>
      ) : null}
      {!isBoundedChangedSince(request) ? (
        <p className="inline-state">
          Choose a repository/scope or service and a baseline to compare evidence packets.
        </p>
      ) : null}

      <Panel
        className="mt"
        title="Packet comparison"
        sub={panelScopeLabel}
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
        ) : null}

        {page?.unavailable ? (
          <div className="changed-since-unavailable">
            <strong>Changed-since data unavailable</strong>
            <span className={page.unavailableReason ? "mono" : undefined}>
              {page.unavailableReason || page.truth.freshness.detail?.trim() || "unavailable"}
            </span>
          </div>
        ) : null}

        {page && !page.unavailable && comparison ? (
          <>
            <div className="changed-since-summary">
              <span className="mono">{generationPair(page)}</span>
              <RouterSafeLink
                className="btn-ghost"
                to={impactHref}
                aria-label={page.mode === "service" ? "Open service impact" : "Open blast radius"}
              >
                {page.mode === "service" ? "Service impact" : "Blast radius"}
              </RouterSafeLink>
            </div>

            <ChangedSinceTruncationBanner page={page} />

            <div className="changed-since-filter-pills" aria-label="Filter packet verdicts">
              {VERDICT_FILTER_OPTIONS.map((option) => (
                <button
                  className={verdictFilter === option.value ? "btn-ghost active" : "btn-ghost"}
                  key={option.value}
                  onClick={() => setVerdictFilter(option.value)}
                  type="button"
                >
                  {option.label}
                </button>
              ))}
            </div>

            <ChangedSincePacketComparison comparison={comparison} />

            {page.hasMore || offset > 0 ? (
              <nav aria-label="Packet comparison pagination" className="pager-row">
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
            {busy ? "Loading evidence packet comparison..." : "No changed-since data loaded."}
          </p>
        ) : null}
      </Panel>
    </div>
  );
}

function filterComparison(
  comparison: EvidencePacketComparison,
  verdict: VerdictFilter,
): EvidencePacketComparison {
  if (verdict === "all") return comparison;
  return {
    ...comparison,
    groups: comparison.groups.map((group) => ({
      ...group,
      hops: group.hops.filter((hop) => hop.verdict === verdict),
    })),
  };
}
