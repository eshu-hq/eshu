// pages/catalog/CatalogCodeownersTab.tsx
// Tab 3 (CODEOWNERS): zero-useEffect bulk repository ownership summary and
// effective-owner precedence workbench wired to GET /api/v0/codeowners/ownership (#12801).

import { useState, type FormEvent } from "react";

import { CatalogCodeownersInspector } from "./CatalogCodeownersInspector";
import { CATALOG_LIMIT_OPTIONS, parsePositiveLimit } from "./catalogTabState";
import { loadCodeownersBulkPage } from "../../api/catalogWorkbench";
import type { EshuApiClient } from "../../api/client";
import { Badge, Panel, StatTile, TruthChip } from "../../components/atoms";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface CatalogCodeownersTabProps {
  readonly client?: EshuApiClient;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

interface CodeownersDraft {
  readonly limit: number;
  readonly ownerRef: string;
  readonly repositoryIdsText: string;
}

function parseRepoIds(text: string): readonly string[] {
  return text
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

function draftFromParams(params: URLSearchParams): CodeownersDraft {
  return {
    limit: parsePositiveLimit(params.get("limit"), 50, 200),
    ownerRef: params.get("owner_ref") ?? "",
    repositoryIdsText: params.get("repository_ids") ?? "",
  };
}

export function CatalogCodeownersTab({
  client,
  searchParams,
  setSearchParams,
}: CatalogCodeownersTabProps): React.JSX.Element {
  const canLoad = client !== undefined;
  const applied = draftFromParams(searchParams);
  const appliedRepoIds = parseRepoIds(applied.repositoryIdsText);
  const tooManyAppliedRepoIds = appliedRepoIds.length > 100;
  const filterSig = [applied.ownerRef, appliedRepoIds.join(","), String(applied.limit)].join("|");

  const [prevSig, setPrevSig] = useState(filterSig);
  const [draft, setDraft] = useState<CodeownersDraft>(() => applied);
  const [cursorStack, setCursorStack] = useState<readonly (string | null)[]>([null]);
  const [retryNonce, setRetryNonce] = useState(0);
  const [selectedRepoId, setSelectedRepoId] = useState<string | null>(null);
  const [validationHint, setValidationHint] = useState<string | null>(null);

  if (prevSig !== filterSig) {
    setPrevSig(filterSig);
    setDraft(applied);
    setCursorStack([null]);
    setSelectedRepoId(null);
    setValidationHint(null);
  }

  const activeCursor = cursorStack[cursorStack.length - 1] ?? undefined;
  const pageNumber = cursorStack.length;

  const res = useAsyncResource(
    (signal) => {
      if (!client) {
        return Promise.reject(new Error("Live Eshu API connection unavailable."));
      }
      return loadCodeownersBulkPage(
        client,
        {
          afterRepositoryId: activeCursor,
          limit: applied.limit,
          ownerRef: applied.ownerRef || undefined,
          repositoryIds: appliedRepoIds.length > 0 ? appliedRepoIds : undefined,
        },
        { signal },
      );
    },
    [client, filterSig, activeCursor, retryNonce],
    {
      enabled: canLoad && !tooManyAppliedRepoIds,
      fallbackError: "Failed to load CODEOWNERS repository summaries.",
      initialLoading: canLoad && !tooManyAppliedRepoIds,
      resetDataOnReload: true,
    },
  );

  function commitDraft(nextDraft: CodeownersDraft): void {
    const next = new URLSearchParams(searchParams);
    next.set("tab", "codeowners");
    const owner = nextDraft.ownerRef.trim();
    if (owner) next.set("owner_ref", owner);
    else next.delete("owner_ref");
    const ids = parseRepoIds(nextDraft.repositoryIdsText);
    if (ids.length > 0) next.set("repository_ids", ids.join(","));
    else next.delete("repository_ids");
    if (nextDraft.limit !== 50) next.set("limit", String(nextDraft.limit));
    else next.delete("limit");
    setCursorStack([null]);
    setSelectedRepoId(null);
    setSearchParams(next, { replace: true });
  }

  function handleApply(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const ids = parseRepoIds(draft.repositoryIdsText);
    if (ids.length > 100) {
      setValidationHint("At most 100 comma-separated repository IDs are allowed per request.");
      return;
    }
    setValidationHint(null);
    commitDraft(draft);
  }

  function handleReset(): void {
    const cleared: CodeownersDraft = { limit: 50, ownerRef: "", repositoryIdsText: "" };
    setDraft(cleared);
    setValidationHint(null);
    commitDraft(cleared);
  }

  const data = res.data?.data ?? null;
  const repos = data?.repositories ?? [];
  const activeRepo = repos.find((r) => r.repositoryId === selectedRepoId) ?? repos[0] ?? null;
  const withCodeownersCount = repos.filter((r) => r.hasCodeowners).length;
  const pathOverridesTotal = repos.reduce((sum, r) => sum + r.pathOverrideOwners.length, 0);
  const rulesTotal = repos.reduce((sum, r) => sum + r.ruleCount, 0);
  const truthLevel = uiTruth(res.data?.truth?.level);
  const pageCountLabel = data ? (data.truncated ? `${repos.length}+` : repos.length) : "—";

  const activeValidationHint =
    validationHint ??
    (tooManyAppliedRepoIds ? "repository_ids must contain at most 100 repositories" : null);

  return (
    <div className="catalog-wb-body" data-testid="catalog-codeowners-tab">
      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}

      <div className="grid g-4">
        <StatTile
          color="var(--ember)"
          label="Repositories on page"
          sub={
            data?.truncated
              ? "lower bound · more pages available"
              : `page ${pageNumber} · limit ${applied.limit}`
          }
          value={pageCountLabel}
        />
        <StatTile
          color="var(--teal)"
          label="With CODEOWNERS"
          sub="repositories on current page"
          value={data ? withCodeownersCount : "—"}
        />
        <StatTile
          color="var(--violet)"
          label="Path overrides"
          sub="non-catch-all path rules on page"
          value={data ? pathOverridesTotal : "—"}
        />
        <StatTile
          color="var(--med)"
          label="Indexed rules"
          sub="sum of rule_count on page"
          value={data ? rulesTotal : "—"}
        />
      </div>

      <form className="catalog-wb-filter-bar" onSubmit={handleApply}>
        <label className="catalog-wb-field">
          <span>Owner ref</span>
          <input
            aria-label="CODEOWNERS owner ref"
            onChange={(e) => setDraft((prev) => ({ ...prev, ownerRef: e.target.value }))}
            placeholder="@example-org/payments-core"
            type="text"
            value={draft.ownerRef}
          />
        </label>

        <label className="catalog-wb-field">
          <span>Repository IDs (comma-separated)</span>
          <input
            aria-label="CODEOWNERS repository IDs"
            onChange={(e) => setDraft((prev) => ({ ...prev, repositoryIdsText: e.target.value }))}
            placeholder="repository:checkout-service, repository:payments-api"
            type="text"
            value={draft.repositoryIdsText}
          />
        </label>

        <label className="catalog-wb-field">
          <span>Page size</span>
          <select
            aria-label="CODEOWNERS page size"
            onChange={(e) =>
              setDraft((prev) => ({
                ...prev,
                limit: parsePositiveLimit(e.target.value, 50, 200),
              }))
            }
            value={String(draft.limit)}
          >
            {CATALOG_LIMIT_OPTIONS.map((n) => (
              <option key={n} value={String(n)}>
                {n}
              </option>
            ))}
          </select>
        </label>

        <div className="catalog-wb-filter-actions">
          <button className="btn ghost" onClick={handleReset} type="button">
            Reset
          </button>
          <button className="btn primary" type="submit">
            Apply filters
          </button>
        </div>
      </form>

      {activeValidationHint ? (
        <div className="catalog-wb-notice" role="status">
          <strong>Filter limit</strong>
          <span>{activeValidationHint}</span>
        </div>
      ) : null}

      <div className="catalog-wb-split">
        <Panel
          action={res.data?.truth ? <TruthChip level={truthLevel} /> : undefined}
          className="flush"
          sub={`GET /api/v0/codeowners/ownership · page ${pageNumber}`}
          title="Repository CODEOWNERS Summaries"
        >
          {res.error ? (
            <div className="catalog-wb-error-pad">
              <div className="catalog-wb-error-bar" role="alert">
                <span>{res.error}</span>
                <button
                  className="btn ghost"
                  onClick={() => setRetryNonce((n) => n + 1)}
                  type="button"
                >
                  Retry
                </button>
              </div>
            </div>
          ) : null}

          {res.loading ? (
            <p className="inline-state" role="status">
              Loading CODEOWNERS repository summaries…
            </p>
          ) : null}

          {!res.loading && !res.error ? (
            <div className="table-wrap">
              <table className="tbl catalog-wb-table">
                <thead>
                  <tr>
                    <th>Repository</th>
                    <th>CODEOWNERS</th>
                    <th>Default owners</th>
                    <th>Path overrides</th>
                    <th>Rules</th>
                  </tr>
                </thead>
                <tbody>
                  {repos.map((repo) => {
                    const isSelected = activeRepo?.repositoryId === repo.repositoryId;
                    return (
                      <tr className={isSelected ? "selected" : undefined} key={repo.repositoryId}>
                        <td>
                          <button
                            className="catalog-wb-row-btn"
                            onClick={() => setSelectedRepoId(repo.repositoryId)}
                            type="button"
                          >
                            <span>{repo.repositoryName || repo.repositoryId}</span>
                            <span className="t-mut mono catalog-wb-subcell">
                              {repo.repositoryId}
                            </span>
                          </button>
                        </td>
                        <td>
                          <Badge tone={repo.hasCodeowners ? "teal" : "warn"}>
                            {repo.hasCodeowners ? "Present" : "Missing"}
                          </Badge>
                        </td>
                        <td>
                          {repo.defaultOwners.length > 0 ? (
                            <div className="catalog-wb-badge-row">
                              {repo.defaultOwners.map((owner) => (
                                <Badge key={owner}>{owner}</Badge>
                              ))}
                            </div>
                          ) : (
                            <span className="t-mut">—</span>
                          )}
                        </td>
                        <td className="t-mut">
                          {repo.pathOverrideOwners.length > 0
                            ? `${repo.pathOverrideOwners.length} path${repo.pathOverrideOwners.length === 1 ? "" : "s"}`
                            : "—"}
                        </td>
                        <td className="mono">{repo.ruleCount}</td>
                      </tr>
                    );
                  })}
                  {repos.length === 0 ? (
                    <tr>
                      <td className="empty" colSpan={5}>
                        No CODEOWNERS repository summaries matched these filters.
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          ) : null}

          {cursorStack.length > 1 || Boolean(data?.nextAfterRepositoryId) ? (
            <div className="catalog-wb-pager">
              <span className="t-mut">
                {`Page ${pageNumber} · ${repos.length} repo${repos.length === 1 ? "" : "s"} on page${data?.truncated ? " (more available)" : ""}`}
              </span>
              <div className="catalog-wb-pager-actions">
                <button
                  className="btn ghost"
                  disabled={cursorStack.length <= 1 || res.loading}
                  onClick={() => {
                    setCursorStack((prev) => (prev.length > 1 ? prev.slice(0, -1) : prev));
                    setSelectedRepoId(null);
                  }}
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn ghost"
                  disabled={!data?.nextAfterRepositoryId || res.loading}
                  onClick={() => {
                    const nextCursor = data?.nextAfterRepositoryId;
                    if (!nextCursor) return;
                    setCursorStack((prev) => [...prev, nextCursor]);
                    setSelectedRepoId(null);
                  }}
                  type="button"
                >
                  Next
                </button>
              </div>
            </div>
          ) : null}
        </Panel>

        <CatalogCodeownersInspector
          client={client}
          repositoryId={res.error || res.loading ? null : (activeRepo?.repositoryId ?? null)}
          repositoryName={activeRepo?.repositoryName}
        />
      </div>
    </div>
  );
}
