// pages/SemanticSearchPage.tsx
// Real semantic-search console surface: fronts POST /api/v0/search/semantic
// (see api/semanticSearch.ts). A query runs against the persisted curated
// search-document index; a language facet (chips + counts, from the response's
// facets.languages) narrows the corpus and round-trips through the URL so a
// shared link restores the same view. No fabricated data: loading, empty, and
// error states are rendered honestly.
//
// source_tool scope note (issue #4024): source_tool is an EDGE property (who
// resolved a relationship), not a property of a search document, so this page
// intentionally does not add a source_tool facet. That breakdown already lives
// on the Relationships view (see pages/RelationshipsPage.tsx's ToolFilter /
// SourceToolBreakdown, wired from relationshipsCatalog.ts's per-verb
// `sourceTools`) — the correct home for edge-provenance faceting, not this
// document-search page.
import { useMemo, useRef, useState, type FormEvent } from "react";
import { useSearchParams } from "react-router";

import { SemanticRepositorySelector } from "./SemanticRepositorySelector";
import { requestFromSearch, resolveRepository } from "./semanticSearchHelpers";
import type { EshuApiClient } from "../api/client";
import {
  searchSemantic,
  type SemanticSearchResponse,
  type SemanticSearchResult,
} from "../api/semanticSearch";
import { Badge, Panel, TruthChip, FreshDot } from "../components/atoms";
import { StudioBentoStrip, type StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { StudioHeader } from "../components/studio/StudioHeader";
import { uiFresh, uiTruth } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import { useCanonicalSearchParam, useFocusWhen } from "../hooks/usePageLifecycle";
import {
  loadingRepositoryCatalog,
  type RepositoryCatalogState,
} from "../repositoryCatalogLifecycle";
import "./semanticSearchPage.css";

interface FormState {
  readonly repoId: string;
  readonly query: string;
}

interface DraftState extends FormState {
  readonly key: string;
  readonly cleared: boolean;
}

type SearchState =
  | { readonly status: "idle" }
  | { readonly status: "loading" }
  | { readonly status: "error"; readonly message: string }
  | { readonly status: "ready"; readonly data: SemanticSearchResponse };

export function SemanticSearchPage({
  client,
  repositoryCatalog = loadingRepositoryCatalog,
}: {
  readonly client?: EshuApiClient;
  readonly repositoryCatalog?: RepositoryCatalogState;
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const request = useMemo(() => requestFromSearch(searchParams), [searchParams]);
  const repositoryResolution = useMemo(
    () => resolveRepository(repositoryCatalog, request.repoId),
    [repositoryCatalog, request.repoId],
  );
  const resolvedRepository =
    repositoryResolution.status === "resolved" ? repositoryResolution.repository : undefined;
  const languagesKey = request.languages.join(",");
  const urlKey = `${resolvedRepository?.id ?? ""}\0${request.query}\0${languagesKey}\0${searchParams.toString()}`;

  const [draft, setDraft] = useState<DraftState | null>(null);
  const [submitNonce, setSubmitNonce] = useState(0);

  const form: FormState =
    draft !== null && draft.key === urlKey
      ? { repoId: draft.repoId, query: draft.query }
      : { repoId: resolvedRepository?.id ?? "", query: request.query };
  const draftCleared = draft !== null && draft.key === urlKey && draft.cleared;

  const hasLiveClient = client !== undefined;
  const isBounded = resolvedRepository !== undefined && request.query.trim().length > 0;
  const canRunSearch = Boolean(
    client && isBounded && resolvedRepository && request.repoId === resolvedRepository.id,
  );
  const searchRequestKey = `${resolvedRepository?.id ?? ""}\0${request.query}\0${languagesKey}\0${submitNonce}`;

  useCanonicalSearchParam("repo", resolvedRepository?.id, searchParams, setSearchParams);

  const searchRes = useAsyncResource(
    async () => {
      if (!client || !resolvedRepository) return null;
      const data = await searchSemantic(client, {
        repoId: resolvedRepository.id,
        query: request.query,
        languages: request.languages,
      });
      return { client, key: searchRequestKey, data };
    },
    [client, resolvedRepository?.id, request.query, languagesKey, submitNonce],
    {
      enabled: canRunSearch,
      resetDataOnReload: true,
      fallbackError: "semantic search failed",
    },
  );

  const result = useMemo<SearchState>(
    () =>
      !canRunSearch || draftCleared
        ? { status: "idle" }
        : searchRes.loading
          ? { status: "loading" }
          : searchRes.error
            ? { status: "error", message: searchRes.error }
            : searchRes.data &&
                searchRes.data.client === client &&
                searchRes.data.key === searchRequestKey
              ? { status: "ready", data: searchRes.data.data }
              : { status: "idle" },
    [
      canRunSearch,
      draftCleared,
      searchRes.loading,
      searchRes.error,
      searchRes.data,
      client,
      searchRequestKey,
    ],
  );

  // announceRef moves focus to the outcome announcement once a search settles
  // (ready or error), so a keyboard/screen-reader user who just submitted the
  // form is taken straight to the result instead of having to hunt for it.
  const announceRef = useRef<HTMLParagraphElement>(null);
  useFocusWhen(
    announceRef,
    result.status === "ready" || result.status === "error",
    `${searchRequestKey}:${result.status}`,
  );

  // submit runs a fresh search: repo/query come from the form, and the
  // language selection resets since a new query invalidates the prior facet
  // set (a different query over the same repo can carry a different language
  // mix entirely).
  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    setDraft(null);
    const next = new URLSearchParams();
    if (form.repoId.trim()) next.set("repo", form.repoId.trim());
    if (form.query.trim()) next.set("q", form.query.trim());
    if (next.toString() === searchParams.toString()) {
      setSubmitNonce((nonce) => nonce + 1);
    } else {
      setSearchParams(next);
    }
  }

  function updateDraft(update: (current: FormState) => FormState): void {
    const next = update(form);
    setDraft({ key: urlKey, repoId: next.repoId, query: next.query, cleared: true });
  }

  // toggleLanguage flips one language in the URL-held selection and lets the
  // async resource above re-query automatically (mirrors RelationshipsPage's
  // applyToolFilter, generalized to a multi-select set).
  function toggleLanguage(language: string): void {
    setDraft(null);
    const next = new URLSearchParams(searchParams);
    const selected = new Set(request.languages);
    if (selected.has(language)) selected.delete(language);
    else selected.add(language);
    if (selected.size > 0) {
      next.set("languages", Array.from(selected).sort().join(","));
    } else {
      next.delete("languages");
    }
    setSearchParams(next, { replace: true });
  }

  // chipLanguages unions the current response's facet keys with whatever is
  // already selected, so a chip the user picked stays visible (and clearable)
  // even once it narrows the result set enough that a sibling language drops
  // out of facets.languages. See ToolFilter's identical "extra chip" handling
  // in RelationshipsPage.tsx.
  const facetCounts = useMemo<Readonly<Record<string, number>>>(
    () => (result.status === "ready" ? result.data.facets.languages : {}),
    [result],
  );
  const chipLanguages = useMemo(() => {
    const set = new Set<string>([...Object.keys(facetCounts), ...request.languages]);
    return Array.from(set).sort();
  }, [facetCounts, request.languages]);

  const topMatch = result.status === "ready" ? result.data.results[0] : undefined;
  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "sem-results",
      kicker: "Results",
      value: result.status === "ready" ? result.data.results.length : "—",
      sub:
        result.status === "error"
          ? "API not available"
          : result.status === "loading"
            ? "searching index"
            : result.status === "ready"
              ? `${result.data.indexedDocumentCount} indexed docs`
              : "run a bounded query",
      tone:
        result.status === "error"
          ? "crit"
          : result.status === "ready" && result.data.results.length > 0
            ? "teal"
            : "neutral",
    },
    {
      id: "sem-scope",
      kicker: "Repository scope",
      value: resolvedRepository ? "Scoped" : "Unselected",
      sub: !hasLiveClient
        ? "disconnected"
        : repositoryCatalog.kind === "ready"
          ? repositoryCatalog.completeness === "truncated"
            ? `${repositoryCatalog.repositories.length}+ authorized repos (truncated)`
            : `${repositoryCatalog.repositories.length} authorized repos`
          : repositoryCatalog.kind === "unavailable"
            ? "catalog unavailable"
            : "loading catalog",
      tone: resolvedRepository ? "violet" : "neutral",
    },
    {
      id: "sem-languages",
      kicker: "Language facets",
      value:
        request.languages.length > 0
          ? request.languages.length
          : result.status === "ready"
            ? chipLanguages.length
            : "—",
      sub:
        request.languages.length > 0
          ? "active language filters"
          : result.status === "ready"
            ? "facets available"
            : "all languages",
      tone: request.languages.length > 0 ? "ember" : "neutral",
    },
    {
      id: "sem-score",
      kicker: "Top score",
      value: topMatch ? topMatch.score.toFixed(2) : "—",
      sub: topMatch ? "highest ranked match" : "no scored matches",
      tone: topMatch ? "teal" : "neutral",
    },
  ];

  const headerBadge =
    result.status === "loading" ? (
      <Badge tone="ember">Searching</Badge>
    ) : result.status === "error" ? (
      <Badge tone="crit">Unavailable</Badge>
    ) : result.status === "ready" ? (
      <Badge tone="teal">{result.data.results.length} ranked</Badge>
    ) : !hasLiveClient ? (
      <Badge tone="neutral">Disconnected</Badge>
    ) : (
      <Badge tone="neutral">Ready</Badge>
    );

  return (
    <div className="page semantic-search-page">
      <StudioHeader
        eyebrow="DISCOVERY · SEMANTIC"
        title="Semantic Search"
        badge={headerBadge}
        description="Query the curated search-document index across code, repository files, runtime summaries, and semantic context for one repository. Narrow by language to focus the result set — the filter round-trips through the URL so a shared link restores the same view."
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Semantic search posture" tiles={postureTiles} />
      </div>

      <Panel
        className="mt"
        sub="Select an authorized repository and describe what to find"
        title="Query index"
      >
        <form className="semantic-search-form" onSubmit={submit} aria-label="Semantic search">
          <div className="semantic-search-field">
            <span>Repository</span>
            <SemanticRepositorySelector
              catalog={repositoryCatalog}
              onChange={(repoId) => updateDraft((current) => ({ ...current, repoId }))}
              searchHint={resolvedRepository ? "" : request.repoId}
              selectedRepositoryId={form.repoId}
            />
          </div>
          <label className="semantic-search-field">
            <span>Query</span>
            <input
              aria-label="Search query"
              className="popover-input"
              placeholder="e.g. authentication middleware, retry backoff, database migrations…"
              value={form.query}
              onChange={(event) =>
                updateDraft((current) => ({ ...current, query: event.target.value }))
              }
            />
          </label>
          <button
            className="btn-ghost active semantic-search-submit"
            type="submit"
            disabled={
              !hasLiveClient ||
              result.status === "loading" ||
              form.repoId.trim().length === 0 ||
              form.query.trim().length === 0
            }
          >
            {result.status === "loading" ? "Searching…" : "Search"}
          </button>
        </form>

        {!hasLiveClient ? (
          <p className="inline-state semantic-search-note">Live Eshu API connection unavailable.</p>
        ) : null}
        {repositoryResolution.message && form.repoId === "" ? (
          <p className="inline-state semantic-repository-state" role="alert">
            {repositoryResolution.message}
          </p>
        ) : null}
        {hasLiveClient && !isBounded && !repositoryResolution.message ? (
          <p className="inline-state semantic-search-note">
            Enter a repository and a query to search.
          </p>
        ) : null}
        {result.status === "error" ? (
          <p ref={announceRef} className="src-err semantic-search-note" role="alert" tabIndex={-1}>
            ⚠ {result.message}
          </p>
        ) : null}
      </Panel>

      {chipLanguages.length > 0 ? (
        <LanguageFacet
          languages={chipLanguages}
          counts={facetCounts}
          selected={request.languages}
          onToggle={toggleLanguage}
        />
      ) : null}

      {result.status === "ready" ? (
        <p ref={announceRef} className="sem-result-announce" role="status" tabIndex={-1}>
          {result.data.results.length} result{result.data.results.length === 1 ? "" : "s"} for
          &quot;{result.data.query}&quot;.
        </p>
      ) : null}

      <Panel
        className="mt"
        title="Results"
        sub={
          result.status === "ready"
            ? `${result.data.results.length} of ${result.data.indexedDocumentCount} indexed documents`
            : undefined
        }
      >
        {result.status === "loading" ? <p className="empty">Searching…</p> : null}
        {result.status === "ready" && result.data.results.length === 0 ? (
          <p className="empty">No results for this query.</p>
        ) : null}
        {result.status === "ready" && result.data.results.length > 0 ? (
          <ol className="sem-result-list" aria-label="Search results">
            {result.data.results.map((item) => (
              <ResultRow key={item.document.id || `${item.rank}`} result={item} />
            ))}
          </ol>
        ) : null}
        {result.status === "idle" ? (
          <p className="empty">Run a search to see results here.</p>
        ) : null}
      </Panel>
    </div>
  );
}

