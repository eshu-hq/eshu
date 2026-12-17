// pages/incidents/IncidentsOnCallTab.tsx
// Tab 4: Lazy-loaded On-Call Schedules from GET /api/v0/incidents/oncall.
// Responders are redacted by construction on the backend (display names, user
// IDs, escalation levels, and shift timestamps only; never phone/email/SMS).

import { useState, type FormEvent } from "react";

import type { EshuApiClient } from "../../api/client";
import { isIncidentQueryTooShort, loadOnCallSchedules } from "../../api/incidentFleet";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface IncidentsOnCallTabProps {
  readonly client?: EshuApiClient;
  readonly live: boolean;
}

const PAGE_SIZE = 50;

export function IncidentsOnCallTab({ client, live }: IncidentsOnCallTabProps): React.JSX.Element {
  const [draftQuery, setDraftQuery] = useState("");
  const [appliedQuery, setAppliedQuery] = useState("");
  const [cursorStack, setCursorStack] = useState<readonly string[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);

  const canLoad = live && client !== undefined;
  const activeCursor = cursorStack.length > 0 ? cursorStack[cursorStack.length - 1] : undefined;
  const queryTooShort = isIncidentQueryTooShort(draftQuery);

  const res = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Live Eshu API connection unavailable."));
      return loadOnCallSchedules(
        client,
        {
          q: appliedQuery,
          cursor: activeCursor,
          limit: PAGE_SIZE,
        },
        { signal },
      );
    },
    [client, appliedQuery, activeCursor, retryNonce],
    {
      enabled: canLoad,
      fallbackError: "Failed to load on-call schedules.",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );

  const rows = res.data?.rows ?? [];

  function submitSearch(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (isIncidentQueryTooShort(draftQuery)) return;
    setAppliedQuery(draftQuery.trim());
    setCursorStack([]);
  }

  return (
    <div className="inc-tab-body" data-testid="incidents-oncall-tab">
      <form className="inc-filter-bar" onSubmit={submitSearch}>
        <label className="inc-field inc-field-grow">
          <span>Search schedule name (min 3 chars)</span>
          <input
            className="popover-input"
            onChange={(e) => setDraftQuery(e.target.value)}
            placeholder="e.g. Platform Primary, Payments..."
            value={draftQuery}
          />
        </label>
        <div className="inc-filter-actions">
          <button className="btn primary" disabled={!canLoad || queryTooShort} type="submit">
            Apply
          </button>
          {appliedQuery ? (
            <button
              className="btn ghost"
              onClick={() => {
                setDraftQuery("");
                setAppliedQuery("");
                setCursorStack([]);
              }}
              type="button"
            >
              Reset
            </button>
          ) : null}
        </div>
      </form>

      {res.error ? (
        <div className="inc-error-bar" role="alert">
          <span>
            <strong>On-call schedules unavailable:</strong> {res.error}
          </span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      <Panel
        title="On-call schedules & active responders"
        sub="Display names and shift windows only — contact endpoints are never stored or exposed."
      >
        {!canLoad ? (
          <p className="empty">Live Eshu API connection unavailable.</p>
        ) : res.loading && !res.data ? (
          <p className="empty" role="status">
            Loading on-call schedules...
          </p>
        ) : rows.length === 0 ? (
          <>
            <p className="empty">No on-call schedules observed for this filter.</p>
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
              aria-label="On-call schedules table"
              className="inc-table-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl inc-table">
                <thead>
                  <tr>
                    <th>Schedule</th>
                    <th>Time zone</th>
                    <th>Teams</th>
                    <th>Current on-call responders</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((sched) => (
                    <tr key={`${sched.scopeId}:${sched.scheduleId}`}>
                      <td className="inc-wrap-cell">
                        <div style={{ fontWeight: 600 }}>{sched.name}</div>
                        <div className="mono t-mut inc-subline">{sched.scheduleId}</div>
                      </td>
                      <td className="mono inc-subline">{sched.timeZone || "—"}</td>
                      <td className="inc-wrap-cell">
                        {sched.teamNames.length > 0 ? sched.teamNames.join(", ") : "—"}
                      </td>
                      <td className="inc-wrap-cell">
                        {sched.currentOnCalls.length === 0 ? (
                          <span className="t-mut">No active shift observed</span>
                        ) : (
                          <div className="inc-oncall-list">
                            {sched.currentOnCalls.map((resp, idx) => (
                              <div
                                className="inc-oncall-item"
                                key={`${resp.userId}:${resp.escalationPolicyId}:${idx}`}
                              >
                                <Badge tone="teal">
                                  {resp.escalationLevel !== null
                                    ? `L${resp.escalationLevel}`
                                    : "On-call"}
                                </Badge>
                                <strong>{resp.displayName}</strong>
                                {resp.end ? (
                                  <span className="mono t-mut inc-subline">
                                    until {formatUtcTimestamp(resp.end)}
                                  </span>
                                ) : null}
                              </div>
                            ))}
                          </div>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            <div className="inc-pager">
              <span className="t-mut inc-subline">Page {cursorStack.length + 1}</span>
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

function formatUtcTimestamp(ts: string): string {
  const parsed = new Date(ts);
  if (Number.isNaN(parsed.getTime())) return ts;
  return `${parsed.toISOString().slice(0, 16).replace("T", " ")} UTC`;
}
