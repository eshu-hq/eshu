// pages/dependencies/RepoDependencyChains.tsx
// Package Chains tab: package-evidenced consumer-repo -> package ->
// publisher-repo chains for one repository. The consumption leg is canonical
// (manifest-backed); each publisher leg is an inferred, provenance-only link,
// rendered with the inferred chip and never asserted as an exact repository
// edge. Multiple candidate publishers render as ambiguous.
//
// The parent remounts this panel per repository (key), so the inline input
// starts from the URL and no prop-to-state sync is needed. Keyset paging uses
// after_correlation_id; a request sequence drops stale load-more responses
// and appended chains are deduplicated.
import { useMemo, useRef, useState } from "react";
import { Link } from "react-router";

import { errorMessage, uiFresh, uiTruth } from "./dependencyTruth";
import type { EshuApiClient } from "../../api/client";
import { loadDependencyChains } from "../../api/eshuDependencyChains";
import type { DependencyChain, DependencyChainPage } from "../../api/eshuDependencyChains";
import { Badge, FreshDot, Panel, TruthChip } from "../../components/atoms";
import {
  buildRepoPickerOptions,
  resolveExactEntityValue,
  StudioBentoStrip,
  StudioEntityPicker,
} from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import type { RepositoryCatalogState } from "../../repositoryCatalogLifecycle";
import "../liveInventory.css";

export type ChainSource = "idle" | "loading" | "live" | "empty" | "unavailable";

const PAGE_LIMIT = 50;

// MoreState is the load-more extension of one first page (base).
interface MoreState {
  readonly base: DependencyChainPage;
  readonly page: DependencyChainPage;
  readonly chains: readonly DependencyChain[];
  readonly loading: boolean;
  readonly error: string;
}

// chainKey is the dedup and React key of one consumed package.
export function chainKey(chain: DependencyChain): string {
  return chain.consumptionCorrelationId || chain.packageId;
}

// appendUniqueChains appends a page, skipping chains already loaded.
export function appendUniqueChains(
  prev: readonly DependencyChain[],
  next: readonly DependencyChain[],
): readonly DependencyChain[] {
  const seen = new Set(prev.map(chainKey));
  const fresh = next.filter((chain) => {
    const key = chainKey(chain);
    if (key !== "" && seen.has(key)) return false;
    seen.add(key);
    return true;
  });
  return fresh.length === 0 ? prev : [...prev, ...fresh];
}

