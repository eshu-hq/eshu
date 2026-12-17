// pages/observability/ObservabilityRulesTab.tsx
// Tab 3 (lazy): Alert rules, recording rules, and active alerts from
// GET /api/v0/observability/rules.

import { useState, type FormEvent } from "react";

import type { EshuApiClient } from "../../api/client";
import {
  loadObservabilityRules,
  OBSERVABILITY_ASSET_MIN_QUERY_LEN,
  type ObservabilityRuleKind,
} from "../../api/observabilityAssets";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ObservabilityRulesTabProps {
  readonly client?: EshuApiClient;
}

const PAGE_SIZE = 50;
const RULE_KINDS: readonly {
  readonly value: "" | ObservabilityRuleKind;
  readonly label: string;
}[] = [
  { value: "", label: "All rules & alerts" },
  { value: "active_alert", label: "Active alerts" },
  { value: "alert_rule", label: "Alert rules" },
  { value: "recording_rule", label: "Recording rules" },
];

export function ObservabilityRulesTab({ client }: ObservabilityRulesTabProps): React.JSX.Element {
  const [assetKind, setAssetKind] = useState<"" | ObservabilityRuleKind>("");
  const [draftQuery, setDraftQuery] = useState("");
  const [appliedQuery, setAppliedQuery] = useState("");
  const [stateFilter, setStateFilter] = useState("");
  const [severity, setSeverity] = useState("");
  const [provider, setProvider] = useState("");
  const [cursorStack, setCursorStack] = useState<readonly string[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);

  const canLoad = Boolean(client);
  const activeCursor = cursorStack.length > 0 ? cursorStack[cursorStack.length - 1] : undefined;
  const trimmedDraft = draftQuery.trim();
  const queryTooShort =
    trimmedDraft.length > 0 && [...trimmedDraft].length < OBSERVABILITY_ASSET_MIN_QUERY_LEN;

  const res = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Connect an Eshu API to inspect rules."));
      return loadObservabilityRules(
        client,
        {
          assetKind: assetKind || undefined,
          q: appliedQuery,
          state: stateFilter || undefined,
          severity: severity || undefined,
          provider: provider || undefined,
          cursor: activeCursor,
          limit: PAGE_SIZE,
        },
        { signal },
      );
    },
    [client, assetKind, appliedQuery, stateFilter, severity, provider, activeCursor, retryNonce],
    {
      enabled: canLoad,
      fallbackError: "Failed to load observability rules and alerts.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  const rows = res.data?.rows ?? [];
  const firingCount = rows.filter((r) => r.state.toLowerCase() === "firing").length;
  const critCount = rows.filter((r) => r.severity.toLowerCase() === "critical").length;
  const warnCount = rows.filter((r) => r.severity.toLowerCase() === "warning").length;

  function submitSearch(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (queryTooShort) return;
    setAppliedQuery(trimmedDraft);
    setCursorStack([]);
  }

  return (
    <div className="obs-tab-body" data-testid="observability-rules-tab">
      <div className="grid g-4">
        <StatTile
          color="var(--blue)"
          label="Rules & alerts shown"
          sub={res.data?.truncated ? "more pages available" : "current page"}
          value={res.data ? fmt(rows.length) : "—"}
        />
        <StatTile
          color="var(--crit)"
          label="Firing"
          sub="state = firing"
          value={res.data ? fmt(firingCount) : "—"}
        />
        <StatTile
          color="var(--crit)"
          label="Critical severity"
          sub="on this page"
          value={res.data ? fmt(critCount) : "—"}
        />
        <StatTile
          color="var(--ember)"
          label="Warning severity"
          sub="on this page"
          value={res.data ? fmt(warnCount) : "—"}
        />
      </div>

      <div aria-label="Rule kind filter" className="obs-pill-row" role="group">
        {RULE_KINDS.map((kind) => (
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
          <span>Search rule name (min 3 chars)</span>
          <input
            className="popover-input"
            onChange={(e) => setDraftQuery(e.target.value)}
            placeholder="e.g. HighErrorRate, PodCrashLooping..."
            value={draftQuery}
          />
        </label>
        <label className="obs-field">
          <span>State</span>
          <select
            className="popover-input"
            onChange={(e) => {
              setStateFilter(e.target.value);
              setCursorStack([]);
            }}
            value={stateFilter}
          >
            <option value="">All states</option>
            <option value="firing">Firing</option>
            <option value="pending">Pending</option>
            <option value="inactive">Inactive</option>
          </select>
        </label>
        <label className="obs-field">
          <span>Severity</span>
          <select
            className="popover-input"
            onChange={(e) => {
              setSeverity(e.target.value);
              setCursorStack([]);
            }}
            value={severity}
          >
            <option value="">All severities</option>
            <option value="critical">Critical</option>
            <option value="warning">Warning</option>
            <option value="info">Info</option>
          </select>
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
            <option value="prometheus">Prometheus</option>
            <option value="mimir">Mimir</option>
            <option value="grafana">Grafana</option>
            <option value="loki">Loki</option>
          </select>
        </label>
        <div className="obs-filter-actions">
          <button className="btn primary" disabled={!canLoad || queryTooShort} type="submit">
            Apply
          </button>
          {appliedQuery || assetKind || stateFilter || severity || provider ? (
            <button
              className="btn ghost"
              onClick={() => {
                setAssetKind("");
                setDraftQuery("");
                setAppliedQuery("");
                setStateFilter("");
                setSeverity("");
                setProvider("");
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
          Enter at least {OBSERVABILITY_ASSET_MIN_QUERY_LEN} characters to filter rule names.
        </p>
      ) : null}

      {res.error ? (
        <div className="obs-error-bar" role="alert">
          <span>
            <strong>Rules unavailable:</strong> {res.error}
          </span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      <Panel
        sub={`Page ${cursorStack.length + 1} · ${rows.length} row${rows.length === 1 ? "" : "s"}${res.data?.truncated ? " · more available" : ""}`}
        title="Rules & active alerts"
      >
        {!canLoad ? (
          <p className="empty">Connect an Eshu API to inspect rules and alerts.</p>
        ) : res.loading && !res.data ? (
          <p className="empty" role="status">
            Loading observability rules...
          </p>
        ) : res.error && rows.length === 0 ? (
          <p className="empty">Failed to load: {res.error}</p>
        ) : rows.length === 0 ? (
          <p className="empty">No observability rules or alerts match these filters.</p>
        ) : (
          <div
            aria-label="Observability rules and alerts table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="tbl obs-table">
              <thead>
                <tr>
                  <th>Rule / Alert</th>
                  <th>Kind &amp; Provider</th>
                  <th>State &amp; Severity</th>
                  <th>Service / Namespace</th>
                  <th>Metrics</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((row) => (
                  <tr key={`${row.scopeId}:${row.assetId}`}>
                    <td className="obs-wrap-cell">
                      <div style={{ fontWeight: 600 }}>{row.title}</div>
                      {row.folderTitle ? (
                        <div className="t-mut obs-subline">{row.folderTitle}</div>
                      ) : null}
                    </td>
                    <td>
                      <div className="obs-badge-stack">
                        <Badge tone="neutral">{row.assetKind.replace(/_/g, " ")}</Badge>
                        {row.provider ? <Badge tone="neutral">{row.provider}</Badge> : null}
                      </div>
                    </td>
                    <td>
                      <div className="obs-badge-stack">
                        {row.state ? <Badge tone={stateTone(row.state)}>{row.state}</Badge> : null}
                        {row.severity ? (
                          <Badge tone={severityTone(row.severity)}>{row.severity}</Badge>
                        ) : null}
                        {!row.state && !row.severity ? <span className="t-mut">—</span> : null}
                      </div>
                    </td>
                    <td className="obs-wrap-cell">
                      <div>{row.serviceName || "—"}</div>
                      {row.namespace ? (
                        <div className="mono t-mut obs-subline">{row.namespace}</div>
                      ) : null}
                    </td>
                    <td className="mono obs-wrap-cell obs-subline">
                      {row.referencedMetrics.length > 0
                        ? row.referencedMetrics.slice(0, 3).join(", ")
                        : "—"}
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

function stateTone(state: string): "crit" | "warn" | "teal" | "neutral" {
  const s = state.toLowerCase();
  if (s === "firing" || s === "down") return "crit";
  if (s === "pending") return "warn";
  if (s === "inactive" || s === "up") return "teal";
  return "neutral";
}

function severityTone(sev: string): "crit" | "warn" | "neutral" {
  const s = sev.toLowerCase();
  if (s === "critical" || s === "high" || s === "page") return "crit";
  if (s === "warning" || s === "medium") return "warn";
  return "neutral";
}
