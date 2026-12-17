// pages/CatalogPage.tsx
// Zero-useEffect 3-tab Catalog workbench (#12801):
//   - Tab 1 (default): Catalog inventory (GET /api/v0/catalog?limit=2000)
//   - Tab 2 (lazy): Service-Catalog Correlations (GET /api/v0/service-catalog/correlations)
//   - Tab 3 (lazy): CODEOWNERS Ownership & Precedence (GET /api/v0/codeowners/ownership)

import { lazy, Suspense, useRef, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { CatalogInventoryTab } from "./catalog/CatalogInventoryTab";
import {
  buildCatalogTabSearch,
  CATALOG_TABS,
  parseCatalogTab,
  type CatalogTabId,
} from "./catalog/catalogTabState";
import "./catalog/catalogWorkbench.css";
import "./catalogPage.css";
import type { EshuApiClient } from "../api/client";
import type { RepoListItem } from "../api/repoCatalog";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import { StudioHeader } from "../components/studio";
import type { ConsoleModel } from "../console/types";

const CatalogCorrelationsTab = lazy(() =>
  import("./catalog/CatalogCorrelationsTab").then((m) => ({
    default: m.CatalogCorrelationsTab,
  })),
);

const CatalogCodeownersTab = lazy(() =>
  import("./catalog/CatalogCodeownersTab").then((m) => ({
    default: m.CatalogCodeownersTab,
  })),
);

export interface CatalogPageProps {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly onOpenService?: (name: string) => void;
  readonly repositories?: readonly RepoListItem[];
}

export function CatalogPage(props: CatalogPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? <CatalogPageRouted {...props} /> : <CatalogPageStandalone {...props} />;
}

function CatalogPageRouted(props: CatalogPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <CatalogWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next, opts) => setSearchParams(next, opts)}
    />
  );
}

function CatalogPageStandalone(props: CatalogPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <CatalogWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function CatalogWorkbenchShell({
  client,
  model,
  onOpenService,
  repositories = [],
  searchParams,
  setSearchParams,
}: CatalogPageProps & {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}): React.JSX.Element {
  const activeTab = parseCatalogTab(searchParams.get("tab"));
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  function selectTab(nextTab: CatalogTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildCatalogTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = CATALOG_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = CATALOG_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  return (
    <div className="page catalog-page">
      <StudioHeader
        badge={
          model.source === "live" ? (
            <Badge tone="teal">Graph-backed</Badge>
          ) : (
            <Badge tone="neutral">Demo fixtures</Badge>
          )
        }
        description="Every service, worker, and workload linked to its repository, CODEOWNERS team, runtime deployment, and correlation drift diagnostics."
        title="Catalog"
      />

      <div aria-label="Catalog workbench views" className="catalog-wb-tabs" role="tablist">
        {CATALOG_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`catalog-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "catalog-wb-tab active" : "catalog-wb-tab"}
              id={`catalog-tab-${tab.id}`}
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
        aria-labelledby={`catalog-tab-${activeTab}`}
        id={`catalog-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "catalog" ? (
          <CatalogInventoryTab
            client={client}
            model={model}
            onOpenService={onOpenService}
            searchParams={searchParams}
            setSearchParams={setSearchParams}
          />
        ) : activeTab === "correlations" ? (
          <Suspense
            fallback={
              <PageLoading
                message="Loading service-catalog correlations."
                title="Loading Correlations"
              />
            }
          >
            <CatalogCorrelationsTab
              client={client}
              repositories={repositories}
              searchParams={searchParams}
              services={model.services}
              setSearchParams={setSearchParams}
            />
          </Suspense>
        ) : (
          <Suspense
            fallback={
              <PageLoading
                message="Loading repository CODEOWNERS ownership."
                title="Loading CODEOWNERS"
              />
            }
          >
            <CatalogCodeownersTab
              client={client}
              repositories={repositories}
              searchParams={searchParams}
              setSearchParams={setSearchParams}
            />
          </Suspense>
        )}
      </div>
    </div>
  );
}