export default function RepoDependencyChains({
  client,
  repository,
  repositoryCatalog,
  onRepositoryChange,
  sourceLabel = "live",
}: {
  readonly client?: EshuApiClient;
  readonly repository: string;
  readonly repositoryCatalog?: RepositoryCatalogState;
  readonly onRepositoryChange: (repository: string) => void;
  readonly sourceLabel?: string;
}): React.JSX.Element {
  const [repoInput, setRepoInput] = useState(repository);
  const [repoQuery, setRepoQuery] = useState("");
  const [more, setMore] = useState<MoreState | null>(null);
  const repoOptions = useMemo(
    () => buildRepoPickerOptions(repositoryCatalog?.repositories ?? []),
    [repositoryCatalog?.repositories],
  );
  const enabled = Boolean(client) && repository !== "";
  const first = useAsyncResource(
    () => loadDependencyChains(client as EshuApiClient, repository, PAGE_LIMIT),
    [client, repository],
    { enabled, initialLoading: enabled, resetDataOnReload: true, fallbackError: "failed" },
  );
  const base = first.data;
  // requestSeqRef numbers load-more requests and basePageRef holds the first
  // page they extend; a response is applied only while both still match.
  const requestSeqRef = useRef(0);
  const basePageRef = useRef(base);
  basePageRef.current = base;
  const extra = more !== null && more.base === base ? more : null;
  const page = extra?.page ?? base;
  const chains = extra?.chains ?? base?.chains ?? [];
  const loadingMore = extra?.loading ?? false;
  const moreErr = extra?.error ?? "";

  const loadMore = (): void => {
    const cursor = page?.nextCursor;
    if (!client || !base || !page || !cursor || loadingMore) return;
    const seq = ++requestSeqRef.current;
    const current: MoreState = { base, page, chains, loading: false, error: "" };
    setMore({ ...current, loading: true });
    loadDependencyChains(client, repository, PAGE_LIMIT, cursor.afterCorrelationId)
      .then((result) => {
        if (seq !== requestSeqRef.current || basePageRef.current !== base) return;
        setMore({ ...current, page: result, chains: appendUniqueChains(chains, result.chains) });
      })
      .catch((e: unknown) => {
        if (seq !== requestSeqRef.current || basePageRef.current !== base) return;
        setMore({ ...current, error: errorMessage(e) });
      });
  };

  const submit = (e: React.FormEvent): void => {
    e.preventDefault();
    const raw = repoQuery.trim() || repoInput.trim();
    const next = resolveExactEntityValue(raw, repoOptions);
    if (next !== "" && next !== repository) {
      setRepoInput(next);
      setRepoQuery("");
      onRepositoryChange(next);
    }
  };

  const source: ChainSource = !client
    ? "unavailable"
    : repository === ""
      ? "idle"
      : first.loading || (!first.loaded && first.error === null)
        ? "loading"
        : first.error !== null
          ? "unavailable"
          : chains.length === 0
            ? "empty"
            : "live";
  const err = first.error ?? "";
  const inferredPublishers = chains.reduce((sum, chain) => sum + chain.publishers.length, 0);
  const ambiguousCount = chains.filter((chain) => chain.ambiguous).length;
  const sourceDisplay = source === "live" ? sourceLabel : source;

  return (
    <>
      <form
        className="evidence-toolbar dep-chains-toolbar"
        onSubmit={submit}
        aria-label="Chain repository"
      >
        <div className="dep-chains-picker-slot">
          <StudioEntityPicker
            allowCustom
            ariaLabel="Repository"
            emptyMessage="Type a repository name, slug, or ID and click Load chains."
            hideLabel
            id="dep-chains-repo-picker"
            label="Repository"
            onChange={(next) => {
              setRepoInput(next);
              setRepoQuery("");
            }}
            onQueryChange={setRepoQuery}
            onSelectOption={(option) => {
              setRepoInput(option.value);
              setRepoQuery("");
              if (option.value !== repository) onRepositoryChange(option.value);
            }}
            options={repoOptions}
            placeholder="Search repository by name or slug…"
            value={repoInput}
          />
        </div>
        <button type="submit" className="btn-ghost active">
          Load chains
        </button>
      </form>

      <StudioBentoStrip
        ariaLabel="Dependency chains posture"
        tiles={[
          {
            id: "consumed",
            kicker: "Consumed packages",
            sub: "canonical consumption",
            tone: "neutral",
            value: chains.length,
          },
          {
            id: "publishers",
            kicker: "Inferred publishers",
            sub: "provenance-only links",
            tone: "ember",
            value: inferredPublishers,
          },
          {
            id: "ambiguous",
            kicker: "Ambiguous",
            sub: "multiple candidate publishers",
            tone: "violet",
            value: ambiguousCount,
          },
          {
            id: "source",
            kicker: "Source",
            sub: "package chains",
            tone: "teal",
            value: sourceDisplay,
          },
        ]}
      />

      <div
        className="evidence-workbench evidence-workbench-rail mt"
        aria-label="Dependency chain workbench"
      >
        <Panel
          className="flush"
          title="Consumer → package → publisher"
          sub={sourceDisplay}
          action={
            <div className="panel-action-stack">
              {page?.truth ? <TruthChip level={uiTruth(page.truth.level)} /> : null}
              {page?.truth ? <FreshDot state={uiFresh(page.truth)} /> : null}
            </div>
          }
        >
          {source === "loading" ? (
            <div className="conn-state compact" role="status">
              <div className="conn-spinner" aria-hidden />
              <p>Loading dependency chains...</p>
            </div>
          ) : (
            <div className="table-scroll" tabIndex={0}>
              <table className="tbl wide">
                <thead>
                  <tr>
                    <th>Package</th>
                    <th>Ecosystem</th>
                    <th>Range</th>
                    <th>Publisher repo (inferred)</th>
                  </tr>
                </thead>
                <tbody>
                  {chains.map((chain, index) => (
                    <ChainRows key={chainKey(chain) || `chain-${index}`} chain={chain} />
                  ))}
                  {chains.length === 0 ? (
                    <tr>
                      <td colSpan={4} className="empty">
                        {chainEmptyMessage(source, err, repository)}
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          )}
          {moreErr ? (
            <p className="empty" role="alert">
              Failed to load more: {moreErr}
            </p>
          ) : null}
          {page?.nextCursor ? (
            <div className="pager-row">
              <button type="button" className="btn-ghost" disabled={loadingMore} onClick={loadMore}>
                {loadingMore ? "Loading…" : "Load more"}
              </button>
            </div>
          ) : null}
        </Panel>
        <Panel title="Truth model" sub="bounded read-side join">
          <dl className="surface-dl">
            <div>
              <dt>Repository</dt>
              <dd className="mono">{page?.repositoryId || repository || "—"}</dd>
            </div>
            <div>
              <dt>Consumption</dt>
              <dd>canonical (manifest-backed)</dd>
            </div>
            <div>
              <dt>Publisher</dt>
              <dd>inferred / provenance-only</dd>
            </div>
            <div>
              <dt>Page state</dt>
              <dd>{page?.truncated ? "truncated" : source}</dd>
            </div>
          </dl>
        </Panel>
      </div>
    </>
  );
}

// chainEmptyMessage explains an empty chain table honestly.
export function chainEmptyMessage(source: ChainSource, err: string, repository: string): string {
  if (err !== "") return `Failed to load: ${err}`;
  if (source === "unavailable") return "Package chains are unavailable from this source.";
  if (repository === "") return "Enter a repository to load its package-evidenced chains.";
  return `No package-evidenced dependency chains for ${repository}. Requires admitted consumption correlations and package publisher hints.`;
}

// ChainRows renders one consumed package and its publisher legs. A package with
// no publisher correlation terminates at the package (honest negative case); a
// package with multiple candidate publishers is marked ambiguous and never
// collapsed to a single asserted publisher.
function ChainRows({ chain }: { readonly chain: DependencyChain }): React.JSX.Element {
  const label = chain.packageName || chain.packageId || "—";
  if (chain.publishers.length === 0) {
    return (
      <tr>
        <td className="t-name mono" style={{ fontSize: ".82rem" }} title={chain.packageId}>
          {label}
        </td>
        <td className="t-mut" style={{ fontSize: ".78rem" }}>
          {chain.ecosystem || "—"}
        </td>
        <td className="t-mut mono" style={{ fontSize: ".76rem" }}>
          {chain.dependencyRange || "—"}
        </td>
        <td className="t-mut">no publisher correlation</td>
      </tr>
    );
  }
  return (
    <>
      {chain.publishers.map((publisher, index) => (
        <tr key={publisher.correlationId || `${chain.packageId}-${index}`}>
          <td className="t-name mono" style={{ fontSize: ".82rem" }} title={chain.packageId}>
            {index === 0 ? label : ""}
          </td>
          <td className="t-mut" style={{ fontSize: ".78rem" }}>
            {index === 0 ? chain.ecosystem || "—" : ""}
          </td>
          <td className="t-mut mono" style={{ fontSize: ".76rem" }}>
            {index === 0 ? chain.dependencyRange || "—" : ""}
          </td>
          <td>
            <span className="row" style={{ gap: 6, alignItems: "center" }}>
              {publisher.repositoryId !== "" ? (
                <Link
                  className="t-name"
                  to={`/repositories/${encodeURIComponent(publisher.repositoryId)}/source`}
                >
                  {publisher.repositoryName || publisher.repositoryId}
                </Link>
              ) : (
                <span className="t-name">{publisher.repositoryName || "—"}</span>
              )}
              <TruthChip level="inferred" />
              {chain.ambiguous ? <Badge tone="warn">ambiguous</Badge> : null}
            </span>
          </td>
        </tr>
      ))}
    </>
  );
}
