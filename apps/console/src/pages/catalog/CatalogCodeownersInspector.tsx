// pages/catalog/CatalogCodeownersInspector.tsx
// Single-repository CODEOWNERS ownership rules & effective-owner precedence
// drawer wired to GET /api/v0/codeowners/ownership?repository_id=... (#12801).

import { useState } from "react";
import { Link, useInRouterContext } from "react-router";

import { effectiveSourceLabel, effectiveSourceTone } from "./catalogTabState";
import { loadCodeownersRepoRulesPage, type CodeownersRuleCursor } from "../../api/catalogWorkbench";
import type { EshuApiClient } from "../../api/client";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import { uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface CatalogCodeownersInspectorProps {
  readonly client?: EshuApiClient;
  readonly limit?: number;
  readonly repositoryId: string | null;
  readonly repositoryName?: string;
}

function SafeLink({
  className,
  label,
  to,
}: {
  readonly className?: string;
  readonly label: string;
  readonly to: string;
}): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <Link className={className} to={to}>
      {label}
    </Link>
  ) : (
    <a className={className} href={to}>
      {label}
    </a>
  );
}

export function CatalogCodeownersInspector({
  client,
  limit = 50,
  repositoryId,
  repositoryName,
}: CatalogCodeownersInspectorProps): React.JSX.Element {
  const repoKey = `${repositoryId ?? ""}|${limit}`;
  const [prevKey, setPrevKey] = useState(repoKey);
  const [cursorStack, setCursorStack] = useState<readonly (CodeownersRuleCursor | null)[]>([null]);
  const [retryNonce, setRetryNonce] = useState(0);

  if (prevKey !== repoKey) {
    setPrevKey(repoKey);
    setCursorStack([null]);
  }

  const activeCursor = cursorStack[cursorStack.length - 1] ?? undefined;
  const pageNumber = cursorStack.length;
  const canLoad = client !== undefined && Boolean(repositoryId);

  const res = useAsyncResource(
    (signal) => {
      if (!client || !repositoryId) {
        return Promise.reject(new Error("Select a repository to inspect CODEOWNERS rules."));
      }
      return loadCodeownersRepoRulesPage(
        client,
        { cursor: activeCursor, limit, repositoryId },
        { signal },
      );
    },
    [client, repositoryId, limit, activeCursor, retryNonce],
    {
      enabled: canLoad,
      fallbackError: "Failed to load repository CODEOWNERS rules.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  if (!repositoryId) {
    return (
      <div data-testid="catalog-codeowners-inspector">
        <Panel sub="Select a repository" title="Ownership & Precedence">
          <p className="t-mut">
            Select a repository row to inspect its effective owner precedence (service catalog vs
            CODEOWNERS catch-all) and ordered path rules.
          </p>
        </Panel>
      </div>
    );
  }

  const data = res.data?.data ?? null;
  const rules = data?.ownership ?? [];
  const effective = data?.effectiveOwner ?? null;
  const truthLevel = uiTruth(res.data?.truth?.level);
  const repoHref = `/repositories/${encodeURIComponent(repositoryId)}/source`;

  return (
    <div data-testid="catalog-codeowners-inspector">
      <Panel
        action={res.data?.truth ? <TruthChip level={truthLevel} /> : undefined}
        sub={repositoryId}
        title={repositoryName || repositoryId}
      >
        {res.error ? (
          <div className="catalog-wb-error-bar" role="alert" style={{ marginBottom: 12 }}>
            <span>{res.error}</span>
            <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
              Retry
            </button>
          </div>
        ) : null}

        {res.loading ? (
          <p className="inline-state" role="status">
            Loading repository CODEOWNERS rules…
          </p>
        ) : null}

        {!res.loading && !res.error && data ? (
          <>
            <div className="catalog-wb-precedence">
              <div className="catalog-wb-badge-row">
                <strong>Effective owner</strong>
                {effective ? (
                  <Badge tone={effectiveSourceTone(effective.source)}>
                    {effectiveSourceLabel(effective.source)}
                  </Badge>
                ) : (
                  <Badge tone="warn">Unresolved</Badge>
                )}
              </div>
              <span className="mono">{effective?.ownerRef || "No effective owner resolved"}</span>
              <span className="t-mut catalog-wb-subcell">
                {effective?.source === "service_catalog"
                  ? "Correlated service-catalog manifest overrides CODEOWNERS catch-all ownership."
                  : effective?.source === "codeowners"
                    ? "Resolved from repository CODEOWNERS catch-all rules."
                    : "No catalog manifest or CODEOWNERS default owner found."}
              </span>
            </div>

            <div className="catalog-wb-subsec">
              <h4>Default Owners ({data.defaultOwners.length})</h4>
              {data.defaultOwners.length > 0 ? (
                <div className="catalog-wb-badge-row">
                  {data.defaultOwners.map((owner) => (
                    <Badge key={owner}>{owner}</Badge>
                  ))}
                </div>
              ) : (
                <p className="t-mut catalog-wb-subcell">No catch-all default owners declared.</p>
              )}
            </div>

            <div className="catalog-wb-subsec">
              <h4>
                {`Ordered Rules (${data.truncated ? `${rules.length}+` : rules.length} on page ${pageNumber})`}
              </h4>
              <div className="table-wrap">
                <table className="tbl catalog-wb-mini-table">
                  <thead>
                    <tr>
                      <th>#</th>
                      <th>Pattern</th>
                      <th>Owner</th>
                      <th>Source</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rules.map((rule) => (
                      <tr key={`${rule.orderIndex}:${rule.pattern}:${rule.ownerRef}`}>
                        <td className="mono">{rule.orderIndex}</td>
                        <td className="mono">{rule.pattern}</td>
                        <td className="mono">{rule.ownerRef}</td>
                        <td className="t-mut mono">{rule.sourcePath || "—"}</td>
                      </tr>
                    ))}
                    {rules.length === 0 ? (
                      <tr>
                        <td className="empty" colSpan={4}>
                          No CODEOWNERS rules indexed for this repository.
                        </td>
                      </tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
            </div>

            {cursorStack.length > 1 || Boolean(data.nextCursor) ? (
              <div className="catalog-wb-pager" style={{ paddingInline: 0 }}>
                <span className="t-mut">{`Rules page ${pageNumber}`}</span>
                <div className="catalog-wb-pager-actions">
                  <button
                    aria-label="Previous rules page"
                    className="btn ghost"
                    disabled={cursorStack.length <= 1 || res.loading}
                    onClick={() =>
                      setCursorStack((prev) => (prev.length > 1 ? prev.slice(0, -1) : prev))
                    }
                    type="button"
                  >
                    Previous
                  </button>
                  <button
                    aria-label="Next rules page"
                    className="btn ghost"
                    disabled={!data.nextCursor || res.loading}
                    onClick={() => {
                      const nextCursor = data.nextCursor;
                      if (!nextCursor) return;
                      setCursorStack((prev) => [...prev, nextCursor]);
                    }}
                    type="button"
                  >
                    Next
                  </button>
                </div>
              </div>
            ) : null}

            <div className="catalog-wb-links">
              <SafeLink className="btn ghost" label="Open repository source" to={repoHref} />
            </div>
          </>
        ) : null}
      </Panel>
    </div>
  );
}