function ResultRow({ result }: { readonly result: SemanticSearchResult }): React.JSX.Element {
  const doc = result.document;
  return (
    <li className="sem-result-row">
      <div className="sem-result-head">
        <span className="sem-result-rank">#{result.rank}</span>
        <h3 className="sem-result-title">{doc.title || doc.id}</h3>
        <span className="sem-result-tags">
          <TruthChip level={uiTruth(result.truthScope.level)} />
          <FreshDot state={uiFresh(result.freshness.state)} />
        </span>
      </div>
      {doc.path ? <p className="sem-result-path mono">{doc.path}</p> : null}
      {doc.contextText ? <p className="sem-result-snippet">{doc.contextText}</p> : null}
      <p className="sem-result-meta t-mut">
        {doc.sourceKind || "document"} · {result.searchMethod || "match"} · score{" "}
        {result.score.toFixed(2)}
      </p>
    </li>
  );
}

function LanguageFacet({
  languages,
  counts,
  selected,
  onToggle,
}: {
  readonly languages: readonly string[];
  readonly counts: Readonly<Record<string, number>>;
  readonly selected: readonly string[];
  readonly onToggle: (language: string) => void;
}): React.JSX.Element {
  const selectedSet = new Set(selected);
  return (
    <div className="sem-lang-facet" role="group" aria-label="Filter by language">
      <span className="sem-lang-facet-label t-mut">Language:</span>
      {languages.map((language) => {
        const active = selectedSet.has(language);
        return (
          <button
            key={language}
            type="button"
            className={`sem-lang-chip${active ? " active" : ""}`}
            aria-pressed={active}
            onClick={() => onToggle(language)}
          >
            <span className="mono">{language}</span>
            <strong>{counts[language] ?? 0}</strong>
          </button>
        );
      })}
    </div>
  );
}
