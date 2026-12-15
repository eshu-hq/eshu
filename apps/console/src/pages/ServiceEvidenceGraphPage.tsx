// pages/ServiceEvidenceGraphPage.tsx
// Service Story workbench (#12802). Zero-useEffect, three-tab console surface:
//   - Story & Evidence Graph: GET /services/{name}/story + POST /visualizations/derive
//   - Derived Lanes: the derive packet's nodes and edges grouped into lanes
//   - Context & Instances: GET /services/{name}/context rows and instances
// Each tab owns its own resource and mounts only when active, so inactive tabs
// issue no requests. The service name lives in the route path; tab, list, lane,
// section, offset, and limit live in the query string.

import { lazy, Suspense, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import {
  Navigate,
  useInRouterContext,
  useLocation,
  useNavigate,
  useParams,
  useSearchParams,
} from "react-router";

import { ServiceStoryGraphTab } from "./serviceStory/ServiceStoryGraphTab";
import {
  buildServiceStoryTabSearch,
  parseServiceStoryTab,
  SERVICE_STORY_TABS,
  type ServiceStoryTabId,
} from "./serviceStory/serviceStoryTabState";
import "./serviceEvidenceGraph.css";
import "./serviceStory/serviceStoryWorkbench.css";
import type { EshuApiClient } from "../api/client";
import { canonicalServiceIdParam, resolveCatalogServiceId } from "../api/serviceSelector";
import { Panel } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import { defaultServiceName } from "../console/defaultEntity";
import type { ConsoleModel } from "../console/types";

const ServiceStoryLanesTab = lazy(() =>
  import("./serviceStory/ServiceStoryLanesTab").then((m) => ({ default: m.ServiceStoryLanesTab })),
);
const ServiceStoryContextTab = lazy(() =>
  import("./serviceStory/ServiceStoryContextTab").then((m) => ({
    default: m.ServiceStoryContextTab,
  })),
);

type SetSearchParams = (next: URLSearchParams, options?: { readonly replace?: boolean }) => void;

export interface ServiceEvidenceGraphPageProps {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly onOpenService?: (name: string) => void;
}

// ServiceEvidenceGraphPage renders the bounded service-story packet as a tabbed
// workbench. Every node, edge, truth label, limitation, and truncation note is
// driven by the Go routes; the page never invents topology and surfaces empty,
// unsupported, truncated, and error states as first-class UI.
export function ServiceEvidenceGraphPage(props: ServiceEvidenceGraphPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <ServiceEvidenceGraphPageRouted {...props} />
  ) : (
    <ServiceEvidenceGraphPageStandalone {...props} />
  );
}

function ServiceEvidenceGraphPageRouted(props: ServiceEvidenceGraphPageProps): React.JSX.Element {
  const params = useParams();
  const navigate = useNavigate();
  const location = useLocation();
  const [searchParams, setSearchParams] = useSearchParams();
  const routeName = (params.serviceName ?? searchParams.get("service") ?? "").trim();
  const fallback = props.client ? defaultServiceName(props.model) : "";
  // Auto-load a sensible default on open: when the live catalog has a service,
  // redirect the bare route to it so the page renders evidence immediately.
  // The query string (tab, section, offset, limit, lane) rides along so a deep
  // link such as /service-story?tab=context keeps its tab after the redirect.
  if (routeName.length === 0 && fallback.length > 0) {
    return (
      <Navigate replace to={`/service-story/${encodeURIComponent(fallback)}${location.search}`} />
    );
  }
  const tab = searchParams.get("tab");
  return (
    <ServiceStoryShell
      {...props}
      key={routeName}
      searchParams={searchParams}
      selectService={(name, selectedId) => {
        const nextParams = new URLSearchParams();
        if (tab !== null) nextParams.set("tab", tab);
        const canonical = canonicalServiceIdParam(selectedId);
        if (canonical) nextParams.set("service_id", canonical);
        const qs = nextParams.toString();
        void navigate(`/service-story/${encodeURIComponent(name)}${qs ? `?${qs}` : ""}`);
      }}
      serviceName={routeName}
      setSearchParams={(next, options) => setSearchParams(next, options)}
    />
  );
}

