// pages/IncidentContextPage.tsx
// Zero-useEffect 4-tab Incident & On-Call workbench:
//   - Fleet Incidents: GET /api/v0/incidents (cursor-paginated)
//   - Incident Context: GET /api/v0/incidents/{incident_id}/context
//   - Services & Escalation: GET /api/v0/incidents/services & /escalation-policies
//   - On-Call Schedules: GET /api/v0/incidents/oncall
// Each tab owns its own async resource and mounts only when active, so inactive
// tabs issue no requests. Preserves all /incidents and /incidents/:id/context
// deep links and quick-jump lookup form.

import { lazy, Suspense, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router";

import { IncidentContextTab } from "./incidents/IncidentContextTab";
import { IncidentsFleetTab } from "./incidents/IncidentsFleetTab";
import {
  buildIncidentsTabSearch,
  INCIDENTS_TABS,
  parseIncidentsTab,
  type IncidentsTabId,
} from "./incidents/incidentsTabState";
import "./incidentContextPage.css";
import "./incidents/incidentsWorkbench.css";
import type { EshuApiClient } from "../api/client";
import type { FleetIncidentRow } from "../api/incidentFleet";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import type { ConsoleModel } from "../console/types";

const IncidentsServicesTab = lazy(() =>
  import("./incidents/IncidentsServicesTab").then((m) => ({ default: m.IncidentsServicesTab })),
);
const IncidentsOnCallTab = lazy(() =>
  import("./incidents/IncidentsOnCallTab").then((m) => ({ default: m.IncidentsOnCallTab })),
);

interface IncidentFormState {
  readonly incidentId: string;
  readonly limit: string;
  readonly provider: string;
  readonly scopeId: string;
  readonly serviceId: string;
  readonly since: string;
  readonly until: string;
}

export function IncidentContextPage({
  client,
  model,
  onOpenService,
}: {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly onOpenService?: (name: string) => void;
}): React.JSX.Element {
  const routeParams = useParams();
  const [searchParams, setSearchParams] = useSearchParams();
  const routeKey = `${routeParams.incidentId ?? ""}|${searchParams.toString()}`;

  return (
    <IncidentWorkbenchShell
      client={client}
      key={routeKey}
      model={model}
      onOpenService={onOpenService}
      routeIncidentId={routeParams.incidentId}
      searchParams={searchParams}
      setSearchParams={setSearchParams}
    />
  );
}

function IncidentWorkbenchShell({
  client,
  model,
  onOpenService,
  routeIncidentId,
  searchParams,
  setSearchParams,
}: {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly onOpenService?: (name: string) => void;
  readonly routeIncidentId: string | undefined;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: ReturnType<typeof useSearchParams>[1];
}): React.JSX.Element {
  const navigate = useNavigate();
  const initialForm = formFromSearch(searchParams, routeIncidentId);
  const hasIncidentAnchor = initialForm.incidentId.trim().length > 0;
  const activeTab = parseIncidentsTab(searchParams.get("tab"), hasIncidentAnchor);

  const [form, setForm] = useState<IncidentFormState>(initialForm);
  const [error, setError] = useState("");
  const [fleetServiceFilter, setFleetServiceFilter] = useState(
    () => searchParams.get("fleet_service_id") ?? "",
  );
  const [fleetPolicyFilter, setFleetPolicyFilter] = useState(
    () => searchParams.get("fleet_policy_id") ?? "",
  );
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  const canLoad = model.source === "live" && client !== undefined;

  function selectTab(nextTab: IncidentsTabId): void {
    if (nextTab === activeTab) return;
    if (routeIncidentId && nextTab !== "context") {
      const next = buildIncidentsTabSearch(searchParams, nextTab);
      const qs = next.toString();
      void navigate(`/incidents${qs ? `?${qs}` : ""}`);
      return;
    }
    setSearchParams(buildIncidentsTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = INCIDENTS_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = INCIDENTS_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const incidentId = form.incidentId.trim();
    if (incidentId.length === 0) {
      setError("Incident id is required.");
      return;
    }
    setError("");
    const params = new URLSearchParams({
      provider: form.provider.trim() || "pagerduty",
    });
    addParam(params, "scope_id", form.scopeId);
    addParam(params, "service_id", form.serviceId);
    addParam(params, "since", form.since);
    addParam(params, "until", form.until);
    if (form.limit.trim().length > 0 && form.limit.trim() !== "25") {
      params.set("limit", form.limit.trim());
    }
    void navigate({
      pathname: `/incidents/${encodeURIComponent(incidentId)}/context`,
      search: params.toString(),
    });
  }

  function openIncidentFromFleet(row: FleetIncidentRow): void {
    const params = new URLSearchParams({ provider: row.provider || "pagerduty" });
    addParam(params, "scope_id", row.scopeId);
    addParam(params, "service_id", row.serviceId);
    void navigate({
      pathname: `/incidents/${encodeURIComponent(row.incidentId)}/context`,
      search: params.toString(),
    });
  }

  function jumpToFleetFiltered(opts: {
    readonly serviceId?: string;
    readonly policyId?: string;
  }): void {
    setFleetServiceFilter(opts.serviceId ?? "");
    setFleetPolicyFilter(opts.policyId ?? "");
    const next = new URLSearchParams();
    if (opts.serviceId) next.set("fleet_service_id", opts.serviceId);
    if (opts.policyId) next.set("fleet_policy_id", opts.policyId);
    void navigate(`/incidents${next.toString() ? `?${next.toString()}` : ""}`);
  }

  const lazyFallback = <PageLoading message="Loading incidents tab." title="Loading tab" />;

  return (
    <div className="page incident-context-page" style={{ maxWidth: "none" }}>
      <div className="page-intro incident-intro">
        <div>
          <h2>Incident context</h2>
          <p>
            Browse observed fleet incidents, inspect code-to-cloud incident context, and review
            PagerDuty services, escalation policies, and active on-call rosters.
          </p>
        </div>
        <Badge tone={canLoad ? "teal" : "warn"}>{canLoad ? "live API" : "connect live API"}</Badge>
      </div>

      <div aria-label="Incidents workbench views" className="inc-tabs" role="tablist">
        {INCIDENTS_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`incidents-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "inc-tab active" : "inc-tab"}
              id={`incidents-tab-${tab.id}`}
              key={tab.id}
              onClick={() => selectTab(tab.id)}
              onKeyDown={(e) => handleTabKeyDown(e, index)}
              ref={(el) => {
                tabRefs.current[tab.id] = el;
              }}
              role="tab"
              tabIndex={isSelected ? 0 : -1}
              title={tab.description}
              type="button"
            >
              {tab.label}
            </button>
          );
        })}
      </div>

      {activeTab === "fleet" || activeTab === "context" ? (
        <form className="incident-query" onSubmit={submit}>
          <label className="incident-query-id">
            <span>Incident id</span>
            <input
              aria-label="Incident id"
              className="popover-input mono"
              onChange={(event) =>
                setForm((current) => ({ ...current, incidentId: event.target.value }))
              }
              placeholder="PABC123"
              value={form.incidentId}
            />
          </label>
          <label>
            <span>Provider</span>
            <input
              aria-label="Provider"
              className="popover-input mono"
              onChange={(event) =>
                setForm((current) => ({ ...current, provider: event.target.value }))
              }
              value={form.provider}
            />
          </label>
          <label>
            <span>Scope id</span>
            <input
              aria-label="Scope id"
              className="popover-input mono"
              onChange={(event) =>
                setForm((current) => ({ ...current, scopeId: event.target.value }))
              }
              placeholder="optional"
              value={form.scopeId}
            />
          </label>
          <label>
            <span>Service id</span>
            <input
              aria-label="Service id"
              className="popover-input mono"
              onChange={(event) =>
                setForm((current) => ({ ...current, serviceId: event.target.value }))
              }
              placeholder="optional"
              value={form.serviceId}
            />
          </label>
          {activeTab === "context" ? (
            <>
              <label>
                <span>Since</span>
                <input
                  aria-label="Since"
                  className="popover-input mono"
                  onChange={(event) =>
                    setForm((current) => ({ ...current, since: event.target.value }))
                  }
                  placeholder="RFC3339"
                  value={form.since}
                />
              </label>
              <label>
                <span>Until</span>
                <input
                  aria-label="Until"
                  className="popover-input mono"
                  onChange={(event) =>
                    setForm((current) => ({ ...current, until: event.target.value }))
                  }
                  placeholder="RFC3339"
                  value={form.until}
                />
              </label>
              <label>
                <span>Limit</span>
                <input
                  aria-label="Limit"
                  className="popover-input mono"
                  inputMode="numeric"
                  onChange={(event) =>
                    setForm((current) => ({ ...current, limit: event.target.value }))
                  }
                  value={form.limit}
                />
              </label>
            </>
          ) : null}
          <button className="btn-ghost active" disabled={!canLoad} type="submit">
            Review incident
          </button>
        </form>
      ) : null}

      {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}
      {error ? <p className="src-err">{error}</p> : null}

      <div
        aria-labelledby={`incidents-tab-${activeTab}`}
        className="inc-panel"
        id={`incidents-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "fleet" ? (
          <IncidentsFleetTab
            client={client}
            initialEscalationPolicyId={fleetPolicyFilter}
            initialServiceId={fleetServiceFilter}
            live={canLoad}
            onInspectIncident={openIncidentFromFleet}
          />
        ) : activeTab === "context" ? (
          <IncidentContextTab
            client={client}
            live={canLoad}
            onOpenService={onOpenService}
            query={{
              incidentId: initialForm.incidentId,
              limit: Number(initialForm.limit),
              provider: initialForm.provider,
              scopeId: initialForm.scopeId,
              serviceId: initialForm.serviceId,
              since: initialForm.since,
              until: initialForm.until,
            }}
          />
        ) : activeTab === "services" ? (
          <Suspense fallback={lazyFallback}>
            <IncidentsServicesTab
              client={client}
              live={canLoad}
              onFilterIncidentsByPolicy={(policyId) => jumpToFleetFiltered({ policyId })}
              onFilterIncidentsByService={(serviceId) => jumpToFleetFiltered({ serviceId })}
            />
          </Suspense>
        ) : (
          <Suspense fallback={lazyFallback}>
            <IncidentsOnCallTab client={client} live={canLoad} />
          </Suspense>
        )}
      </div>
    </div>
  );
}

function formFromSearch(
  searchParams: URLSearchParams,
  routeIncidentId: string | undefined,
): IncidentFormState {
  return {
    incidentId:
      routeIncidentId ?? searchParams.get("incidentId") ?? searchParams.get("incident_id") ?? "",
    limit: searchParams.get("limit") ?? "25",
    provider: searchParams.get("provider") ?? "pagerduty",
    scopeId: searchParams.get("scopeId") ?? searchParams.get("scope_id") ?? "",
    serviceId: searchParams.get("serviceId") ?? searchParams.get("service_id") ?? "",
    since: searchParams.get("since") ?? "",
    until: searchParams.get("until") ?? "",
  };
}

function addParam(params: URLSearchParams, key: string, value: string): void {
  const trimmed = value.trim();
  if (trimmed.length > 0) {
    params.set(key, trimmed);
  }
}
