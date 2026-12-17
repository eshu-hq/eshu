// pages/incidents/IncidentsServicesTab.tsx
// Tab 3: Lazy-loaded PagerDuty Services & Escalation Policies from
// GET /api/v0/incidents/services and GET /api/v0/incidents/escalation-policies.

import { useState, type FormEvent } from "react";

import type { EshuApiClient } from "../../api/client";
import {
  isIncidentQueryTooShort,
  loadEscalationPolicies,
  loadPagerDutyServices,
} from "../../api/incidentFleet";
import { Badge, Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface IncidentsServicesTabProps {
  readonly client?: EshuApiClient;
  readonly live: boolean;
  readonly onFilterIncidentsByService: (serviceId: string) => void;
  readonly onFilterIncidentsByPolicy: (policyId: string) => void;
}

type SubView = "services" | "policies";
const PAGE_SIZE = 50;

export function IncidentsServicesTab({
  client,
  live,
  onFilterIncidentsByService,
  onFilterIncidentsByPolicy,
}: IncidentsServicesTabProps): React.JSX.Element {
  const [subView, setSubView] = useState<SubView>("services");
  const [draftQuery, setDraftQuery] = useState("");
  const [appliedQuery, setAppliedQuery] = useState("");
  const [serviceType, setServiceType] = useState("");
  const [cursorStack, setCursorStack] = useState<readonly string[]>([]);
  const [retryNonce, setRetryNonce] = useState(0);

  const canLoad = live && client !== undefined;
  const activeCursor = cursorStack.length > 0 ? cursorStack[cursorStack.length - 1] : undefined;
  const queryTooShort = isIncidentQueryTooShort(draftQuery);

  const servicesRes = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Live Eshu API connection unavailable."));
      return loadPagerDutyServices(
        client,
        {
          q: appliedQuery,
          serviceType: serviceType || undefined,
          cursor: activeCursor,
          limit: PAGE_SIZE,
        },
        { signal },
      );
    },
    [client, subView, appliedQuery, serviceType, activeCursor, retryNonce],
    {
      enabled: canLoad && subView === "services",
      fallbackError: "Failed to load PagerDuty services.",
      initialLoading: canLoad && subView === "services",
      resetDataOnReload: true,
    },
  );

  const policiesRes = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Live Eshu API connection unavailable."));
      return loadEscalationPolicies(
        client,
        {
          q: appliedQuery,
          cursor: activeCursor,
          limit: PAGE_SIZE,
        },
        { signal },
      );
    },
    [client, subView, appliedQuery, activeCursor, retryNonce],
    {
      enabled: canLoad && subView === "policies",
      fallbackError: "Failed to load escalation policies.",
      initialLoading: canLoad && subView === "policies",
      resetDataOnReload: true,
    },
  );

  function switchSubView(next: SubView): void {
    if (next === subView) return;
    setSubView(next);
    setCursorStack([]);
  }

  function submitSearch(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    if (isIncidentQueryTooShort(draftQuery)) return;
    setAppliedQuery(draftQuery.trim());
    setCursorStack([]);
  }

  const activeRes = subView === "services" ? servicesRes : policiesRes;
  const truncated = activeRes.data?.truncated ?? false;
  const nextCursor = activeRes.data?.nextCursor ?? "";

  return (
    <div className="inc-tab-body" data-testid="incidents-services-tab">
      <div className="inc-subtabs" role="group" aria-label="Services and escalation view">
        <button
          aria-pressed={subView === "services"}
          className={`inc-pill ${subView === "services" ? "active" : ""}`}
          onClick={() => switchSubView("services")}
          type="button"
        >
          PagerDuty Services
        </button>
        <button
          aria-pressed={subView === "policies"}
          className={`inc-pill ${subView === "policies" ? "active" : ""}`}
          onClick={() => switchSubView("policies")}
          type="button"
        >
          Escalation Policies
        </button>
      </div>

      <form className="inc-filter-bar" onSubmit={submitSearch}>
        <label className="inc-field inc-field-grow">
          <span>Search name (min 3 chars)</span>
          <input
            className="popover-input"
            onChange={(e) => setDraftQuery(e.target.value)}
            placeholder={subView === "services" ? "Service name..." : "Escalation policy name..."}
            value={draftQuery}
          />
        </label>
        {subView === "services" ? (
          <label className="inc-field">
            <span>Service type</span>
            <select
              className="popover-input"
              onChange={(e) => {
                setServiceType(e.target.value);
                setCursorStack([]);
              }}
              value={serviceType}
            >
              <option value="">All types</option>
              <option value="service">Technical service</option>
              <option value="business_service">Business service</option>
            </select>
          </label>
        ) : null}
        <div className="inc-filter-actions">
          <button className="btn primary" disabled={!canLoad || queryTooShort} type="submit">
            Apply
          </button>
          {appliedQuery || serviceType ? (
            <button
              className="btn ghost"
              onClick={() => {
                setDraftQuery("");
                setAppliedQuery("");
                setServiceType("");
                setCursorStack([]);
              }}
              type="button"
            >
              Reset
            </button>
          ) : null}
        </div>
      </form>

      {activeRes.error ? (
        <div className="inc-error-bar" role="alert">
          <span>
            <strong>Failed to load:</strong> {activeRes.error}
          </span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      {subView === "services" ? (
        <Panel
          title="PagerDuty services"
          sub={`Page ${cursorStack.length + 1} · ${servicesRes.data?.rows.length ?? 0} rows`}
        >
          {!canLoad ? (
            <p className="empty">Live Eshu API connection unavailable.</p>
          ) : servicesRes.loading && !servicesRes.data ? (
            <p className="empty" role="status">
              Loading PagerDuty services...
            </p>
          ) : (servicesRes.data?.rows.length ?? 0) === 0 ? (
            <p className="empty">No PagerDuty services observed for this filter.</p>
          ) : (
            <div
              aria-label="PagerDuty services table"
              className="inc-table-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl inc-table">
                <thead>
                  <tr>
                    <th>Service</th>
                    <th>Status &amp; Match</th>
                    <th>Escalation policy</th>
                    <th>Teams</th>
                    <th className="num">Incidents</th>
                  </tr>
                </thead>
                <tbody>
                  {(servicesRes.data?.rows ?? []).map((svc) => (
                    <tr key={`${svc.scopeId}:${svc.serviceId}`}>
                      <td className="inc-wrap-cell">
                        <div style={{ fontWeight: 600 }}>{svc.name}</div>
                        <div className="mono t-mut inc-subline">
                          {svc.serviceId} · {svc.entityKind}
                        </div>
                        {svc.description ? (
                          <div className="t-mut inc-subline">{svc.description}</div>
                        ) : null}
                      </td>
                      <td>
                        <div className="inc-badge-stack">
                          {svc.status ? <Badge tone="neutral">{svc.status}</Badge> : null}
                          {svc.declaredMatchState ? (
                            <Badge tone={svc.declaredMatchState === "matched" ? "teal" : "warn"}>
                              {svc.declaredMatchState}
                            </Badge>
                          ) : null}
                        </div>
                      </td>
                      <td className="inc-wrap-cell">
                        {svc.escalationPolicyName || svc.escalationPolicyId || "—"}
                      </td>
                      <td className="inc-wrap-cell">
                        {svc.teamNames.length > 0 ? svc.teamNames.join(", ") : "—"}
                      </td>
                      <td className="num">
                        <button
                          className="btn ghost"
                          onClick={() => onFilterIncidentsByService(svc.serviceId)}
                          type="button"
                        >
                          Incidents →
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Panel>
      ) : (
        <Panel
          title="Escalation policies"
          sub={`Page ${cursorStack.length + 1} · ${policiesRes.data?.rows.length ?? 0} rows`}
        >
          {!canLoad ? (
            <p className="empty">Live Eshu API connection unavailable.</p>
          ) : policiesRes.loading && !policiesRes.data ? (
            <p className="empty" role="status">
              Loading escalation policies...
            </p>
          ) : (policiesRes.data?.rows.length ?? 0) === 0 ? (
            <p className="empty">No escalation policies observed for this filter.</p>
          ) : (
            <div
              aria-label="Escalation policies table"
              className="inc-table-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl inc-table">
                <thead>
                  <tr>
                    <th>Policy</th>
                    <th>Linked services</th>
                    <th>Teams</th>
                    <th className="num">Loops</th>
                    <th className="num">Incidents</th>
                  </tr>
                </thead>
                <tbody>
                  {(policiesRes.data?.rows ?? []).map((pol) => (
                    <tr key={`${pol.scopeId}:${pol.escalationPolicyId}`}>
                      <td className="inc-wrap-cell">
                        <div style={{ fontWeight: 600 }}>{pol.name}</div>
                        <div className="mono t-mut inc-subline">{pol.escalationPolicyId}</div>
                      </td>
                      <td className="inc-wrap-cell">
                        {pol.serviceNames.length > 0
                          ? pol.serviceNames.slice(0, 6).join(", ") +
                            (pol.serviceNames.length > 6
                              ? ` +${pol.serviceNames.length - 6} more`
                              : "")
                          : "—"}
                      </td>
                      <td className="inc-wrap-cell">
                        {pol.teamNames.length > 0 ? pol.teamNames.join(", ") : "—"}
                      </td>
                      <td className="mono num">{pol.numLoops ?? "—"}</td>
                      <td className="num">
                        <button
                          className="btn ghost"
                          onClick={() => onFilterIncidentsByPolicy(pol.escalationPolicyId)}
                          type="button"
                        >
                          Incidents →
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Panel>
      )}

      {activeRes.data ? (
        <div className="inc-pager">
          <span className="t-mut inc-subline">Page {cursorStack.length + 1}</span>
          <div className="inc-pager-btns">
            <button
              className="btn ghost"
              disabled={cursorStack.length === 0 || activeRes.loading}
              onClick={() => setCursorStack((cur) => cur.slice(0, -1))}
              type="button"
            >
              Previous
            </button>
            <button
              className="btn ghost"
              disabled={!truncated || !nextCursor || activeRes.loading}
              onClick={() => {
                if (nextCursor) setCursorStack((cur) => [...cur, nextCursor]);
              }}
              type="button"
            >
              Next
            </button>
          </div>
        </div>
      ) : null}
    </div>
  );
}
