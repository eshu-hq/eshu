// pages/deadCode/DeadCodeCrossRepoTab.tsx
// Tab 2 (Cross-Repo Liveness): zero-useEffect server-paginated workbench wired
// to POST /api/v0/code/dead-code/cross-repo (#12806).

import { useState, type FormEvent } from "react";

import { DeadCodeCrossRepoFilters, type CrossRepoDraft } from "./DeadCodeCrossRepoFilters";
import { DeadCodeCrossRepoInspector } from "./DeadCodeCrossRepoInspector";
import {
  crossRepoBucketTone,
  DEFAULT_DEAD_CODE_LIMIT,
  formatCsvParam,
  parseBoundedOffset,
  parseCsvParam,
  parseEvidenceDetail,
  parsePositiveLimit,
} from "./deadCodeTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadCrossRepoDeadCode,
  type CrossRepoBucketKey,
  type CrossRepoCandidateRow,
} from "../../api/deadCodeWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";

export interface DeadCodeCrossRepoTabProps {
  readonly client?: EshuApiClient;
  readonly repositoryCatalog?: RepositoryCatalogState;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

type BucketFilter = "all" | CrossRepoBucketKey;

function draftFromParams(params: URLSearchParams, defaultRepoId: string): CrossRepoDraft {
  return {
    consumerRepos: formatCsvParam(parseCsvParam(params.get("consumer_repo_ids"))),
    evidenceDetail: parseEvidenceDetail(params.get("evidence_detail")),
    excludeDecorators: formatCsvParam(parseCsvParam(params.get("exclude_decorated_with"))),
    language: params.get("language")?.trim() ?? "",
    limit: parsePositiveLimit(params.get("limit"), DEFAULT_DEAD_CODE_LIMIT, 500),
    repoId: params.get("repo_id")?.trim() || defaultRepoId,
  };
}

export function DeadCodeCrossRepoTab({
  client,
  repositoryCatalog,
  searchParams,
  setSearchParams,
}: DeadCodeCrossRepoTabProps): React.JSX.Element {
  const canLoad = client !== undefined;
  const defaultRepoId = repositoryCatalog?.repositories[0]?.id ?? "";
  const applied = draftFromParams(searchParams, defaultRepoId);
  const offset = parseBoundedOffset(searchParams.get("offset"));
  const filterSig = [
    applied.repoId,
    applied.consumerRepos,
    applied.language,
    applied.evidenceDetail,
    applied.excludeDecorators,
    String(applied.limit),
  ].join("|");

  const [prevSig, setPrevSig] = useState(filterSig);
  const [draft, setDraft] = useState<CrossRepoDraft>(() => applied);
  const [bucketFilter, setBucketFilter] = useState<BucketFilter>("all");
  const [offsetHistory, setOffsetHistory] = useState<readonly number[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);
  const [selectedId, setSelectedId] = useState<string | null>(null);

  if (prevSig !== filterSig) {
    setPrevSig(filterSig);
    setDraft(applied);
    setOffsetHistory([]);
    setSelectedId(null);
  }

  const consumerRepoIds = parseCsvParam(applied.consumerRepos);
  const excludeDecoratedWith = parseCsvParam(applied.excludeDecorators);
  const hasProducer = applied.repoId.trim().length > 0;

  const res = useAsyncResource(
    (signal) => {
      if (!client) {
        return Promise.reject(new Error("Live Eshu API client unavailable."));
      }
      return loadCrossRepoDeadCode(
        client,
        {
          consumerRepoIds: consumerRepoIds.length > 0 ? consumerRepoIds : undefined,
          evidenceDetail: applied.evidenceDetail,
          excludeDecoratedWith: excludeDecoratedWith.length > 0 ? excludeDecoratedWith : undefined,
          language: applied.language || undefined,
          limit: applied.limit,
          offset: offset > 0 ? offset : undefined,
          repoId: applied.repoId,
        },
        { signal },
      );
    },
    [client, filterSig, offset, retryNonce],
    {
      enabled: canLoad && hasProducer,
      fallbackError: "Failed to load cross-repo dead-code classification.",
      initialLoading: canLoad && hasProducer,
      resetDataOnReload: true,
    },
  );

  function commitParams(nextDraft: CrossRepoDraft, nextOffset: number): void {
    const next = new URLSearchParams(searchParams);
    next.set("tab", "cross-repo");
    const setOrDel = (key: string, val: string): void => {
      const trimmed = val.trim();
      if (trimmed) next.set(key, trimmed);
      else next.delete(key);
    };
    setOrDel("repo_id", nextDraft.repoId);
    setOrDel("consumer_repo_ids", parseCsvParam(nextDraft.consumerRepos).join(","));
    setOrDel("language", nextDraft.language);
    setOrDel("exclude_decorated_with", parseCsvParam(nextDraft.excludeDecorators).join(","));
    if (nextDraft.evidenceDetail === "full") next.set("evidence_detail", "full");
    else next.delete("evidence_detail");
    if (nextDraft.limit !== DEFAULT_DEAD_CODE_LIMIT) next.set("limit", String(nextDraft.limit));
    else next.delete("limit");
    if (nextOffset > 0) next.set("offset", String(nextOffset));
    else next.delete("offset");
    setSearchParams(next, { replace: true });
  }

  function handleApply(event: FormEvent<HTMLFormElement>, repoIdOverride?: string): void {
    event.preventDefault();
    setOffsetHistory([]);
    commitParams(repoIdOverride !== undefined ? { ...draft, repoId: repoIdOverride } : draft, 0);
  }

  function handleReset(): void {
    const cleared: CrossRepoDraft = {
      consumerRepos: "",
      evidenceDetail: "handles",
      excludeDecorators: "",
      language: "",
      limit: DEFAULT_DEAD_CODE_LIMIT,
      repoId: defaultRepoId,
    };
    setDraft(cleared);
    setBucketFilter("all");
    setOffsetHistory([]);
    commitParams(cleared, 0);
  }

  function goPrevPage(): void {
    if (offsetHistory.length > 0) {
      const nextHistory = [...offsetHistory];
      const prevOffset = nextHistory.pop() ?? 0;
      setOffsetHistory(nextHistory);
      commitParams(applied, prevOffset);
    } else {
      commitParams(applied, Math.max(0, offset - applied.limit));
    }
  }

  function goNextPage(): void {
    if (!page || page.nextOffset === null) return;
    setOffsetHistory((prev) => [...prev, offset]);
    commitParams(applied, page.nextOffset);
  }

  const page = res.data;
  const activeRows: readonly CrossRepoCandidateRow[] = page
    ? [...page.buckets.dead, ...page.buckets.liveByConsumer, ...page.buckets.unknown]
    : [];
  const rows: readonly CrossRepoCandidateRow[] = !page
    ? []
    : bucketFilter === "all"
      ? activeRows
      : bucketFilter === "dead"
        ? page.buckets.dead
        : bucketFilter === "live_by_consumer"
          ? page.buckets.liveByConsumer
          : bucketFilter === "unknown"
            ? page.buckets.unknown
            : page.buckets.suppressed;

  const selected = rows.find((row) => row.entityId === selectedId) ?? null;

  return (
    <div className="dead-code-tab-body" data-testid="dead-code-cross-repo-tab">
      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}

      <StudioBentoStrip
        ariaLabel="Cross-repo liveness posture"
        tiles={[
          {
            id: "dead",
            kicker: "Cross-repo dead",
            sub: "no visible consumer evidence",
            tone: "crit",
            value: page ? page.bucketCounts.dead : "—",
          },
          {
            id: "live",
            kicker: "Live by consumer",
            sub: "proven active cross-repo",
            tone: "teal",
            value: page ? page.bucketCounts.liveByConsumer : "—",
          },
          {
            id: "unknown",
            kicker: "Unknown / needs evidence",
            sub: "hidden, ambiguous, or incomplete",
            tone: "ember",
            value: page ? page.bucketCounts.unknown : "—",
          },
          {
            id: "suppressed",
            kicker: "Suppressed roots",
            sub: page?.bucketCounts.suppressedTruncated
              ? "capped at suppressed_limit"
              : "modeled roots",
            tone: "violet",
            value: page
              ? `${page.bucketCounts.suppressed}${page.bucketCounts.suppressedTruncated ? "+" : ""}`
              : "—",
          },
        ]}
      />

      <DeadCodeCrossRepoFilters
        draft={draft}
        loading={res.loading}
        onApply={handleApply}
        onChange={(patch) => setDraft((prev) => ({ ...prev, ...patch }))}
        onReset={handleReset}
        repositoryCatalog={repositoryCatalog}
      />

      {page?.consumerCoverage ? (
        <div
          className={`dead-code-coverage-banner${page.consumerCoverage.complete ? "" : " warn"}`}
          data-testid="dead-code-consumer-coverage"
          role="status"
        >
          <div className="dead-code-badge-row">
            <Badge tone={page.consumerCoverage.complete ? "teal" : "warn"}>
              {page.consumerCoverage.complete
                ? "Consumer coverage complete"
                : "Consumer coverage incomplete"}
            </Badge>
            {page.consumerCoverage.retryable ? (
              <Badge tone="neutral">retryable snapshot gap</Badge>
            ) : null}
          </div>
          {page.consumerCoverage.coverageSummary ? (
            <p className="t-mut dead-code-subcell" style={{ margin: 0 }}>
              {page.consumerCoverage.coverageSummary}
            </p>
          ) : null}
          {page.consumerCoverage.incomplete.length > 0 ? (
            <ul className="dead-code-evidence-list">
              {page.consumerCoverage.incomplete.map((gap) => (
                <li className="dead-code-evidence-item" key={gap.repositoryId}>
                  <div className="dead-code-badge-row">
                    <span className="mono">{gap.repositoryId}</span>
                    <Badge tone="warn">{gap.state}</Badge>
                  </div>
                  {gap.reason ? (
                    <span className="t-mut dead-code-subcell">{gap.reason}</span>
                  ) : null}
                  {gap.nextStep ? (
                    <span className="t-mut dead-code-subcell">Next step: {gap.nextStep}</span>
                  ) : null}
                </li>
              ))}
            </ul>
          ) : null}
        </div>
      ) : null}

      <div aria-label="Cross-repo bucket filter" className="seg">
        {(
          [
            ["all", `All active (${activeRows.length})`],
            ["dead", `Dead (${page?.bucketCounts.dead ?? 0})`],
            ["live_by_consumer", `Live (${page?.bucketCounts.liveByConsumer ?? 0})`],
            ["unknown", `Unknown (${page?.bucketCounts.unknown ?? 0})`],
            ["suppressed", `Suppressed (${page?.bucketCounts.suppressed ?? 0})`],
          ] as const
        ).map(([id, label]) => (
          <button
            aria-pressed={bucketFilter === id}
            className={bucketFilter === id ? "active" : ""}
            key={id}
            onClick={() => {
              setBucketFilter(id);
              setSelectedId(null);
            }}
            type="button"
          >
            {label}
          </button>
        ))}
      </div>

      <div className={selected ? "dead-code-split" : undefined}>
        <div data-testid="dead-code-cross-repo-panel">
          <Panel
            action={page ? <TruthChip level={uiTruth(page.truth.level)} /> : undefined}
            className="flush"
            sub={
              page
                ? `POST /api/v0/code/dead-code/cross-repo · producer ${page.repoId} · ${page.evidenceDetail} mode`
                : "POST /api/v0/code/dead-code/cross-repo"
            }
            title="Cross-repo liveness candidates"
          >
            {res.error !== null ? (
              <div className="dead-code-error-pad">
                <div className="dead-code-error-bar" role="alert">
                  <span>{res.error}</span>
                  <button
                    className="btn-ghost"
                    onClick={() => setRetryNonce((n) => n + 1)}
                    type="button"
                  >
                    Retry
                  </button>
                </div>
              </div>
            ) : null}

            {!hasProducer ? (
              <p className="empty">
                Select a producer repository to classify cross-repo dead-code candidates.
              </p>
            ) : res.loading && rows.length === 0 && res.error === null ? (
              <div className="conn-state compact" role="status">
                <div aria-hidden className="conn-spinner" />
                <p>Classifying cross-repo consumer evidence…</p>
              </div>
            ) : (
              <div className="table-scroll">
                <table className="tbl dead-code-table">
                  <thead>
                    <tr>
                      <th>Symbol</th>
                      <th>Classification</th>
                      <th>Confidence</th>
                      <th>Consumer evidence</th>
                      <th>Language</th>
                      <th>Location</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((row) => {
                      const isSelected = row.entityId === selectedId;
                      return (
                        <tr className={isSelected ? "selected" : undefined} key={row.entityId}>
                          <td className="t-name">
                            <button
                              aria-pressed={isSelected}
                              className="dead-code-row-btn"
                              onClick={() => setSelectedId(isSelected ? null : row.entityId)}
                              type="button"
                            >
                              <span className="mono">{row.name}</span>
                              <span className="t-mut dead-code-subcell">
                                {row.labels[0] ?? "Symbol"}
                              </span>
                            </button>
                          </td>
                          <td>
                            <div className="dead-code-badge-row">
                              <Badge tone={crossRepoBucketTone(row.bucket)}>
                                {row.classification}
                              </Badge>
                              {row.testOnlyConsumers ? <Badge tone="warn">test-only</Badge> : null}
                            </div>
                          </td>
                          <td className="mono">{row.confidenceLabel || "—"}</td>
                          <td>
                            <div className="dead-code-badge-row">
                              <span className="mono dead-code-subcell">
                                {row.consumerEvidenceSource === "repository_boundary"
                                  ? `boundary (${page?.boundaryConsumerEvidenceCount ?? 0})`
                                  : `${row.consumerEvidenceCount} items`}
                              </span>
                              {row.hiddenConsumerEvidenceCount > 0 ? (
                                <Badge tone="violet">
                                  +{row.hiddenConsumerEvidenceCount} hidden
                                </Badge>
                              ) : null}
                            </div>
                          </td>
                          <td className="mono">{row.language || "—"}</td>
                          <td className="mono t-mut dead-code-subcell">
                            {row.filePath
                              ? `${row.filePath}${row.startLine ? `:${row.startLine}` : ""}`
                              : "—"}
                          </td>
                        </tr>
                      );
                    })}
                    {rows.length === 0 && !res.loading ? (
                      <tr>
                        <td className="empty" colSpan={6}>
                          No cross-repo dead-code candidates matched the active filters.
                        </td>
                      </tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
            )}

            {page && (page.hasMore || offset > 0) ? (
              <div className="pager-row">
                <span className="t-mut dead-code-subcell">
                  Offset {offset} · showing {activeRows.length} active (limit {page.limit})
                </span>
                <button
                  className="btn-ghost"
                  disabled={offset <= 0 || res.loading}
                  onClick={goPrevPage}
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn-ghost"
                  disabled={!page.hasMore || page.nextOffset === null || res.loading}
                  onClick={goNextPage}
                  type="button"
                >
                  Next
                </button>
              </div>
            ) : null}
          </Panel>
        </div>

        {selected && page ? (
          <DeadCodeCrossRepoInspector
            boundaryEvidence={page.boundaryConsumerEvidence}
            evidenceDetail={page.evidenceDetail}
            evidenceDetailDrilldown={page.evidenceDetailDrilldown}
            onClose={() => setSelectedId(null)}
            onRequestFullEvidence={() => {
              const nextDraft: CrossRepoDraft = { ...applied, evidenceDetail: "full" };
              setDraft(nextDraft);
              commitParams(nextDraft, offset);
            }}
            row={selected}
          />
        ) : null}
      </div>
    </div>
  );
}
