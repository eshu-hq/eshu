// pages/deadCode/DeadCodeInvestigationTab.tsx
// Tab 3 (Investigation Packet): zero-useEffect server-paginated workbench wired
// to POST /api/v0/code/dead-code/investigate (#12806).

import { useMemo, useState, type FormEvent } from "react";

import { DeadCodeInvestigationInspector } from "./DeadCodeInvestigationInspector";
import { DeadCodeInvestigationPolicyPanel } from "./DeadCodeInvestigationPolicyPanel";
import {
  buildDeadCodeTabSearch,
  DEFAULT_DEAD_CODE_LIMIT,
  formatCsvParam,
  investigationBucketTone,
  parseCsvParam,
  parseInvestigationOffset,
  parsePositiveLimit,
} from "./deadCodeTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadDeadCodeInvestigation,
  type InvestigationBucketKey,
  type InvestigationCandidateRow,
} from "../../api/deadCodeWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import {
  buildRepoPickerOptions,
  resolveExactEntityValue,
  StudioBentoStrip,
  StudioEntityPicker,
} from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";

export interface DeadCodeInvestigationTabProps {
  readonly client?: EshuApiClient;
  readonly repositoryCatalog?: RepositoryCatalogState;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

interface InvestigationDraft {
  readonly excludeDecorators: string;
  readonly language: string;
  readonly limit: number;
  readonly repoId: string;
}

type InvestigationBucketFilter = "all" | InvestigationBucketKey;

function draftFromParams(params: URLSearchParams): InvestigationDraft {
  return {
    excludeDecorators: formatCsvParam(parseCsvParam(params.get("exclude_decorated_with"))),
    language: params.get("language")?.trim() ?? "",
    limit: parsePositiveLimit(params.get("limit"), DEFAULT_DEAD_CODE_LIMIT, 500),
    repoId: params.get("repo_id")?.trim() ?? "",
  };
}

export function DeadCodeInvestigationTab({
  client,
  repositoryCatalog,
  searchParams,
  setSearchParams,
}: DeadCodeInvestigationTabProps): React.JSX.Element {
  const canLoad = client !== undefined;
  const applied = draftFromParams(searchParams);
  const offset = parseInvestigationOffset(searchParams.get("offset"));
  const filterSig = [
    applied.repoId,
    applied.language,
    applied.excludeDecorators,
    String(applied.limit),
  ].join("|");

  const [prevSig, setPrevSig] = useState(filterSig);
  const [draft, setDraft] = useState<InvestigationDraft>(() => applied);
  const [repoQuery, setRepoQuery] = useState("");
  const [bucketFilter, setBucketFilter] = useState<InvestigationBucketFilter>("all");
  const [offsetHistory, setOffsetHistory] = useState<readonly number[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const repoOptions = useMemo(
    () => buildRepoPickerOptions(repositoryCatalog?.repositories ?? []),
    [repositoryCatalog?.repositories],
  );

  if (prevSig !== filterSig) {
    setPrevSig(filterSig);
    setDraft(applied);
    setRepoQuery("");
    setOffsetHistory([]);
    setSelectedId(null);
  }

  const excludeDecoratedWith = parseCsvParam(applied.excludeDecorators);

  const res = useAsyncResource(
    (signal) => {
      if (!client) {
        return Promise.reject(new Error("Live Eshu API client unavailable."));
      }
      return loadDeadCodeInvestigation(
        client,
        {
          excludeDecoratedWith: excludeDecoratedWith.length > 0 ? excludeDecoratedWith : undefined,
          language: applied.language || undefined,
          limit: applied.limit,
          offset: offset > 0 ? offset : undefined,
          repoId: applied.repoId || undefined,
        },
        { signal },
      );
    },
    [client, filterSig, offset, retryNonce],
    {
      enabled: canLoad,
      fallbackError: "Failed to load dead-code investigation packet.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  function commitParams(nextDraft: InvestigationDraft, nextOffset: number): void {
    const next = new URLSearchParams(searchParams);
    next.set("tab", "investigate");
    const setOrDel = (key: string, val: string): void => {
      const trimmed = val.trim();
      if (trimmed) next.set(key, trimmed);
      else next.delete(key);
    };
    setOrDel("repo_id", nextDraft.repoId);
    setOrDel("language", nextDraft.language);
    setOrDel("exclude_decorated_with", parseCsvParam(nextDraft.excludeDecorators).join(","));
    if (nextDraft.limit !== DEFAULT_DEAD_CODE_LIMIT) next.set("limit", String(nextDraft.limit));
    else next.delete("limit");
    if (nextOffset > 0) next.set("offset", String(nextOffset));
    else next.delete("offset");
    setSearchParams(next, { replace: true });
  }

  function handleApply(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    setOffsetHistory([]);
    const trimmed = repoQuery.trim();
    const resolvedRepoId = trimmed ? resolveExactEntityValue(trimmed, repoOptions) : draft.repoId;
    if (trimmed) {
      setDraft((prev) => ({ ...prev, repoId: resolvedRepoId }));
      setRepoQuery("");
    }
    commitParams({ ...draft, repoId: resolvedRepoId }, 0);
  }

  function handleReset(): void {
    const cleared: InvestigationDraft = {
      excludeDecorators: "",
      language: "",
      limit: DEFAULT_DEAD_CODE_LIMIT,
      repoId: "",
    };
    setDraft(cleared);
    setRepoQuery("");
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
  const activeRows: readonly InvestigationCandidateRow[] = page
    ? [...page.buckets.cleanupReady, ...page.buckets.ambiguous]
    : [];
  const rows: readonly InvestigationCandidateRow[] = !page
    ? []
    : bucketFilter === "all"
      ? activeRows
      : bucketFilter === "cleanup_ready"
        ? page.buckets.cleanupReady
        : bucketFilter === "ambiguous"
          ? page.buckets.ambiguous
          : page.buckets.suppressed;
  const selected = rows.find((row) => row.entityId === selectedId) ?? null;

  return (
    <div className="dead-code-tab-body" data-testid="dead-code-investigation-tab">
      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}

      <StudioBentoStrip
        ariaLabel="Investigation packet posture"
        tiles={[
          {
            id: "cleanup",
            kicker: "Cleanup-ready",
            sub: "verify source before removal",
            tone: "ember",
            value: page ? page.bucketCounts.cleanupReady : "—",
          },
          {
            id: "ambiguous",
            kicker: "Ambiguous",
            sub: "needs precision or edge review",
            tone: "ember",
            value: page ? page.bucketCounts.ambiguous : "—",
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
          {
            id: "coverage",
            kicker: "Coverage scope",
            sub: page
              ? `${page.coverage.freshnessState}${
                  page.coverage.fileCount !== null ? ` · ${page.coverage.fileCount} files` : ""
                }`
              : "bounded investigation",
            tone: "teal",
            value: page ? page.coverage.scopeType : "—",
          },
        ]}
      />

      <form className="dead-code-filter-bar dead-code-studio-filter-bar" onSubmit={handleApply}>
        <div className="dead-code-picker-span">
          <StudioEntityPicker
            allowCustom
            ariaLabel="Investigation repository selector"
            emptyMessage="No matching repositories."
            id="dead-code-investigate-repo-picker"
            label="Repository (optional)"
            onChange={(repoId) => {
              setDraft((prev) => ({ ...prev, repoId }));
              setRepoQuery("");
            }}
            onQueryChange={setRepoQuery}
            options={repoOptions}
            placeholder="All repositories (search by name…)"
            value={draft.repoId}
          />
        </div>

        <label className="dead-code-filter-field">
          <span>Language</span>
          <input
            aria-label="Investigation language filter"
            onChange={(e) => setDraft((prev) => ({ ...prev, language: e.target.value }))}
            placeholder="go, typescript, python…"
            type="text"
            value={draft.language}
          />
        </label>

        <label className="dead-code-filter-field">
          <span>Exclude decorators</span>
          <input
            aria-label="Investigation exclude decorators"
            onChange={(e) => setDraft((prev) => ({ ...prev, excludeDecorators: e.target.value }))}
            placeholder="deprecated, export"
            type="text"
            value={draft.excludeDecorators}
          />
        </label>

        <label className="dead-code-filter-field">
          <span>Page size</span>
          <select
            aria-label="Investigation page size"
            onChange={(e) => setDraft((prev) => ({ ...prev, limit: Number(e.target.value) }))}
            value={draft.limit}
          >
            <option value={10}>10</option>
            <option value={25}>25</option>
            <option value={50}>50</option>
            <option value={100}>100</option>
          </select>
        </label>

        <div className="dead-code-filter-actions">
          <button className="btn-ghost active" disabled={res.loading} type="submit">
            Apply filters
          </button>
          <button className="btn-ghost" disabled={res.loading} onClick={handleReset} type="button">
            Reset
          </button>
        </div>
      </form>

      {page ? <DeadCodeInvestigationPolicyPanel page={page} /> : null}

      <div aria-label="Investigation bucket filter" className="seg">
        {(
          [
            ["all", `All active (${activeRows.length})`],
            ["cleanup_ready", `Cleanup-ready (${page?.bucketCounts.cleanupReady ?? 0})`],
            ["ambiguous", `Ambiguous (${page?.bucketCounts.ambiguous ?? 0})`],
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
        <div data-testid="dead-code-investigation-panel">
          <Panel
            action={page ? <TruthChip level={uiTruth(page.truth.level)} /> : undefined}
            className="flush"
            sub={
              page
                ? `POST /api/v0/code/dead-code/investigate · ${page.coverage.scopeType} · ${page.coverage.activeCandidatesSeen} active seen`
                : "POST /api/v0/code/dead-code/investigate"
            }
            title="Investigation candidates"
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

            {res.loading && rows.length === 0 && res.error === null ? (
              <div className="conn-state compact" role="status">
                <div aria-hidden className="conn-spinner" />
                <p>Loading dead-code investigation packet…</p>
              </div>
            ) : (
              <div className="table-scroll">
                <table className="tbl dead-code-table">
                  <thead>
                    <tr>
                      <th>Symbol</th>
                      <th>Bucket</th>
                      <th>Reasons / flags</th>
                      <th>Language</th>
                      <th>Repository</th>
                      <th>Location</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((row) => {
                      const isSelected = row.entityId === selectedId;
                      const reasons =
                        row.bucket === "suppressed" ? row.suppressionReasons : row.ambiguityReasons;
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
                            <Badge tone={investigationBucketTone(row.bucket)}>{row.bucket}</Badge>
                          </td>
                          <td>
                            <div className="dead-code-badge-row">
                              {reasons.length > 0 ? (
                                reasons.slice(0, 2).map((reason) => (
                                  <Badge
                                    key={reason}
                                    tone={row.bucket === "suppressed" ? "violet" : "warn"}
                                  >
                                    {reason}
                                  </Badge>
                                ))
                              ) : (
                                <span className="t-mut dead-code-subcell">verify source</span>
                              )}
                            </div>
                          </td>
                          <td className="mono">{row.language || "—"}</td>
                          <td className="mono">{row.repoName || row.repoId || "—"}</td>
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
                          No investigation candidates matched the active filters.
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
          <DeadCodeInvestigationInspector
            onClose={() => setSelectedId(null)}
            onOpenCrossRepo={(repoId, language) =>
              setSearchParams(
                buildDeadCodeTabSearch(searchParams, "cross-repo", { language, repoId }),
                { replace: true },
              )
            }
            recommendedNextCalls={page.recommendedNextCalls}
            row={selected}
          />
        ) : null}
      </div>
    </div>
  );
}
