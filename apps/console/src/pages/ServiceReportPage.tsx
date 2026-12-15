// pages/ServiceReportPage.tsx
// /service-report investigation workbench (#12803). Zero-useEffect tabbed
// surface mirroring the exposure workbench standard:
//   - Tab 1 (default, eager): Investigation Packet & Citations
//   - Tab 2 (lazy): Runtime Context & Infrastructure
//   - Tab 3 (lazy): Evidence Gaps & Raw Sections
// Each tab owns its gated useAsyncResource loader, so inactive tabs issue
// zero requests and failed refetches clear stale rows (resetDataOnReload).

import { lazy, Suspense, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";

import type { EshuApiClient } from "../api/client";
import { canonicalServiceIdParam, resolveCatalogServiceId } from "../api/serviceSelector";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import { defaultServiceName } from "../console/defaultEntity";
import type { ConsoleModel } from "../console/types";
import { ServiceReportPacketTab } from "./service-report/ServiceReportPacketTab";
import {
  buildServiceReportTabSearch,
  parseServiceReportTab,
  SERVICE_REPORT_TABS,
  type ServiceReportTabId,
} from "./service-report/serviceReportTabState";
import "./serviceReport.css";

const ServiceReportContextTab = lazy(() =>
  import("./service-report/ServiceReportContextTab").then((m) => ({
    default: m.ServiceReportContextTab,
  })),
);
const ServiceReportGapsTab = lazy(() =>
  import("./service-report/ServiceReportGapsTab").then((m) => ({
    default: m.ServiceReportGapsTab,
  })),
);

// ServiceReportPage is the report-mode workbench for a service: the service
// picker plus a tabbed investigation surface. The bare route renders the
// catalog's default service directly (no redirect effect); every tab loads
// through its own AbortSignal-gated resource with Retry recovery.
export function ServiceReportPage({
  client,
  model,
  onOpenService,
}: {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly onOpenService?: (name: string) => void;
}): React.JSX.Element {
  const params = useParams();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const routeName = (params.serviceName ?? searchParams.get("service") ?? "").trim();
  const fallback = client === undefined ? "" : defaultServiceName(model);
  const serviceName = routeName.length > 0 ? routeName : fallback;
  const activeTab = parseServiceReportTab(searchParams.get("tab"));
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  const [input, setInput] = useState(serviceName);
  const [prevService, setPrevService] = useState(serviceName);

  // Render-time sync for route-driven navigation: a new effective service name
  // replaces the input so the form never shows a stale service or blanks out
  // when navigating back to the bare /service-report route.
  if (prevService !== serviceName) {
    setPrevService(serviceName);
    setInput(serviceName);
  }

  function selectTab(nextTab: ServiceReportTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildServiceReportTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = SERVICE_REPORT_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = SERVICE_REPORT_TABS[nextIndex];
    if (target === undefined) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const next = input.trim();
    if (next.length === 0) {
      return;
    }
    void navigate(`/service-report/${encodeURIComponent(next)}`);
  }

  const canLoad = client !== undefined && serviceName.length > 0;
  const rawQueryServiceId = canonicalServiceIdParam(searchParams.get("service_id") ?? undefined);
  const queryServiceId =
    rawQueryServiceId && rawQueryServiceId.endsWith(`:${serviceName}`)
      ? rawQueryServiceId
      : undefined;
  const serviceId = queryServiceId ?? resolveCatalogServiceId(model.services, serviceName);
  const canSubmit = client !== undefined && input.trim().length > 0;
  const graphServiceId = canonicalServiceIdParam(serviceId);
  const graphHref = canLoad
    ? `/service-story/${encodeURIComponent(serviceName)}${
        graphServiceId ? `?service_id=${encodeURIComponent(graphServiceId)}` : ""
      }`
    : undefined;
  const services = model.services.slice(0, 8);

  return (
    <div className="page srp-page">
      <div className="page-intro srp-intro">
        <div>
          <h2>Service intelligence report</h2>
          <p>
            Read the bounded service investigation packet with suggested next investigations,
            runtime context, and evidence gaps.
          </p>
        </div>
        <Badge tone={client === undefined ? "warn" : "teal"}>
          {client === undefined ? "connect live API" : "live API"}
        </Badge>
      </div>

      <div className="srp-panel">
        <form className="srp-form" onSubmit={submit}>
          <label className="srp-field">
            <span>Service name</span>
            <input
              autoComplete="off"
              list="srp-service-options"
              name="serviceName"
              onChange={(event) => setInput(event.target.value)}
              placeholder="Service name"
              value={input}
            />
          </label>
          <datalist id="srp-service-options">
            {model.services.map((service) => (
              <option key={service.id} value={service.name} />
            ))}
          </datalist>
          <button className="btn primary srp-submit" disabled={!canSubmit} type="submit">
            Open report
          </button>
        </form>
        {services.length > 0 ? (
          <div className="srp-chips" aria-label="Known services">
            {services.map((service) => (
              <button
                key={service.id}
                className={service.name === serviceName ? "srp-chip srp-chip-active" : "srp-chip"}
                onClick={() => {
                  const canonical = canonicalServiceIdParam(service.id);
                  const suffix = canonical ? `?service_id=${encodeURIComponent(canonical)}` : "";
                  void navigate(`/service-report/${encodeURIComponent(service.name)}${suffix}`);
                }}
                type="button"
              >
                {service.name}
              </button>
            ))}
          </div>
        ) : null}
        {client === undefined ? (
          <p className="srp-muted">Connect to an Eshu API to open service reports.</p>
        ) : null}
        {graphHref !== undefined || (onOpenService !== undefined && canLoad) ? (
          <div className="srp-actions">
            {graphHref !== undefined ? (
              <Link className="btn ghost srp-action-btn" to={graphHref}>
                Open evidence graph
              </Link>
            ) : null}
            {onOpenService !== undefined && canLoad ? (
              <button
                className="btn ghost srp-action-btn"
                onClick={() => onOpenService(serviceName)}
                type="button"
              >
                Open service
              </button>
            ) : null}
          </div>
        ) : null}
      </div>

      <div aria-label="Service report workbench views" className="srp-tabs" role="tablist">
        {SERVICE_REPORT_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`service-report-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "srp-tab active" : "srp-tab"}
              id={`service-report-tab-${tab.id}`}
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

      <div
        aria-labelledby={`service-report-tab-${activeTab}`}
        id={`service-report-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "packet" ? (
          <ServiceReportPacketTab
            active
            client={client}
            serviceId={serviceId}
            serviceName={serviceName}
          />
        ) : activeTab === "context" ? (
          <Suspense
            fallback={
              <PageLoading message="Loading runtime context." title="Loading Runtime Context" />
            }
          >
            <ServiceReportContextTab
              active
              client={client}
              serviceId={serviceId}
              serviceName={serviceName}
            />
          </Suspense>
        ) : (
          <Suspense
            fallback={
              <PageLoading message="Loading evidence gaps." title="Loading Evidence Gaps" />
            }
          >
            <ServiceReportGapsTab
              active
              client={client}
              serviceId={serviceId}
              serviceName={serviceName}
            />
          </Suspense>
        )}
      </div>
    </div>
  );
}
