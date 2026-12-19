import { useMemo, useRef, useState, type FormEvent } from "react";
import { useLocation } from "react-router";

import type { EshuApiClient } from "../api/client";
import {
  searchFileContent,
  type FileSearchRequest,
  type FileSearchResponse,
  type FileSearchResult,
} from "../api/contentSearch";
import { Badge, Panel } from "../components/atoms";
import { StudioBentoStrip, type StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { StudioHeader } from "../components/studio/StudioHeader";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";
import { loadingRepositoryCatalog } from "../repositoryCatalogLifecycle";
import "./semanticSearchPage.css";

export interface ContentSearchNavigationState {
  readonly query?: string;
  readonly repoId?: string;
  readonly repoName?: string;
  readonly limit?: number;
}

type SearchState =
  | { readonly status: "idle" }
  | { readonly status: "loading"; readonly previous?: ReadyState }
  | { readonly status: "error"; readonly message: string }
  | ReadyState;

interface ReadyState {
  readonly status: "ready";
  readonly page: FileSearchResponse;
  readonly request: FileSearchRequest;
  readonly results: readonly FileSearchResult[];
  readonly initialOffset: number;
  readonly targetLimit: number;
  readonly hasMore: boolean;
  readonly pass: number;
}

const EXAMPLE_PATTERNS: readonly string[] = ["Dockerfile", "terraform", "values.yaml", "main.go"];

export function ContentSearchPage({
  client,
  repositoryCatalog = loadingRepositoryCatalog,
}: {
  readonly client?: EshuApiClient;
  readonly repositoryCatalog?: RepositoryCatalogState;
}): React.JSX.Element {
  const location = useLocation();
  const navigation = location.state as ContentSearchNavigationState | null;
  return (
    <ContentSearchSession
      client={client}
      key={location.key}
      navigation={navigation}
      repositoryCatalog={repositoryCatalog}
    />
  );
}

function ContentSearchSession({
  client,
  navigation,
  repositoryCatalog,
}: {
  readonly client?: EshuApiClient;
  readonly navigation: ContentSearchNavigationState | null;
  readonly repositoryCatalog: RepositoryCatalogState;
}): React.JSX.Element {
  const [query, setQuery] = useState(navigation?.query ?? "");
  const [manualRepo, setManualRepo] = useState<{
    readonly picked: boolean;
    readonly value: string;
  }>({
    picked: Boolean(navigation?.repoId),
    value: navigation?.repoId ?? "",
  });
  const [limit, setLimit] = useState(navigation?.limit ?? 50);
  const [trackedClient, setTrackedClient] = useState(client);
  const [clientEpoch, setClientEpoch] = useState(0);
  const [state, setState] = useState<SearchState>({ status: "idle" });
  const generation = useRef(0);
  const epochRef = useRef(clientEpoch);

  if (trackedClient !== client) {
    setTrackedClient(client);
    setClientEpoch((epoch) => epoch + 1);
    setState({ status: "idle" });
  }
  epochRef.current = clientEpoch;

  let repoId = manualRepo.value;
  let unresolvedScope = "";
  if (!manualRepo.picked && navigation?.repoName && !navigation.repoId) {
    if (repositoryCatalog.kind === "ready") {
      const matches = repositoryCatalog.repositories.filter(
        (repository) => repository.name === navigation.repoName,
      );
      if (matches.length === 1 && matches[0]) {
        repoId = matches[0].id;
      } else {
        unresolvedScope = navigation.repoName;
      }
    } else {
      unresolvedScope = navigation.repoName;
    }
  }

  const repoNameById = useMemo(
    () => new Map(repositoryCatalog.repositories.map((repo) => [repo.id, repo.name])),
    [repositoryCatalog.repositories],
  );

  function clearResults(): void {
    generation.current += 1;
    setState({ status: "idle" });
  }

  async function run(request: FileSearchRequest, previous?: ReadyState): Promise<void> {
    if (!client) return;
    const startedEpoch = epochRef.current;
    const current = ++generation.current;
    setState({ status: "loading", previous });
    try {
      const page = await searchFileContent(client, request);
      if (generation.current !== current || epochRef.current !== startedEpoch) return;
      const prior = previous?.results ?? [];
      const targetLimit = previous?.targetLimit ?? page.limit;
      const remaining = Math.max(0, targetLimit - prior.length);
      const appended = page.results.slice(0, remaining);
      const hasMore = page.truncated || (remaining === 0 && page.results.length > 0);
      setState({
        status: "ready",
        page,
        request,
        results: [...prior, ...appended],
        initialOffset: previous?.initialOffset ?? request.offset ?? 0,
        targetLimit,
        hasMore,
        pass: (previous?.pass ?? 0) + 1,
      });
    } catch (error) {
      if (generation.current === current && epochRef.current === startedEpoch) {
        setState({
          status: "error",
          message: error instanceof Error ? error.message : "File search failed",
        });
      }
    }
  }

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (!query.trim() || unresolvedScope) return;
    void run({ query: query.trim(), repoId: repoId || undefined, limit, offset: 0 });
  }

  function resume(current: ReadyState): void {
    if (!current.page.resume) return;
    const remaining = Math.max(1, current.targetLimit - current.results.length);
    void run(
      {
        query: current.request.query,
        cursor: current.page.resume.cursor,
        limit: remaining,
        offset: current.page.resume.offset,
      },
      current,
    );
  }

  function nextPage(current: ReadyState): void {
    void run({
      query: current.request.query,
      repoId: current.request.repoId,
      limit: current.targetLimit,
      offset: current.initialOffset + current.results.length,
    });
  }

  const ready =
    state.status === "ready" ? state : state.status === "loading" ? state.previous : undefined;

  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "content-matches",
      kicker: "Matches shown",
      value: ready ? ready.results.length : "—",
      sub:
        state.status === "error"
          ? "API not available"
          : !client
            ? "connect to search"
            : ready
              ? ready.hasMore
                ? "more matches follow"
                : "current match window"
              : "enter a pattern to search",
      tone:
        state.status === "error" ? "crit" : ready && ready.results.length > 0 ? "teal" : "neutral",
    },
    {
      id: "content-coverage",
      kicker: "Coverage",
      value: !ready ? "—" : ready.page.incomplete ? "Partial" : "Exact",
      sub: ready?.page.incomplete
        ? `pass ${ready.pass} · budget-bounded`
        : ready
          ? "complete page"
          : "awaiting search",
      tone: ready?.page.incomplete ? "ember" : ready ? "teal" : "neutral",
    },
    {
      id: "content-scope",
      kicker: "Scope",
      value: repoId ? "Single repo" : "All repos",
      sub: !client
        ? "disconnected"
        : repositoryCatalog.kind === "ready"
          ? repositoryCatalog.completeness === "truncated"
            ? `${repositoryCatalog.repositories.length}+ authorized (truncated)`
            : `${repositoryCatalog.repositories.length} authorized`
          : repositoryCatalog.kind === "unavailable"
            ? "catalog unavailable"
            : "loading catalog",
      tone: repoId ? "violet" : "neutral",
    },
    {
      id: "content-budget",
      kicker: "Page budget",
      value: Number.isFinite(limit) && limit > 0 ? limit : "—",
      sub: ready?.page.partial
        ? `${ready.page.partial.rowsScannedInOrder} files scanned`
        : "max results per page",
      tone: "neutral",
    },
  ];

  const headerBadge =
    state.status === "loading" ? (
      <Badge tone="ember">Searching</Badge>
    ) : state.status === "error" ? (
      <Badge tone="crit">Unavailable</Badge>
    ) : ready?.page.incomplete ? (
      <Badge tone="ember">Partial pass {ready.pass}</Badge>
    ) : ready ? (
      <Badge tone="teal">{ready.results.length} matches</Badge>
    ) : !client ? (
      <Badge tone="neutral">Disconnected</Badge>
    ) : (
      <Badge tone="neutral">Ready</Badge>
    );

  return (
    <div className="page content-search-page">
      <StudioHeader
        eyebrow="DISCOVERY · CONTENT"
        title="File content search"
        badge={headerBadge}
        description="Search indexed file contents across authorized repositories. An all-repository search may stop at its work budget; the result explains how far this request got."
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="File content search posture" tiles={postureTiles} />
      </div>

      <Panel
        className="mt"
        sub="Filter by repository to avoid scanning budget caps across large catalogs"
        title="Search indexed files"
      >
        <form
          aria-label="File content search"
          className="semantic-search-form content-search-form"
          onSubmit={submit}
        >
          <label className="semantic-search-field">
            <span>Content pattern</span>
            <input
              aria-label="Content pattern"
              className="popover-input"
              placeholder="e.g. createClient, ESHU_API_, values.yaml…"
              value={query}
              onChange={(event) => {
                clearResults();
                setQuery(event.target.value);
              }}
            />
          </label>
          <label className="semantic-search-field">
            <span>Repository</span>
            <select
              aria-label="Repository"
              className="popover-input"
              value={repoId}
              onChange={(event) => {
                clearResults();
                setManualRepo({ picked: true, value: event.target.value });
              }}
            >
              <option value="">All authorized repositories</option>
              {repositoryCatalog.repositories.map((repo) => (
                <option key={repo.id} value={repo.id}>
                  {repo.name}
                </option>
              ))}
            </select>
          </label>
          <label className="semantic-search-field">
            <span>Page size</span>
            <input
              aria-label="Page size"
              className="popover-input mono"
              type="number"
              min={1}
              max={200}
              value={limit}
              onChange={(event) => {
                clearResults();
                setLimit(Number(event.target.value));
              }}
            />
          </label>
          <button
            className="btn-ghost active semantic-search-submit"
            type="submit"
            disabled={
              !client ||
              !query.trim() ||
              unresolvedScope !== "" ||
              limit < 1 ||
              limit > 200 ||
              state.status === "loading"
            }
          >
            {state.status === "loading" ? "Searching…" : "Fresh search"}
          </button>
        </form>

        <div className="content-search-examples">
          <span className="content-search-examples-label">Try</span>
          {EXAMPLE_PATTERNS.map((pattern) => (
            <button
              className="sem-lang-chip mono"
              key={pattern}
              onClick={() => {
                clearResults();
                setQuery(pattern);
              }}
              type="button"
            >
              {pattern}
            </button>
          ))}
        </div>

        {!client ? (
          <p className="inline-state semantic-search-note" role="status">
            Connect to the API to search file content.
          </p>
        ) : null}
        {unresolvedScope ? (
          <p className="src-err semantic-search-note" role="alert">
            Repository {unresolvedScope} is unavailable in this session. Select an authorized
            repository before searching.
          </p>
        ) : null}
        {state.status === "error" ? (
          <p className="src-err semantic-search-note" role="alert">
            {state.message}
          </p>
        ) : null}
      </Panel>

      {ready ? (
        <Panel
          className="mt"
          sub={`${ready.results.length} match${ready.results.length === 1 ? "" : "es"} shown`}
          title="Results"
        >
          <section aria-label="File content results">
            {ready.page.incomplete ? (
              <div className="content-search-status" role="status">
                {ready.page.partial ? (
                  <>
                    <p>
                      Partial result, pass {ready.pass}: scanned{" "}
                      {ready.page.partial.rowsScannedInOrder} indexed files
                      {ready.page.documentsNotSearched >= 0
                        ? " of " +
                          (ready.page.partial.rowsScannedInOrder + ready.page.documentsNotSearched)
                        : "; total remaining is unknown"}{" "}
                      in this pass.
                    </p>
                    <p>
                      {ready.page.partial.progressed
                        ? "Only the searched prefix is represented. Resume from the cursor to continue."
                        : "This pass made no progress. An unchanged resume would repeat the same request."}
                    </p>
                    <p>{ready.page.partial.hint}</p>
                  </>
                ) : (
                  <p>
                    Partial result: unread file count{" "}
                    {ready.page.documentsNotSearched < 0
                      ? "unknown"
                      : ready.page.documentsNotSearched}
                    . No resume cursor was returned; try a repository scope.
                  </p>
                )}
                {ready.page.resume ? (
                  <div className="content-search-actions">
                    <button
                      className="btn-ghost active"
                      type="button"
                      onClick={() => resume(ready)}
                      disabled={state.status === "loading"}
                    >
                      Resume search
                    </button>
                  </div>
                ) : null}
              </div>
            ) : (
              <p className="sem-result-announce" role="status">
                Exact page: {ready.results.length} matches shown.
                {ready.hasMore ? " More matches follow this page." : " Search complete."}
              </p>
            )}
            {ready.results.length === 0 ? (
              <p className="empty">No matches in the searched portion.</p>
            ) : null}
            <ul className="content-search-results mt">
              {ready.results.map((result) => {
                const repoName = repoNameById.get(result.repoId);
                const repoDisplay =
                  repoName && repoName !== result.repoId
                    ? `${repoName} (${result.repoId})`
                    : result.repoId;
                return (
                  <li
                    className="content-search-result-card"
                    key={result.repoId + ":" + result.relativePath}
                  >
                    <div className="content-search-result-head">
                      <div>
                        <strong className="mono">{result.relativePath}</strong>{" "}
                        <span className="content-search-result-meta">{repoDisplay}</span>
                      </div>
                      <small className="content-search-result-meta mono">
                        {result.language} · {result.lineCount} lines
                      </small>
                    </div>
                    {result.content.trim().length > 0 ? (
                      <pre className="content-search-snippet">{result.content.slice(0, 500)}</pre>
                    ) : null}
                  </li>
                );
              })}
            </ul>
            {!ready.page.incomplete && ready.hasMore ? (
              <div className="content-search-actions">
                <button className="btn-ghost" type="button" onClick={() => nextPage(ready)}>
                  Next page
                </button>
              </div>
            ) : null}
          </section>
        </Panel>
      ) : state.status === "loading" ? (
        <Panel className="mt" title="Results">
          <p className="empty">Searching indexed files…</p>
        </Panel>
      ) : (
        <Panel className="mt" title="Results">
          <p className="empty">
            Enter a content pattern and run a fresh search to inspect matching files.
          </p>
        </Panel>
      )}
    </div>
  );
}
