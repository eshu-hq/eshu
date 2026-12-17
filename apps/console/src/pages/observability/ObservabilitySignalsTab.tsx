// pages/observability/ObservabilitySignalsTab.tsx
// Tab 4 (lazy): Log streams, traced services, service graph edges, and scrape
// targets from GET /api/v0/observability/signals.

import { useState, type FormEvent } from "react";

import type { EshuApiClient } from "../../api/client";
import {
  loadObservabilitySignals,
  OBSERVABILITY_ASSET_MIN_QUERY_LEN,
  type ObservabilitySignalKind,
} from "../../api/observabilityAssets";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ObservabilitySignalsTabProps {
  readonly client?: EshuApiClient;
}

const PAGE_SIZE = 50;
const SIGNAL_KINDS: readonly {
  readonly value: "" | ObservabilitySignalKind;
  readonly label: string;
}[] = [
  { value: "", label: "All signals" },
  { value: "log_stream", label: "Log streams" },
  { value: "traced_service", label: "Traced services" },
  { value: "service_graph_edge", label: "Service graph edges" },
  { value: "scrape_target", label: "Scrape targets" },
];

export function ObservabilitySignalsTab({
  client,
}: ObservabilitySignalsTabProps): React.JSX.Element {
  const [assetKind, setAssetKind] = useState<"" | ObservabilitySignalKind>("");
  const [draftQuery, setDraftQuery] = useState("");
  const [appliedQuery, setAppliedQuery] = useState("");
  const [provider, setProvider] = useState("");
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
      if (!client) return Promise.reject(new Error("Connect an Eshu API to inspect signals."));
      return loadObservabilitySignals(
        client,
        {
          assetKind: assetKind || undefined,
          q: appliedQuery,
          provider: provider || undefined,
          namespace: appliedNamespace || undefined,
          cursor: activeCursor,
          limit: PAGE_SIZE,
        },
        { signal },
      );
    },
    [client, assetKind, appliedQuery, provider, appliedNamespace, activeCursor, retryNonce],
    {
      enabled: canLoad,
      fallbackError: "Failed to load observability signals.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  const rows = res.data?.rows ?? [];

  function submitSearch(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (queryTooShort) return;
    setAppliedQuery(trimmedDraft);
    setAppliedNamespace(draftNamespace.trim());
    setCursorStack([]);
  }

  return (
    <div className="obs-tab-body" data-testid="observability-signals-tab">
      <div aria-label="Signal kind filter" className="obs-pill-row" role="group">
        {SIGNAL_KINDS.map((kind) => (
          <button
            aria-pressed={assetKind === kind.value}
            className={`obs-pill ${assetKind === kind.value ? "active" : ""}`}
            key={kind.value || "all"}
            onClick={() => {
              setAssetKind(kind.value);
              setCursorStack([]);
            }}
            type="button"
          >
            {kind.label}
          </button>
        ))}
      </div>

      <form className="obs-filter-bar" onSubmit={submitSearch}>
        <label className="obs-field obs-field-grow">
          <span>Search signal name (min 3 chars)</span>
          <input
            className="popover-input"
            onChange={(e) => setDraftQuery(e.target.value)}
            placeholder="e.g. checkout-api, ingress-nginx..."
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
            <option value="loki">Loki</option>
            <option value="tempo">Tempo</option>
            <option value="prometheus">Prometheus</option>
            <option value="mimir">Mimir</option>
            <option value="grafana">Grafana</option>
          </select>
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
          {appliedQuery || assetKind || provider || appliedNamespace ? (
            <button
              className="btn ghost"
              onClick={() => {
                setAssetKind("");
                setDraftQuery("");
                setAppliedQuery("");
                setProvider("");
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
          Enter at least {OBSERVABILITY_ASSET_MIN_QUERY_LEN} characters to filter signal names.
        </p>
      ) : null}

      {res.error ? (
        <div className="obs-error-bar" role="alert">
          <span>
            <strong>Signals unavailable:</strong> {res.error}
          </span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      <Panel
        sub={`Page ${cursorStack.length + 1} · ${rows.length} signal${rows.length === 1 ? "" : "s"}${res.data?.truncated ? " · more available" : ""}`}
        title="Observed telemetry signals"
      >
        {!canLoad ? (
          <p className="empty">Connect an Eshu API to inspect telemetry signals.</p>
        ) : res.loading && !res.data ? (
          <p className="empty" role="status">
            Loading observability signals...
          </p>
        ) : res.error && rows.length === 0 ? (
          <p className="empty">Failed to load: {res.error}</p>
        ) : rows.length === 0 ? (
          <p className="empty">No observability signals match these filters.</p>
        ) : (
          <div
            aria-label="Observability signals table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="tbl obs-table">
              <thead>
                <tr>
                  <th>Signal</th>
                  <th>Kind &amp; Provider</th>
                  <th>Service / Namespace</th>
                  <th>State &amp; Instance</th>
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
                    <td>
                      <div className="obs-badge-stack">
                        <Badge tone="neutral">{row.assetKind.replace(/_/g, " ")}</Badge>
                        {row.provider ? <Badge tone="teal">{row.provider}</Badge> : null}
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
                      <div className="obs-badge-stack">
                        {row.state ? (
                          <Badge tone={row.state.toLowerCase() === "down" ? "crit" : "teal"}>
                            {row.state}
                          </Badge>
                        ) : null}
                        {row.sourceInstanceId ? (
                          <span className="mono t-mut obs-subline">{row.sourceInstanceId}</span>
                        ) : null}
                      </div>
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
