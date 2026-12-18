// pages/deadCode/DeadCodeScanTab.tsx
// Tab 1 (Repository Scan): zero-useEffect server-paginated scan wired to
// POST /api/v0/code/dead-code (#12806). Preserves all route-catalog workflow
// selectors and repository-breakdown drill-down contracts.

import { lazy, Suspense, useMemo, useState } from "react";

import { DeadCodeScanToolbar, type ScanDraft } from "./DeadCodeScanToolbar";
import {
  candidateKindFromValue,
  DEAD_CODE_CANDIDATE_KINDS,
  DEFAULT_DEAD_CODE_LIMIT,
  formatCsvParam,
  parseBoundedOffset,
  parseCsvParam,
  parsePositiveLimit,
} from "./deadCodeTabState";
import type { EshuApiClient } from "../../api/client";
import { loadDeadCodePage } from "../../api/deadCode";
import { Panel, StatTile } from "../../components/atoms";
import type { ConsoleModel } from "../../console/types";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";
import {
  classificationFromFinding,
  deadCodeLanguages,
  deadCodeScanLabel,
  groupDeadCodeByRepository,
  kindFromFinding,
  locFromFinding,
  matchesDeadCodeQuery,
  uniqueStrings,
} from "../deadCodePresentation";

const RepositoryCoverageTile = lazy(() =>
  import("../DeadCodeRepositoryCoverageTile").then((m) => ({ default: m.RepositoryCoverageTile })),
);
const DeadCodeRepositoryBreakdown = lazy(() =>
  import("../DeadCodeRepositoryBreakdown").then((m) => ({
    default: m.DeadCodeRepositoryBreakdown,
  })),
);
const DeadCodeTableRows = lazy(() =>
  import("../DeadCodeTableRows").then((m) => ({ default: m.DeadCodeTableRows })),
);

const ANY = "all";

