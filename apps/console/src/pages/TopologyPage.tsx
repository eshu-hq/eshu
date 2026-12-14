// pages/TopologyPage.tsx
// Zero-useEffect, lazy-routed, pagination-first /topology workbench (#12819):
//   - Bounded server-paginated service selector over GET /api/v0/catalog
//   - Tab 1 (default, eager): Service Topology Canvas (/story + /context)
//   - Tab 2 (lazy): Network Paths & Entrypoints (/context)
//   - Tab 3 (lazy): Upstream & Downstream Dependencies (/context + /story)
//   - Tab 4 (lazy): Derived Lanes (/story + POST /api/v0/visualizations/derive)
// Supports both routed rendering (URL sync via ?service= and ?tab=) and
// standalone rendering without a React Router ancestor.

import { lazy, Suspense, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { TopologyCanvasTab } from "./topology/TopologyCanvasTab";
import { TopologyErrorBar, type SetSearchParams } from "./topology/TopologySharedParts";
import {
  buildTopologyTabSearch,
  parseCatalogPageSize,
  parseNonNegativeInt,
  parseTopologyTab,
  TOPOLOGY_CATALOG_PAGE_SIZES,
  TOPOLOGY_TABS,
  withParams,
  type TopologyTabId,
} from "./topology/topologyTabState";
import "./topology.css";
import "./topology/topologyWorkbench.css";
import type { EshuApiClient } from "../api/client";
import { loadTopologyCatalogPage, TOPOLOGY_CATALOG_MAX_OFFSET } from "../api/topologyWorkbench";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import type { ConsoleModel, ServiceRow } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";

const TopologyNetworkTab = lazy(() =>
  import("./topology/TopologyNetworkTab").then((m) => ({ default: m.TopologyNetworkTab })),
);

const TopologyDependenciesTab = lazy(() =>
  import("./topology/TopologyDependenciesTab").then((m) => ({
    default: m.TopologyDependenciesTab,
  })),
);

const TopologyDerivedTab = lazy(() =>
  import("./topology/TopologyDerivedTab").then((m) => ({
    default: m.TopologyDerivedTab,
  })),
);

export interface TopologyPageProps {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly onOpenService: (name: string) => void;
}

export function TopologyPage(props: TopologyPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? <TopologyPageRouted {...props} /> : <TopologyPageStandalone {...props} />;
}

function TopologyPageRouted(props: TopologyPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <TopologyWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next, opts) => setSearchParams(next, opts)}
    />
  );
}

