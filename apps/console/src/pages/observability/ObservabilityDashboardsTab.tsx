// pages/observability/ObservabilityDashboardsTab.tsx
// Tab 2 (lazy): Fleet observability dashboards from GET /api/v0/observability/dashboards.

import { useState, type FormEvent } from "react";

import type { EshuApiClient } from "../../api/client";
import {
  loadObservabilityDashboards,
  OBSERVABILITY_ASSET_MIN_QUERY_LEN,
} from "../../api/observabilityAssets";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ObservabilityDashboardsTabProps {
  readonly client?: EshuApiClient;
}

const PAGE_SIZE = 50;

export function ObservabilityDashboardsTab({
  client,
}: ObservabilityDashboardsTabProps): React.JSX.Element {
  const [draftQuery, setDraftQuery] = useState("");
  const [appliedQuery, setAppliedQuery] = useState("");
  const [provider, setProvider] = useState("");
  const [serviceName, setServiceName] = useState("");
  const [namespace, setNamespace] = useState("");
  const [cursorStack, setCursorStack] = useState<readonly string[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);

  const canLoad = Boolean(client);
  const activeCursor = cursorStack.length > 0 ? cursorStack[cursorStack.length - 1] : undefined;
  const queryTooShort =
    draftQuery.trim().length > 0 && draftQuery.trim().length < OBSERVABILITY_ASSET_MIN_QUERY_LEN;

  const res = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Connect an Eshu API to list dashboards."));
      return loadObservabilityDashboards(
        client,
        {
          q: appliedQuery,
          provider: provider || undefined,
          serviceName: serviceName.trim() || undefined,
          namespace: namespace.trim() || undefined,
          cursor: activeCursor,
          limit: PAGE_SIZE,
        },
        { signal },
      );
    },
    [client, appliedQuery, provider, serviceName, namespace, activeCursor, retryNonce],
    {
      enabled: canLoad,
      fallbackError: "Failed to load observability dashboards.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  const rows = res.data?.rows ?? [];

  function submitSearch(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const trimmed = draftQuery.trim();
    if (trimmed.length > 0 && trimmed.length < OBSERVABILITY_ASSET_MIN_QUERY_LEN) return;
    setAppliedQuery(trimmed);
    setCursorStack([]);
  }

  return (
    <div className="obs-tab-body" data-testid="observability-dashboards-tab">
      <form className="obs-filter-bar" onSubmit={submitSearch}>
        <label className="obs-field obs-field-grow">
          <span>Search dashboard title (min 3 chars)</span>
          <input
            aria-label="Search dashboards"
            className="popover-input"
            onChange={(e) => setDraftQuery(e.target.value)}
            placeholder="e.g. Golden Signals, EKS, Postgres..."
            value={draftQuery}
          />
        </label>
        <label className="obs-field">
          <span>Provider</span>
          <select
            aria-label="Filter dashboards by provider"
            className="popover-input"
            onChange={(e) => {
              setProvider(e.target.value);
              setCursorStack([]);
            }}
            value={provider}
          >
            <option value="">All providers</option>
            <option value="grafana">Grafana</option>
            <option value="prometheus">Prometheus / Mimir</option>
          </select>
        </label>
        <label className="obs-field">
          <span>Service</span>
          <input
            aria-label="Filter dashboards by service"
            className="popover-input mono"
            onChange={(e) => {
              setServiceName(e.target.value);
              setCursorStack([]);
            }}
            placeholder="optional"
            value={serviceName}
          />
        </label>
        <label className="obs-field">
          <span>Namespace</span>
          <input
            aria-label="Filter dashboards by namespace"
            className="popover-input mono"
            onChange={(e) => {
              setNamespace(e.target.value);
              setCursorStack([]);
            }}
            placeholder="optional"
            value={namespace}
          />
        </label>
        <div className="obs-filter-actions">
          <button className="btn primary" disabled={!canLoad || queryTooShort} type="submit">
            Apply
          </button>
          {appliedQuery || provider || serviceName || namespace ? (
            <button
              className="btn ghost"
              onClick={() => {
                setDraftQuery("");
                setAppliedQuery("");
                setProvider("");
                setServiceName("");
                setNamespace("");
                setCursorStack([]);
              }}
              type="button"
            >
              Reset
            </button>
          ) : null}
        </div>
      </form>

      {queryTooShort ? (
        <p className="t-mut obs-hint">
          Enter at least {OBSERVABILITY_ASSET_MIN_QUERY_LEN} characters to filter dashboard titles.
        </p>
      ) : null}

      {res.error ? (
        <div className="obs-error-bar" role="alert">
          <span>
            <strong>Dashboards unavailable:</strong> {res.error}
          </span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      <Panel
        sub={`Page ${cursorStack.length + 1} · ${rows.length} dashboard${rows.length === 1 ? "" : "s"}${res.data?.truncated ? " · more available" : ""}`}
        title="Fleet dashboards"
      >
        {!canLoad ? (
          <p className="empty">Connect an Eshu API to inspect dashboards.</p>
        ) : res.loading && !res.data ? (
          <p className="empty" role="status">
            Loading observability dashboards...
          </p>
        ) : rows.length === 0 ? (
          <p className="empty">No observability dashboards match these filters.</p>
        ) : (
          <>
            <table className="tbl obs-table">
              <thead>
                <tr>
                  <th>Dashboard</th>
                  <th>Provider &amp; Folder</th>
                  <th>Service / Scope</th>
                  <th>Referenced metrics &amp; tags</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={`${row.scopeId}:${row.assetId}`}>
                    <td className="obs-wrap-cell">
                      <div style={{ fontWeight: 600 }}>{row.title}</div>
                      <div className="mono t-mut obs-subline">
                        {row.providerObjectUid || row.assetId}
                      </div>
                    </td>
                    <td className="obs-wrap-cell">
                      <div className="obs-badge-stack">
                        <Badge tone="neutral">{row.provider || "grafana"}</Badge>
                        {row.folderTitle ? <Badge tone="teal">{row.folderTitle}</Badge> : null}
                      </div>
                    </td>
                    <td className="obs-wrap-cell">
                      <div>{row.serviceName || "—"}</div>
                      {row.namespace || row.clusterName ? (
                        <div className="mono t-mut obs-subline">
                          {[row.namespace, row.clusterName].filter(Boolean).join(" · ")}
                        </div>
                      ) : null}
                    </td>
                    <td className="obs-wrap-cell">
                      {row.referencedMetrics.length > 0 ? (
                        <div className="mono obs-subline">
                          {row.referencedMetrics.slice(0, 4).join(", ")}
                          {row.referencedMetrics.length > 4
                            ? ` +${row.referencedMetrics.length - 4} more`
                            : ""}
                        </div>
                      ) : null}
                      {row.tags.length > 0 ? (
                        <div className="obs-badge-stack" style={{ marginTop: 4 }}>
                          {row.tags.slice(0, 5).map((tag) => (
                            <Badge key={tag} tone="neutral">
                              {tag}
                            </Badge>
                          ))}
                        </div>
                      ) : row.referencedMetrics.length === 0 ? (
                        <span className="t-mut">—</span>
                      ) : null}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>

            <div className="obs-pager">
              <span className="t-mut obs-subline">Page {cursorStack.length + 1}</span>
              <div className="obs-pager-btns">
                <button
                  className="btn ghost"
                  disabled={cursorStack.length === 0 || res.loading}
                  onClick={() => setCursorStack((cur) => cur.slice(0, -1))}
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn ghost"
                  disabled={!res.data?.truncated || !res.data.nextCursor || res.loading}
                  onClick={() => {
                    const next = res.data?.nextCursor;
                    if (next) setCursorStack((cur) => [...cur, next]);
                  }}
                  type="button"
                >
                  Next
                </button>
              </div>
            </div>
          </>
        )}
      </Panel>
    </div>
  );
}
