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
  const [draftServiceName, setDraftServiceName] = useState("");
  const [appliedServiceName, setAppliedServiceName] = useState("");
  const [draftNamespace, setDraftNamespace] = useState("");
  const [appliedNamespace, setAppliedNamespace] = useState("");
  const [cursorStack, setCursorStack] = useState<readonly string[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);

  const canLoad = Boolean(client);
  const activeCursor = cursorStack.length > 0 ? cursorStack[cursorStack.length - 1] : undefined;
  const trimmedDraft = draftQuery.trim();
  const queryTooShort =
    trimmedDraft.length > 0 && [...trimmedDraft].length < OBSERVABILITY_ASSET_MIN_QUERY_LEN;

  const res = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Connect an Eshu API to list dashboards."));
      return loadObservabilityDashboards(
        client,
        {
          q: appliedQuery,
          provider: provider || undefined,
          serviceName: appliedServiceName || undefined,
          namespace: appliedNamespace || undefined,
          cursor: activeCursor,
          limit: PAGE_SIZE,
        },
        { signal },
      );
    },
    [
      client,
      appliedQuery,
      provider,
      appliedServiceName,
      appliedNamespace,
      activeCursor,
      retryNonce,
    ],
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
    if (queryTooShort) return;
    setAppliedQuery(trimmedDraft);
    setAppliedServiceName(draftServiceName.trim());
    setAppliedNamespace(draftNamespace.trim());
    setCursorStack([]);
  }

  return (
    <div className="obs-tab-body" data-testid="observability-dashboards-tab">
      <form className="obs-filter-bar" onSubmit={submitSearch}>
        <label className="obs-field obs-field-grow">
          <span>Search dashboard title (min 3 chars)</span>
          <input
            className="popover-input"
            onChange={(e) => setDraftQuery(e.target.value)}
            placeholder="e.g. Golden Signals, EKS, Postgres..."
            value={draftQuery}
          />
        </label>
        <label className="obs-field">
          <span>Provider</span>
          <select
            className="popover-input"
            onChange={(e) => {
              setProvider(e.target.value);
              setCursorStack([]);
            }}
            value={provider}
          >
            <option value="">All providers</option>
            <option value="grafana">Grafana</option>
            <option value="prometheus">Prometheus</option>
            <option value="mimir">Mimir</option>
          </select>
        </label>
        <label className="obs-field">
          <span>Service</span>
          <input
            className="popover-input mono"
            onChange={(e) => setDraftServiceName(e.target.value)}
            placeholder="optional"
            value={draftServiceName}
          />
        </label>
        <label className="obs-field">
          <span>Namespace</span>
          <input
            className="popover-input mono"
            onChange={(e) => setDraftNamespace(e.target.value)}
            placeholder="optional"
            value={draftNamespace}
          />
        </label>
        <div className="obs-filter-actions">
          <button className="btn primary" disabled={!canLoad || queryTooShort} type="submit">
            Apply
          </button>
          {appliedQuery || provider || appliedServiceName || appliedNamespace ? (
            <button
              className="btn ghost"
              onClick={() => {
                setDraftQuery("");
                setAppliedQuery("");
                setProvider("");
                setDraftServiceName("");
                setAppliedServiceName("");
                setDraftNamespace("");
                setAppliedNamespace("");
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
        ) : res.error && rows.length === 0 ? (
          <p className="empty">Failed to load: {res.error}</p>
        ) : rows.length === 0 ? (
          <p className="empty">No observability dashboards match these filters.</p>
        ) : (
          <div
            aria-label="Observability dashboards table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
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
                        {row.provider ? (
                          <Badge tone="neutral">{row.provider}</Badge>
                        ) : (
                          <span className="t-mut">—</span>
                        )}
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
                          {row.tags.slice(0, 5).map((tag, idx) => (
                            <Badge key={`${tag}-${idx}`} tone="neutral">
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
          </div>
        )}

        {rows.length > 0 || cursorStack.length > 0 ? (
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
        ) : null}
      </Panel>
    </div>
  );
}