function ServiceEvidenceGraphPageStandalone(
  props: ServiceEvidenceGraphPageProps,
): React.JSX.Element {
  const [picked, setPicked] = useState<string | null>(null);
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  const fallback = props.client ? defaultServiceName(props.model) : "";
  const serviceName = picked ?? fallback;
  return (
    <ServiceStoryShell
      {...props}
      key={serviceName}
      searchParams={searchParams}
      selectService={(name, selectedId) => {
        setPicked(name);
        const nextParams = new URLSearchParams();
        const canonical = canonicalServiceIdParam(selectedId);
        if (canonical) nextParams.set("service_id", canonical);
        setSearchParams(nextParams);
      }}
      serviceName={serviceName}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function ServiceStoryShell({
  client,
  model,
  onOpenService,
  searchParams,
  selectService,
  serviceName,
  setSearchParams,
}: ServiceEvidenceGraphPageProps & {
  readonly searchParams: URLSearchParams;
  readonly selectService: (name: string, serviceId?: string) => void;
  readonly serviceName: string;
  readonly setSearchParams: SetSearchParams;
}): React.JSX.Element {
  const activeTab = parseServiceStoryTab(searchParams.get("tab"));
  const [input, setInput] = useState(serviceName);
  const [reloadNonce, setReloadNonce] = useState(0);
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  const services = model.services.slice(0, 8);
  const hasService = serviceName.length > 0;

  function retry(): void {
    setReloadNonce((n) => n + 1);
  }

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const next = input.trim();
    if (next.length === 0) {
      return;
    }
    if (next === serviceName) {
      retry();
      return;
    }
    selectService(next);
  }

  function selectTab(nextTab: ServiceStoryTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildServiceStoryTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = SERVICE_STORY_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = SERVICE_STORY_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  const rawQueryServiceId = canonicalServiceIdParam(searchParams.get("service_id") ?? undefined);
  const queryServiceId =
    rawQueryServiceId && rawQueryServiceId.endsWith(`:${serviceName}`)
      ? rawQueryServiceId
      : undefined;
  const serviceId = queryServiceId ?? resolveCatalogServiceId(model.services, serviceName);
  const tabProps = { client, onRetry: retry, reloadNonce, serviceId, serviceName };
  const lazyFallback = <PageLoading message="Loading tab." title="Loading service story tab" />;

  return (
    <div className="seg-page service-story-workbench">
      <Panel
        title="Service evidence graph"
        sub="Render the bounded service-story visualization packet with source-backed truth labels."
      >
        <form className="seg-form" onSubmit={submit}>
          <label className="seg-field">
            <span>Service name</span>
            <input
              autoComplete="off"
              list="seg-service-options"
              name="serviceName"
              onChange={(event) => setInput(event.target.value)}
              placeholder="Service name"
              value={input}
            />
          </label>
          <datalist id="seg-service-options">
            {model.services.map((service) => (
              <option key={service.id} value={service.name} />
            ))}
          </datalist>
          <button className="btn primary" disabled={!client} type="submit">
            Show evidence graph
          </button>
        </form>
        {services.length > 0 ? (
          <div className="seg-chips" aria-label="Known services">
            {services.map((service) => (
              <button
                key={service.id}
                className="seg-chip"
                onClick={() => selectService(service.name, service.id)}
                type="button"
              >
                {service.name}
              </button>
            ))}
          </div>
        ) : null}
        {!client ? (
          <p className="seg-muted">Connect to an Eshu API to render service evidence graphs.</p>
        ) : null}
      </Panel>

      {hasService ? (
        <>
          <div aria-label="Service story views" className="seg-tabs" role="tablist">
            {SERVICE_STORY_TABS.map((tab, index) => {
              const isSelected = tab.id === activeTab;
              return (
                <button
                  aria-controls={`service-story-panel-${tab.id}`}
                  aria-selected={isSelected}
                  className={isSelected ? "seg-tab active" : "seg-tab"}
                  id={`service-story-tab-${tab.id}`}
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
            aria-labelledby={`service-story-tab-${activeTab}`}
            id={`service-story-panel-${activeTab}`}
            role="tabpanel"
          >
            {activeTab === "story" ? (
              <ServiceStoryGraphTab {...tabProps} onOpenService={onOpenService} />
            ) : activeTab === "lanes" ? (
              <Suspense fallback={lazyFallback}>
                <ServiceStoryLanesTab
                  {...tabProps}
                  searchParams={searchParams}
                  setSearchParams={setSearchParams}
                />
              </Suspense>
            ) : (
              <Suspense fallback={lazyFallback}>
                <ServiceStoryContextTab
                  {...tabProps}
                  searchParams={searchParams}
                  setSearchParams={setSearchParams}
                />
              </Suspense>
            )}
          </div>
        </>
      ) : null}
    </div>
  );
}
