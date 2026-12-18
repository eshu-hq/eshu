// pages/RelationshipsPage.tsx
// Zero-useEffect 2-tab Relationships workbench (#12817):
//   - Tab 1 (default): Relationship Catalog (POST /api/v0/relationships/catalog)
//     with layer/search/source_tool filters, bounded verb rows, and quick edge preview.
//   - Tab 2 (lazy): Sampled Edges (POST /api/v0/relationships/edges)
//     server-side keyset cursor paginated edge browser with verb/layer/tool/endpoint filters.

import { lazy, Suspense, useRef, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { RelationshipsCatalogTab } from "./relationships/RelationshipsCatalogTab";
import {
  buildRelationshipsTabSearch,
  parseRelationshipsTab,
  RELATIONSHIPS_TABS,
  type RelationshipsTabId,
} from "./relationships/relationshipsTabState";
import "./relationships/relationshipsWorkbench.css";
import "./relationshipsPage.css";
import type { EshuApiClient } from "../api/client";
import { PageLoading } from "../components/PageLoading";
import { StudioHeader } from "../components/studio";
import type { ConsoleModel, GraphLayer } from "../console/types";
import { RouterSafeLink } from "./repositories/RouterSafeLink";

const RelationshipsEdgesTab = lazy(() =>
  import("./relationships/RelationshipsEdgesTab").then((module) => ({
    default: module.RelationshipsEdgesTab,
  })),
);

export interface RelationshipsPageProps {
  readonly model: ConsoleModel;
  readonly client?: EshuApiClient;
}

export function RelationshipsPage(props: RelationshipsPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <RelationshipsPageRouted {...props} />
  ) : (
    <RelationshipsPageStandalone {...props} />
  );
}

function RelationshipsPageRouted(props: RelationshipsPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <RelationshipsWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next, opts) => setSearchParams(next, opts)}
    />
  );
}

function RelationshipsPageStandalone(props: RelationshipsPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <RelationshipsWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function RelationshipsWorkbenchShell({
  model,
  client,
  searchParams,
  setSearchParams,
}: RelationshipsPageProps & {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}): React.JSX.Element {
  const activeTab = parseRelationshipsTab(searchParams.get("tab"));
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  function selectTab(nextTab: RelationshipsTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildRelationshipsTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleOpenSampledEdges(
    verb: string,
    sourceTool: string,
    layer: GraphLayer | "all",
  ): void {
    setSearchParams(
      buildRelationshipsTabSearch(searchParams, "edges", { verb, sourceTool, layer }),
      { replace: true },
    );
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = RELATIONSHIPS_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = RELATIONSHIPS_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  return (
    <div className="page rel-page">
      <StudioHeader
        actions={
          <RouterSafeLink className="rel-nodes-browse" to="/explorer">
            Browse graph →
          </RouterSafeLink>
        }
        description="Inspect observed typed edges across the code-to-cloud graph, whole-graph verb counts, and concrete endpoints with provenance evidence."
        eyebrow="Graph · Relationships"
        title="Relationships"
      />

      <div aria-label="Relationships workbench views" className="rel-wb-tabs" role="tablist">
        {RELATIONSHIPS_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`relationships-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "rel-wb-tab active" : "rel-wb-tab"}
              id={`relationships-tab-${tab.id}`}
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
        aria-labelledby={`relationships-tab-${activeTab}`}
        id={`relationships-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "catalog" ? (
          <RelationshipsCatalogTab
            client={client}
            model={model}
            onOpenSampledEdges={handleOpenSampledEdges}
            searchParams={searchParams}
            setSearchParams={setSearchParams}
          />
        ) : (
          <Suspense
            fallback={
              <PageLoading
                message="Loading server-paginated concrete edges."
                title="Loading Sampled Edges"
              />
            }
          >
            <RelationshipsEdgesTab
              client={client}
              searchParams={searchParams}
              setSearchParams={setSearchParams}
            />
          </Suspense>
        )}
      </div>
    </div>
  );
}
