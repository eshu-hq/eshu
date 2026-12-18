// pages/incidents/IncidentsFleetTab.tsx
// Tab 1 (default on bare /incidents): Fleet incidents from GET /api/v0/incidents
// with server-side filters and opaque keyset cursor pagination.

import { useState, type FormEvent } from "react";

import type { EshuApiClient } from "../../api/client";
import {
  INCIDENT_FLEET_MIN_QUERY_LEN,
  isIncidentQueryTooShort,
  loadFleetIncidents,
  type FleetIncidentRow,
} from "../../api/incidentFleet";
import { Badge, Panel } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface IncidentsFleetTabProps {
  readonly client?: EshuApiClient;
  readonly live: boolean;
  readonly initialServiceId?: string;
  readonly initialEscalationPolicyId?: string;
  readonly onInspectIncident: (row: FleetIncidentRow) => void;
}

const PAGE_SIZE = 50;

export function IncidentsFleetTab({
  client,
  live,
  initialServiceId = "",
  initialEscalationPolicyId = "",
  onInspectIncident,
}: IncidentsFleetTabProps): React.JSX.Element {
  const [draftQuery, setDraftQuery] = useState("");
  const [appliedQuery, setAppliedQuery] = useState("");
  const [status, setStatus] = useState("");
  const [urgency, setUrgency] = useState("");
  const [draftServiceFilter, setDraftServiceFilter] = useState(initialServiceId);
  const [appliedServiceFilter, setAppliedServiceFilter] = useState(initialServiceId);
  const [policyFilter, setPolicyFilter] = useState(initialEscalationPolicyId);
  const [cursorStack, setCursorStack] = useState<readonly string[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);

  const canLoad = live && client !== undefined;
  const activeCursor = cursorStack.length > 0 ? cursorStack[cursorStack.length - 1] : undefined;

  const res = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Live Eshu API connection unavailable."));
      return loadFleetIncidents(
        client,
        {
          q: appliedQuery,
          status: status || undefined,
          urgency: urgency || undefined,
          serviceId: appliedServiceFilter.trim() || undefined,
          escalationPolicyId: policyFilter.trim() || undefined,
          cursor: activeCursor,
          limit: PAGE_SIZE,
        },
        { signal },
      );
    },
    [
      client,
      appliedQuery,
      status,
      urgency,
      appliedServiceFilter,
      policyFilter,
      activeCursor,
      retryNonce,
    ],
    {
      enabled: canLoad,
      fallbackError: "Failed to load fleet incidents.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  const rows = res.data?.rows ?? [];
  const triggeredCount = rows.filter((r) => r.status.toLowerCase() === "triggered").length;
  const highUrgencyCount = rows.filter((r) => r.urgency.toLowerCase() === "high").length;
  const alertTotal = rows.reduce((sum, r) => sum + r.alertCount, 0);
  const trimmedDraftQuery = draftQuery.trim();
  const queryTooShort = isIncidentQueryTooShort(draftQuery);

  function applySearch(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (queryTooShort) return;
    setAppliedQuery(trimmedDraftQuery);
    setAppliedServiceFilter(draftServiceFilter.trim());
    setCursorStack([]);
  }

  function resetFilters(): void {
    setDraftQuery("");
    setAppliedQuery("");
    setStatus("");
    setUrgency("");
    setDraftServiceFilter("");
    setAppliedServiceFilter("");
    setPolicyFilter("");
    setCursorStack([]);
  }

  const hasFilters = Boolean(
    appliedQuery || status || urgency || appliedServiceFilter.trim() || policyFilter.trim(),
  );

  return (
    <div className="inc-tab-body" data-testid="incidents-fleet-tab">
      <StudioBentoStrip
        ariaLabel="Fleet incidents posture"
        tiles={[
          {
            id: "incidents-shown",
            kicker: "Incidents shown",
            sub: res.data?.truncated ? "more pages available" : "current page",
            tone: "teal",
            value: res.data ? fmt(rows.length) : "—",
          },
          {
            id: "triggered",
            kicker: "Triggered",
            sub: "on this page",
            tone: "crit",
            value: res.data ? fmt(triggeredCount) : "—",
          },
          {
            id: "high-urgency",
            kicker: "High urgency",
            sub: "on this page",
            tone: "ember",
            value: res.data ? fmt(highUrgencyCount) : "—",
          },
          {
            id: "triggering-alerts",
            kicker: "Triggering alerts",
            sub: "associated alerts",
            tone: "violet",
            value: res.data ? fmt(alertTotal) : "—",
          },
        ]}
      />

      <form className="inc-filter-bar" onSubmit={applySearch}>
        <label className="inc-field inc-field-grow">
          <span>Search title (min 3 chars)</span>
          <input
            className="popover-input"
            onChange={(e) => setDraftQuery(e.target.value)}
            placeholder="e.g. latency, timeout, error rate..."
            value={draftQuery}
          />
        </label>
        <label className="inc-field">
          <span>Status</span>
          <select
            className="popover-input"
            onChange={(e) => {
              setStatus(e.target.value);
              setCursorStack([]);
            }}
            value={status}
          >
            <option value="">All statuses</option>
            <option value="triggered">Triggered</option>
            <option value="acknowledged">Acknowledged</option>
            <option value="resolved">Resolved</option>
          </select>
        </label>
        <label className="inc-field">
          <span>Urgency</span>
          <select
            className="popover-input"
            onChange={(e) => {
              setUrgency(e.target.value);
              setCursorStack([]);
            }}
            value={urgency}
          >
            <option value="">All urgencies</option>
            <option value="high">High</option>
            <option value="low">Low</option>
          </select>
        </label>
        <label className="inc-field">
          <span>Filter by service ID</span>
          <input
            className="popover-input mono"
            onChange={(e) => setDraftServiceFilter(e.target.value)}
            placeholder="optional"
            value={draftServiceFilter}
          />
        </label>
        <div className="inc-filter-actions">
          <button className="btn primary" disabled={!canLoad || queryTooShort} type="submit">
            Apply
          </button>
          {hasFilters ? (
            <button className="btn ghost" onClick={resetFilters} type="button">
              Reset
            </button>
          ) : null}
        </div>
      </form>

      {queryTooShort ? (
        <p className="t-mut inc-hint">
          Enter at least {INCIDENT_FLEET_MIN_QUERY_LEN} characters to filter incident titles.
        </p>
      ) : null}

      {policyFilter ? (
        <div className="inc-active-chip-row">
          <Badge tone="neutral">Escalation policy: {policyFilter}</Badge>
          <button
            className="btn ghost"
            onClick={() => {
              setPolicyFilter("");
              setCursorStack([]);
            }}
            type="button"
          >
            Clear policy filter
          </button>
        </div>
      ) : null}

      {res.error ? (
        <div className="inc-error-bar" role="alert">
          <span>
            <strong>Fleet incidents unavailable:</strong> {res.error}
          </span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      <Panel
        title="Observed incidents"
        sub={
          res.data
            ? `Page ${cursorStack.length + 1} · ${rows.length} row${rows.length === 1 ? "" : "s"}${res.data.truncated ? " · more available" : ""}`
            : canLoad
              ? "Loading fleet incidents..."
              : "Connect live API"
        }
      >
        {!canLoad ? (
          <p className="empty">Live Eshu API connection unavailable.</p>
        ) : res.loading && !res.data ? (
          <p className="empty" role="status">
            Loading observed incidents...
          </p>
        ) : rows.length === 0 ? (
          <>
            <p className="empty">
              No observed incidents match these filters. Run the PagerDuty collector or widen
              filters.
            </p>
            {cursorStack.length > 0 ? (
              <div className="inc-pager">
                <span className="t-mut inc-subline">Page {cursorStack.length + 1}</span>
                <div className="inc-pager-btns">
                  <button
                    className="btn ghost"
                    disabled={res.loading}
                    onClick={() => setCursorStack((cur) => cur.slice(0, -1))}
                    type="button"
                  >
                    Previous
                  </button>
                </div>
              </div>
            ) : null}
          </>
        ) : (
          <>
            <div
              aria-label="Incidents table"
              className="inc-table-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl inc-table">
                <thead>
                  <tr>
                    <th>Incident</th>
                    <th>Status</th>
                    <th>Service &amp; Policy</th>
                    <th>Teams</th>
                    <th className="num">Alerts</th>
                    <th>Created</th>
                    <th className="num">Context</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => (
                    <tr key={`${row.scopeId}:${row.provider}:${row.incidentId}`}>
                      <td className="inc-wrap-cell">
                        <div style={{ fontWeight: 600 }}>{row.title}</div>
                        <div className="mono t-mut inc-subline">
                          {row.incidentNumber ? `#${row.incidentNumber} · ` : ""}
                          {row.incidentId}
                          {row.triggeredByRule ? ` · rule: ${row.triggeredByRule}` : ""}
                        </div>
                      </td>
                      <td>
                        <div className="inc-badge-stack">
                          <Badge tone={statusTone(row.status)}>{row.status}</Badge>
                          {row.urgency ? (
                            <Badge tone={row.urgency === "high" ? "warn" : "neutral"}>
                              {row.urgency}
                            </Badge>
                          ) : null}
                        </div>
                      </td>
                      <td className="inc-wrap-cell">
                        <div>{row.serviceName || row.serviceId || "—"}</div>
                        {row.escalationPolicyName || row.escalationPolicyId ? (
                          <div className="t-mut inc-subline">
                            {row.escalationPolicyName || row.escalationPolicyId}
                          </div>
                        ) : null}
                      </td>
                      <td className="inc-wrap-cell">
                        {row.teamNames.length > 0 ? row.teamNames.join(", ") : "—"}
                      </td>
                      <td className="mono num">{fmt(row.alertCount)}</td>
                      <td className="mono inc-subline">
                        {formatTimestamp(row.createdAt || row.observedAt)}
                      </td>
                      <td className="num">
                        <button
                          className="btn ghost"
                          onClick={() => onInspectIncident(row)}
                          type="button"
                        >
                          Inspect →
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className="inc-pager">
              <span className="t-mut inc-subline">
                Page {cursorStack.length + 1} · showing {rows.length} of up to{" "}
                {res.data?.limit ?? PAGE_SIZE} per page
              </span>
              <div className="inc-pager-btns">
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

function statusTone(status: string): "crit" | "warn" | "teal" | "neutral" {
  const s = status.toLowerCase();
  if (s === "triggered") return "crit";
  if (s === "acknowledged" || s === "investigating") return "warn";
  if (s === "resolved") return "teal";
  return "neutral";
}

function formatTimestamp(ts: string): string {
  if (!ts) return "—";
  const parsed = new Date(ts);
  if (Number.isNaN(parsed.getTime())) return ts;
  return `${parsed.toISOString().slice(0, 19).replace("T", " ")} UTC`;
}