export interface DeadCodeScanTabProps {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly repositoryCatalog?: RepositoryCatalogState;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

function scanFiltersFromParams(params: URLSearchParams): ScanDraft {
  return {
    candidateKind: candidateKindFromValue(params.get("candidate_kind")),
    excludeDecorators: formatCsvParam(parseCsvParam(params.get("exclude_decorated_with"))),
    language: params.get("language")?.trim() ?? "",
    limit: parsePositiveLimit(params.get("limit"), DEFAULT_DEAD_CODE_LIMIT, 500),
    repoId: params.get("repo_id")?.trim() ?? "",
  };
}

export function DeadCodeScanTab({
  client,
  model,
  repositoryCatalog,
  searchParams,
  setSearchParams,
}: DeadCodeScanTabProps): React.JSX.Element {
  const liveClient = model.source === "live" ? client : undefined;
  const applied = scanFiltersFromParams(searchParams);
  const offset = parseBoundedOffset(searchParams.get("offset"));
  const routeQuery = searchParams.get("q") ?? "";
  const routeSig = [
    applied.repoId,
    applied.language,
    applied.candidateKind,
    applied.excludeDecorators,
    String(applied.limit),
    routeQuery,
  ].join("|");

  const [prevRouteSig, setPrevRouteSig] = useState(routeSig);
  const [draft, setDraft] = useState<ScanDraft>(() => applied);
  const [query, setQuery] = useState(routeQuery);
  const [kind, setKind] = useState(() => applied.candidateKind.toLowerCase() || ANY);
  const [classification, setClassification] = useState(ANY);
  const [showRepositoryBreakdown, setShowRepositoryBreakdown] = useState(false);
  const [offsetHistory, setOffsetHistory] = useState<readonly number[]>([]);
  const [applyNonce, setApplyNonce] = useState(0);

  if (prevRouteSig !== routeSig) {
    setPrevRouteSig(routeSig);
    setDraft(applied);
    setQuery(routeQuery);
    setKind(applied.candidateKind.toLowerCase() || ANY);
    setOffsetHistory([]);
  }

  const repositoryNames = useMemo(
    () => new Map(repositoryCatalog?.repositories.map((repo) => [repo.id, repo.name]) ?? []),
    [repositoryCatalog?.repositories],
  );

  const excludeDecoratedWith = parseCsvParam(applied.excludeDecorators);
  const requestSig = [
    applied.repoId,
    applied.language,
    applied.candidateKind,
    excludeDecoratedWith.join(","),
    String(applied.limit),
    String(offset),
    String(applyNonce),
  ].join("|");

  const resource = useAsyncResource(
    (signal) => {
      if (!liveClient) {
        return Promise.reject(new Error("Live Eshu API client unavailable."));
      }
      return loadDeadCodePage(
        liveClient,
        {
          candidateKind: applied.candidateKind || undefined,
          excludeDecoratedWith: excludeDecoratedWith.length > 0 ? excludeDecoratedWith : undefined,
          language: applied.language || undefined,
          limit: applied.limit,
          offset: offset > 0 ? offset : undefined,
          repoId: applied.repoId || undefined,
        },
        undefined,
        { signal },
      );
    },
    [liveClient, requestSig],
    {
      enabled: liveClient !== undefined,
      fallbackError: "failed to load dead-code candidates",
      initialLoading: liveClient !== undefined,
      resetDataOnReload: true,
    },
  );

  const livePage = liveClient ? resource.data : null;
  const busy = liveClient !== undefined && resource.loading;
  const err = liveClient !== undefined ? (resource.error ?? "") : "";

  const all = (liveClient ? (livePage?.rows ?? []) : model.findings).filter(
    (finding) => finding.type === "Dead code",
  );
  const classifications = uniqueStrings(all.map(classificationFromFinding).filter(Boolean));
  const kinds = uniqueStrings([
    ...DEAD_CODE_CANDIDATE_KINDS.map((candidateKind) => candidateKind.toLowerCase()),
    ...all.map(kindFromFinding).filter(Boolean),
  ]);
  const filtered = all.filter(
    (finding) =>
      (classification === ANY || classificationFromFinding(finding) === classification) &&
      (kind === ANY || kindFromFinding(finding) === kind) &&
      matchesDeadCodeQuery(finding, query, repositoryNames.get(finding.repoId ?? "")),
  );
  const grouped = groupDeadCodeByRepository(filtered, repositoryNames);
  const repositoryGroups = groupDeadCodeByRepository(all, repositoryNames);
  const languages = deadCodeLanguages(livePage, all);
  const totalLoc = all.reduce((sum, finding) => sum + locFromFinding(finding), 0);
  const highConfidence = all.filter(
    (finding) => finding.classification === "unused" || finding.truth === "exact",
  ).length;
  const source = liveClient ? (busy ? "loading" : err ? "unavailable" : "live") : model.source;
  const unavailable = err !== "";
  const scanLabel = deadCodeScanLabel(livePage, liveClient !== undefined);

  function commitParams(nextDraft: ScanDraft, nextOffset: number, nextQuery: string): void {
    const params = new URLSearchParams(searchParams);
    params.delete("tab");
    setOrDelete(params, "repo_id", nextDraft.repoId.trim());
    setOrDelete(params, "language", nextDraft.language.trim());
    setOrDelete(params, "candidate_kind", nextDraft.candidateKind);
    setOrDelete(
      params,
      "exclude_decorated_with",
      parseCsvParam(nextDraft.excludeDecorators).join(","),
    );
    if (nextDraft.limit !== DEFAULT_DEAD_CODE_LIMIT) {
      params.set("limit", String(nextDraft.limit));
    } else {
      params.delete("limit");
    }
    if (nextOffset > 0) params.set("offset", String(nextOffset));
    else params.delete("offset");
    setOrDelete(params, "q", nextQuery.trim());
    setSearchParams(params);
  }

  function applyFilters(repoIdOverride?: string): void {
    const next: ScanDraft = {
      candidateKind: applied.candidateKind,
      excludeDecorators: draft.excludeDecorators.trim(),
      language: draft.language.trim(),
      limit: draft.limit,
      repoId: (repoIdOverride ?? draft.repoId).trim(),
    };
    setOffsetHistory([]);
    setApplyNonce((n) => n + 1);
    commitParams(next, 0, query);
  }

  function resetLiveFilters(): void {
    const cleared: ScanDraft = {
      candidateKind: "",
      excludeDecorators: "",
      language: "",
      limit: DEFAULT_DEAD_CODE_LIMIT,
      repoId: "",
    };
    setDraft(cleared);
    setKind(ANY);
    setOffsetHistory([]);
    setApplyNonce((n) => n + 1);
    commitParams(cleared, 0, query);
  }

  function selectKind(value: string): void {
    setKind(value);
    const candidateKind = candidateKindFromValue(value);
    setOffsetHistory([]);
    commitParams({ ...applied, candidateKind }, 0, query);
  }

  function goPrevPage(): void {
    if (offsetHistory.length > 0) {
      const nextHistory = [...offsetHistory];
      const prevOffset = nextHistory.pop() ?? 0;
      setOffsetHistory(nextHistory);
      commitParams(applied, prevOffset, query);
    } else {
      commitParams(applied, Math.max(0, offset - applied.limit), query);
    }
  }

  function goNextPage(): void {
    if (livePage?.nextOffset === null || livePage?.nextOffset === undefined) return;
    setOffsetHistory((prev) => [...prev, offset]);
    commitParams(applied, livePage.nextOffset, query);
  }

  return (
    <div className="dead-code-tab-body" data-testid="dead-code-scan-tab">
      <div className="grid g-4">
        <StatTile
          color="var(--ember)"
          label="Candidates shown"
          sub={unavailable ? "API not available" : "current bounded response"}
          value={unavailable ? "—" : all.length}
        />
        <Suspense
          fallback={
            <StatTile
              label="Repositories represented"
              sub={unavailable ? "API not available" : "current result window"}
              value={unavailable ? "—" : repositoryGroups.length}
            />
          }
        >
          <RepositoryCoverageTile
            count={repositoryGroups.length}
            expanded={showRepositoryBreakdown}
            onToggle={() => setShowRepositoryBreakdown((current) => !current)}
            unavailable={unavailable}
          />
        </Suspense>
        <StatTile
          color="var(--violet)"
          label="Est. LOC shown"
          sub={unavailable ? "API not available" : "current result window"}
          value={unavailable ? "—" : fmt(totalLoc)}
        />
        <StatTile
          color="var(--teal)"
          label="High confidence shown"
          sub={unavailable ? "API not available" : scanLabel}
          value={unavailable ? "—" : highConfidence}
        />
      </div>

      <Suspense fallback={null}>
        <DeadCodeRepositoryBreakdown
          currentCandidateKind={applied.candidateKind}
          currentLanguage={applied.language}
          groups={repositoryGroups}
          visible={showRepositoryBreakdown && !unavailable}
        />
      </Suspense>

      <p className="dead-code-scan-status" role="status">
        {scanLabel}. All summary counts describe this returned result window, not the corpus.
      </p>

      <DeadCodeScanToolbar
        all={all}
        busy={busy}
        classification={classification}
        classifications={classifications}
        draft={draft}
        kind={kind}
        kinds={kinds}
        languages={languages}
        liveEnabled={liveClient !== undefined}
        onApply={applyFilters}
        onChangeClassification={setClassification}
        onChangeDraft={(patch) => setDraft((current) => ({ ...current, ...patch }))}
        onChangeQuery={setQuery}
        onReset={resetLiveFilters}
        onSelectKind={selectKind}
        query={query}
        repositoryCatalog={repositoryCatalog}
      />

      <div
        aria-label="Dead-code workbench"
        className="evidence-workbench"
        data-testid="dead-code-scan-panel"
      >
        <Panel
          className="flush"
          sub={`Grouped by repository · ${source}`}
          title={unavailable ? "Candidates unavailable" : `${filtered.length} candidates`}
        >
          {err ? (
            <div className="dead-code-error-pad">
              <div className="dead-code-error-bar" role="alert">
                <span>Failed to load: {err}</span>
                <button
                  className="btn-ghost"
                  onClick={() => setApplyNonce((n) => n + 1)}
                  type="button"
                >
                  Retry
                </button>
              </div>
            </div>
          ) : null}
          <div
            aria-label="Dead-code candidates table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="tbl wide">
              <thead>
                <tr>
                  <th>Symbol</th>
                  <th>Kind</th>
                  <th>Language</th>
                  <th>Location</th>
                  <th>Refs</th>
                  <th>LOC</th>
                  <th>Confidence</th>
                  <th>Why dead</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                <Suspense
                  fallback={
                    <tr>
                      <td className="empty" colSpan={9}>
                        Loading candidate rows...
                      </td>
                    </tr>
                  }
                >
                  <DeadCodeTableRows groups={grouped} />
                </Suspense>
                {filtered.length === 0 ? (
                  <tr>
                    <td className="empty" colSpan={9}>
                      {err
                        ? "Dead-code scan unavailable. Use Retry above to try again."
                        : busy
                          ? "Loading dead-code candidates..."
                          : "No dead-code candidates from this source."}
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
          {liveClient && livePage && (livePage.hasMore || offset > 0) ? (
            <div className="pager-row">
              <span className="t-mut dead-code-subcell">
                Offset {offset} · showing {all.length} (limit {livePage.limit})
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
                disabled={!livePage.hasMore || livePage.nextOffset === null || busy}
                onClick={goNextPage}
                type="button"
              >
                Next
              </button>
            </div>
          ) : null}
        </Panel>
      </div>
    </div>
  );
}

function setOrDelete(params: URLSearchParams, name: string, value: string): void {
  if (value === "") params.delete(name);
  else params.set(name, value);
}