function TopologyPageStandalone(props: TopologyPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <TopologyWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function TopologyWorkbenchShell({
  client,
  model,
  onOpenService,
  searchParams,
  setSearchParams,
}: TopologyPageProps & {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: SetSearchParams;
}): React.JSX.Element {
  const snapshotServices = useMemo(
    () => model.services.filter((row) => row.name.length > 0),
    [model],
  );
  const [catalogFilter, setCatalogFilter] = useState("");
  const [catalogReloadNonce, setCatalogReloadNonce] = useState(0);
  const [catalogRepoFallback, setCatalogRepoFallback] = useState(false);
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  const hasExplicitCatalogPaging = Boolean(
    searchParams.has("catalog_limit") || searchParams.has("catalog_offset"),
  );
  const catalogLimit = parseCatalogPageSize(searchParams.get("catalog_limit"));
  const catalogOffset = parseNonNegativeInt(
    searchParams.get("catalog_offset"),
    TOPOLOGY_CATALOG_MAX_OFFSET,
  );
  const canServerPage = client !== undefined;
  const shouldFetchCatalog =
    canServerPage && (snapshotServices.length === 0 || hasExplicitCatalogPaging);

  const effectiveRepoFallback = catalogOffset === 0 ? true : catalogRepoFallback;
  const catalogRes = useAsyncResource(
    (signal) =>
      client === undefined
        ? Promise.reject(new Error("Eshu API client unavailable"))
        : loadTopologyCatalogPage(
            client,
            {
              allowRepositoryFallback: effectiveRepoFallback,
              limit: catalogLimit,
              offset: catalogOffset,
            },
            { signal },
          ),
    [client, catalogLimit, catalogOffset, catalogReloadNonce, effectiveRepoFallback],
    {
      enabled: shouldFetchCatalog,
      fallbackError: "Failed to load catalog services.",
      initialLoading: shouldFetchCatalog,
      resetDataOnReload: true,
    },
  );

  const catalogPage = shouldFetchCatalog ? catalogRes.data : null;
  const services: readonly ServiceRow[] = useMemo(
    () => (shouldFetchCatalog ? (catalogPage?.services ?? []) : snapshotServices),
    [catalogPage, shouldFetchCatalog, snapshotServices],
  );

  const needle = catalogFilter.trim().toLowerCase();
  const filteredServices = useMemo(
    () =>
      needle === ""
        ? services
        : services.filter((row) =>
            `${row.name} ${row.repo} ${row.kind}`.toLowerCase().includes(needle),
          ),
    [needle, services],
  );

  const requestedService = (searchParams.get("service") ?? "").trim();
  const selected = resolveSelectedService(requestedService, services, filteredServices);
  const selectableServices = useMemo(() => {
    if (!selected) return filteredServices;
    if (filteredServices.some((row) => row.name === selected.name)) return filteredServices;
    return [selected, ...filteredServices];
  }, [filteredServices, selected]);

  const activeTab = parseTopologyTab(searchParams.get("tab"));
  const snapshotTruncated = !shouldFetchCatalog && model.serviceCatalogSummary?.truncated === true;
  const catalogHasMore = shouldFetchCatalog
    ? catalogPage !== null && catalogPage.hasMore && catalogPage.nextOffset !== null
    : snapshotTruncated && canServerPage;
  const catalogTruncated =
    (shouldFetchCatalog && catalogPage !== null && catalogPage.truncated) || snapshotTruncated;
  const catalogPageNumber = Math.floor(catalogOffset / catalogLimit) + 1;

  function commitCatalogPaging(
    nextLimit: number,
    nextOffset: number,
    allowRepoFallback: boolean = catalogRepoFallback,
  ): void {
    setCatalogRepoFallback(nextOffset > 0 && allowRepoFallback);
    setSearchParams(
      withParams(searchParams, {
        catalog_limit: String(nextLimit),
        catalog_offset: nextOffset > 0 ? String(nextOffset) : null,
      }),
      { replace: true },
    );
  }

  function clearCatalogPaging(): void {
    setSearchParams(
      withParams(searchParams, {
        catalog_limit: null,
        catalog_offset: null,
      }),
      { replace: true },
    );
  }

  function selectService(name: string): void {
    setSearchParams(
      withParams(searchParams, {
        offset: null,
        service: name.trim() || null,
      }),
      { replace: true },
    );
  }

  function selectTab(nextTab: TopologyTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildTopologyTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = TOPOLOGY_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = TOPOLOGY_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  return (
    <div className="page topology-page" style={{ maxWidth: "none" }}>
      <div className="page-intro">
        <h2>Topology</h2>
        <p>
          Service-level code-to-cloud topology from{" "}
          <span className="mono">GET /api/v0/services/{"{name}"}/story</span>,{" "}
          <span className="mono">GET /api/v0/services/{"{name}"}/context</span>, and{" "}
          <span className="mono">POST /api/v0/visualizations/derive</span>. Missing cloud-resource
          segments stay explicit instead of being invented.
        </p>
      </div>

      <div className="topology-controls">
        <label className="topology-select">
          <span>Service</span>
          <select
            aria-label="Service"
            disabled={selectableServices.length === 0}
            onChange={(event) => selectService(event.target.value)}
            value={selected?.name ?? ""}
          >
            {selectableServices.map((service) => (
              <option key={service.id || service.name} value={service.name}>
                {service.name}
              </option>
            ))}
          </select>
        </label>

        <label className="topology-wb-search">
          <span>Filter page</span>
          <input
            aria-label="Filter loaded catalog page"
            onChange={(event) => setCatalogFilter(event.target.value)}
            placeholder="Filter this catalog page…"
            value={catalogFilter}
          />
        </label>

        {canServerPage ? (
          <label className="topology-wb-inline-field">
            <span>Catalog page</span>
            <select
              aria-label="Catalog page size"
              onChange={(event) => {
                if (event.target.value === "") {
                  clearCatalogPaging();
                  return;
                }
                commitCatalogPaging(parseCatalogPageSize(event.target.value), 0, false);
              }}
              value={shouldFetchCatalog ? String(catalogLimit) : ""}
            >
              {snapshotServices.length > 0 ? <option value="">Snapshot</option> : null}
              {TOPOLOGY_CATALOG_PAGE_SIZES.map((size) => (
                <option key={size} value={String(size)}>
                  {`${size} / page`}
                </option>
              ))}
            </select>
          </label>
        ) : null}

        {catalogRes.loading ? (
          <Badge tone="warn" dot>
            loading
          </Badge>
        ) : catalogTruncated ? (
          <Badge tone="warn" dot>
            catalog truncated
          </Badge>
        ) : null}
      </div>

      {shouldFetchCatalog || snapshotTruncated ? (
        <div aria-label="Catalog pagination" className="topology-wb-catalog-pager">
          <div className="topology-wb-catalog-meta">
            <span>
              {shouldFetchCatalog
                ? `Catalog page ${catalogPageNumber} · offset ${catalogOffset} · ${services.length} service${services.length === 1 ? "" : "s"}${needle !== "" ? ` (${filteredServices.length} matching page filter)` : ""}${catalogHasMore ? " (more available)" : ""}`
                : `Showing ${snapshotServices.length} snapshot services (more available via server pagination)`}
            </span>
          </div>
          <div className="topology-wb-catalog-actions">
            {shouldFetchCatalog ? (
              <>
                <button
                  className="btn-ghost"
                  disabled={catalogOffset <= 0 || catalogRes.loading}
                  onClick={() =>
                    commitCatalogPaging(catalogLimit, Math.max(0, catalogOffset - catalogLimit))
                  }
                  type="button"
                >
                  Previous catalog page
                </button>
                <button
                  className="btn-ghost"
                  disabled={!catalogHasMore || catalogRes.loading}
                  onClick={() => {
                    if (catalogPage?.nextOffset !== null && catalogPage?.nextOffset !== undefined) {
                      commitCatalogPaging(
                        catalogLimit,
                        catalogPage.nextOffset,
                        catalogPage.source === "repositories",
                      );
                    }
                  }}
                  type="button"
                >
                  Next catalog page
                </button>
              </>
            ) : (
              <button
                className="btn-ghost"
                onClick={() => commitCatalogPaging(50, 0)}
                type="button"
              >
                Browse paginated (50 / page)
              </button>
            )}
          </div>
        </div>
      ) : null}

      {catalogRes.error !== null ? (
        <TopologyErrorBar onRetry={() => setCatalogReloadNonce((n) => n + 1)}>
          {catalogRes.error}
        </TopologyErrorBar>
      ) : null}

      {selected !== undefined ? (
        <>
          <div aria-label="Topology workbench views" className="topology-wb-tabs" role="tablist">
            {TOPOLOGY_TABS.map((tab, index) => {
              const isSelected = tab.id === activeTab;
              return (
                <button
                  aria-controls={`topology-panel-${tab.id}`}
                  aria-selected={isSelected}
                  className={isSelected ? "topology-wb-tab active" : "topology-wb-tab"}
                  id={`topology-tab-${tab.id}`}
                  key={tab.id}
                  onClick={() => selectTab(tab.id)}
                  onKeyDown={(event) => handleTabKeyDown(event, index)}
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
            aria-labelledby={`topology-tab-${activeTab}`}
            id={`topology-panel-${activeTab}`}
            role="tabpanel"
          >
            {activeTab === "canvas" ? (
              <TopologyCanvasTab client={client} onOpenService={onOpenService} service={selected} />
            ) : activeTab === "network" ? (
              <Suspense
                fallback={
                  <PageLoading
                    message="Loading network paths and entrypoints."
                    title="Loading Network Paths"
                  />
                }
              >
                <TopologyNetworkTab
                  client={client}
                  searchParams={searchParams}
                  serviceId={selected.id}
                  serviceName={selected.name}
                  setSearchParams={setSearchParams}
                />
              </Suspense>
            ) : activeTab === "dependencies" ? (
              <Suspense
                fallback={
                  <PageLoading
                    message="Loading upstream and downstream dependencies."
                    title="Loading Dependencies"
                  />
                }
              >
                <TopologyDependenciesTab
                  client={client}
                  searchParams={searchParams}
                  serviceId={selected.id}
                  serviceName={selected.name}
                  setSearchParams={setSearchParams}
                />
              </Suspense>
            ) : (
              <Suspense
                fallback={
                  <PageLoading
                    message="Deriving bounded service-story lanes."
                    title="Loading Derived Lanes"
                  />
                }
              >
                <TopologyDerivedTab
                  client={client}
                  searchParams={searchParams}
                  serviceId={selected.id}
                  serviceName={selected.name}
                  setSearchParams={setSearchParams}
                />
              </Suspense>
            )}
          </div>
        </>
      ) : !catalogRes.loading && catalogRes.error === null ? (
        <p className="empty">No services are available from this source.</p>
      ) : null}
    </div>
  );
}

function resolveSelectedService(
  requestedName: string,
  allServices: readonly ServiceRow[],
  filteredServices: readonly ServiceRow[],
): ServiceRow | undefined {
  if (requestedName.length > 0) {
    const match = allServices.find((row) => row.name === requestedName);
    if (match !== undefined) return match;
    return {
      environments: [],
      freshness: "fresh",
      id: `service:${requestedName}`,
      kind: "service",
      name: requestedName,
      repo: "",
      truth: "derived",
    };
  }
  return filteredServices[0] ?? allServices[0];
}
