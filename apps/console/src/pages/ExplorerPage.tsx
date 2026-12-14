// pages/ExplorerPage.tsx
// Graph Explorer workbench (#12816). Zero-effect, three-tab surface:
//   - Graph Explorer (default): search, Direct/Neighborhood graph, inspector
//   - Entity Matches: POST /api/v0/entities/resolve, paged by Go's next_offset
//   - Context & Relations: GET /api/v0/entities/{entity_id}/context rows
// Only the active tab mounts, so inactive tabs issue no requests. tab, q,
// entity_id, offset, and limit live in the query string; outside a router the
// same state lives in component state.
import { lazy, Suspense, useRef, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { ExplorerGraphTab } from "./explorer/ExplorerGraphTab";
import {
  buildExplorerTabSearch,
  EXPLORER_TABS,
  parseExplorerTab,
  withParams,
  type ExplorerParamsControl,
  type ExplorerTabId,
} from "./explorer/explorerTabState";
import "./explorer/explorerWorkbench.css";
import type { EshuApiClient } from "../api/client";
import { PageLoading } from "../components/PageLoading";
import { defaultServiceName } from "../console/defaultEntity";
import type { ConsoleModel } from "../console/types";

const ExplorerMatchesTab = lazy(() =>
  import("./explorer/ExplorerMatchesTab").then((m) => ({ default: m.ExplorerMatchesTab })),
);
const ExplorerContextTab = lazy(() =>
  import("./explorer/ExplorerContextTab").then((m) => ({ default: m.ExplorerContextTab })),
);

export interface ExplorerPageProps {
  readonly model: ConsoleModel;
  readonly client?: EshuApiClient;
  readonly onOpenService?: (name: string) => void;
  readonly title?: string;
  readonly intro?: string;
  readonly defaultQuery?: string;
}

export function ExplorerPage(props: ExplorerPageProps): React.JSX.Element {
  return useInRouterContext() ? (
    <ExplorerPageRouted {...props} />
  ) : (
    <ExplorerPageStandalone {...props} />
  );
}

function ExplorerPageRouted(props: ExplorerPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <ExplorerWorkbench
      {...props}
      key={clientKey(props.client)}
      params={{
        searchParams,
        setSearchParams: (next) => setSearchParams(next, { replace: true }),
      }}
    />
  );
}

function ExplorerPageStandalone(props: ExplorerPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <ExplorerWorkbench
      {...props}
      key={clientKey(props.client)}
      params={{
        searchParams,
        setSearchParams: (next) => setSearchParams(new URLSearchParams(next)),
      }}
    />
  );
}

// clientKey gives each API client a stable identity so a client switch
// remounts the workbench: the previous source's graph, selection, and
// in-flight reads are discarded instead of reset by an effect.
const clientKeys = new WeakMap<object, number>();
let nextClientKey = 1;
function clientKey(client: EshuApiClient | undefined): string {
  if (!client) return "no-client";
  let key = clientKeys.get(client);
  if (key === undefined) {
    key = nextClientKey;
    nextClientKey += 1;
    clientKeys.set(client, key);
  }
  return `client-${key}`;
}

function ExplorerWorkbench({
  client,
  defaultQuery,
  intro,
  model,
  onOpenService,
  params,
  title,
}: ExplorerPageProps & { readonly params: ExplorerParamsControl }): React.JSX.Element {
  const { searchParams, setSearchParams } = params;
  const live = model.source === "live" && !!client;
  const activeTab = parseExplorerTab(searchParams.get("tab"));
  const [layout, setLayout] = useState<"layered" | "radial">("layered");
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});
  // Auto-load a sensible default on open: an explicit deep link (?q=) or a
  // caller-provided defaultQuery wins; otherwise the first live catalog
  // service, so the explorer renders a graph instead of an empty canvas.
  const seed = live ? (searchParams.get("q") ?? defaultQuery ?? defaultServiceName(model)) : "";

  function selectTab(nextTab: ExplorerTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildExplorerTabSearch(searchParams, nextTab));
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = EXPLORER_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = EXPLORER_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  const lazyFallback = (
    <PageLoading className="explorer-tab-loading" message="Loading tab." title="Loading" />
  );

  return (
    <div className="page explorer-page" style={{ maxWidth: "none" }}>
      <div
        className="page-intro row"
        style={{
          justifyContent: "space-between",
          alignItems: "flex-end",
          flexWrap: "wrap",
          gap: 12,
        }}
      >
        <div>
          <h2>{title ?? "Graph Explorer"}</h2>
          <p>
            {intro ??
              (live
                ? "Search an entity, select any node, then center its real relationships from the inspector."
                : "Pan, zoom and drill into the relationship graph. Toggle layers, then select a node.")}
          </p>
        </div>
        {activeTab === "graph" ? (
          <div className="seg">
            <button
              className={layout === "layered" ? "active" : ""}
              onClick={() => setLayout("layered")}
              type="button"
            >
              Layered
            </button>
            <button
              className={layout === "radial" ? "active" : ""}
              onClick={() => setLayout("radial")}
              type="button"
            >
              Radial
            </button>
          </div>
        ) : null}
      </div>

      <div aria-label="Graph explorer workbench" className="explorer-tabs" role="tablist">
        {EXPLORER_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`explorer-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "explorer-tab active" : "explorer-tab"}
              id={`explorer-tab-${tab.id}`}
              key={tab.id}
              onClick={() => selectTab(tab.id)}
              onKeyDown={(event) => handleTabKeyDown(event, index)}
              ref={(node) => {
                tabRefs.current[tab.id] = node;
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
        aria-labelledby={`explorer-tab-${activeTab}`}
        id={`explorer-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "graph" ? (
          <ExplorerGraphTab
            client={client}
            layout={layout}
            live={live}
            model={model}
            onOpenService={onOpenService}
            onSearch={(query) => setSearchParams(withParams(searchParams, { q: query }))}
            seed={seed}
          />
        ) : activeTab === "matches" ? (
          <Suspense fallback={lazyFallback}>
            <ExplorerMatchesTab
              client={client}
              onExplore={(query) =>
                setSearchParams(
                  withParams(searchParams, { tab: null, q: query, offset: null, limit: null }),
                )
              }
              onOpenContext={(entityId) =>
                setSearchParams(
                  withParams(searchParams, {
                    tab: "context",
                    entity_id: entityId,
                    offset: null,
                    limit: null,
                  }),
                )
              }
              params={params}
            />
          </Suspense>
        ) : (
          <Suspense fallback={lazyFallback}>
            <ExplorerContextTab client={client} params={params} />
          </Suspense>
        )}
      </div>
    </div>
  );
}
