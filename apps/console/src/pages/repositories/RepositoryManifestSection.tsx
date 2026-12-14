// pages/repositories/RepositoryManifestSection.tsx
// Declared manifest dependencies for one repository (#12804), over
// GET /api/v0/repository/manifest-dependencies with the keyset pair
// (after_observed_at + after_fact_id). Keyset cursors only page forward, so
// Previous replays the visited-cursor history; Retry re-reads the same pair; a
// failed page clears its rows. Used by the inspector and the Manifest tab.
import { useState } from "react";

import {
  ConnectionUnavailable,
  LoadingState,
  PagerRow,
  RetryErrorBar,
} from "./RepositoryPagerParts";
import { usePageHistory } from "./usePageHistory";
import type { EshuApiClient } from "../../api/client";
import { loadManifestDependenciesPage } from "../../api/repositoryWorkbench";
import type { ManifestDependencyCursor } from "../../api/repositoryWorkbenchTypes";
import { Badge } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export const MANIFEST_PAGE_SIZE = 25;

export function RepositoryManifestSection({
  client,
  repositoryId,
}: {
  readonly client?: EshuApiClient;
  readonly repositoryId: string;
}): React.JSX.Element {
  const [includeDev, setIncludeDev] = useState(false);
  const [retry, setRetry] = useState(0);
  const pages = usePageHistory<ManifestDependencyCursor | null>(
    `${repositoryId}|${String(includeDev)}`,
    null,
  );
  const after = pages.token;
  const cursorKey = after ? `${after.afterObservedAt}|${after.afterFactId}` : "";
  const enabled = client !== undefined && repositoryId !== "";

  const res = useAsyncResource(
    async (signal) =>
      client
        ? loadManifestDependenciesPage(
            client,
            {
              repositoryId,
              limit: MANIFEST_PAGE_SIZE,
              includeDevDependencies: includeDev,
              after,
            },
            { signal },
          )
        : null,
    [client, repositoryId, includeDev, cursorKey, retry],
    {
      enabled,
      fallbackError: "Failed to load manifest dependencies.",
      initialLoading: enabled,
      resetDataOnReload: true,
    },
  );
  const page = res.data?.data ?? null;
  const rows = page?.dependencies ?? [];
  if (!client) return <ConnectionUnavailable />;

  return (
    <div className="repo-tab-body" data-testid="repository-manifest-section">
      <label className="repo-filter-field repo-filter-check">
        <input
          aria-label="Include dev and test dependencies"
          checked={includeDev}
          onChange={(event) => setIncludeDev(event.target.checked)}
          type="checkbox"
        />
        <span>Include dev and test dependencies</span>
      </label>
      {res.error !== null ? (
        <RetryErrorBar message={res.error} onRetry={() => setRetry((n) => n + 1)} />
      ) : null}
      {res.loading && rows.length === 0 && res.error === null ? (
        <LoadingState message="Loading manifest dependencies…" />
      ) : (
        <div className="table-scroll">
          <table className="tbl">
            <thead>
              <tr>
                <th>Package</th>
                <th>Declared</th>
                <th>Scope</th>
                <th>Manifest</th>
              </tr>
            </thead>
            <tbody>
              {rows.map((row) => (
                <tr key={row.factId || `${row.manifestFile}:${row.packageName}`}>
                  <td className="t-name">
                    <span className="mono">{row.packageName}</span>
                    {row.ecosystem !== "" ? (
                      <span className="t-mut repo-subcell"> {row.ecosystem}</span>
                    ) : null}
                  </td>
                  <td className="mono">{row.declaredRange || "—"}</td>
                  <td>
                    <Badge tone={row.scope === "runtime" ? "teal" : "neutral"}>{row.scope}</Badge>
                  </td>
                  <td className="t-mut mono repo-subcell">{row.manifestFile || "—"}</td>
                </tr>
              ))}
              {rows.length === 0 && !res.loading && res.error === null ? (
                <tr>
                  <td className="empty" colSpan={4}>
                    No declared manifest dependencies for this repository.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      )}
      {page?.freshnessState === "unavailable" ? (
        <p className="t-mut repo-subcell">Manifest freshness unavailable for this scope.</p>
      ) : null}
      <PagerRow
        label="Manifest dependencies pagination"
        summary={`Page ${pages.depth + 1} · declared, not resolved`}
        canPrevious={pages.depth > 0}
        canNext={page?.nextCursor != null}
        busy={res.loading}
        onPrevious={pages.previous}
        onNext={() => {
          if (page?.nextCursor) pages.next(page.nextCursor);
        }}
      />
    </div>
  );
}
