// pages/NodesPage.tsx
// Nodes workbench (#3396, #12818). Zero raw effects; two tabs driven by the
// ?tab= URL parameter (local state when rendered without a router), each
// mounted only while active so an inactive tab issues zero network requests:
//   - Entity Inventory (default): per-kind stat tiles and chips, name search,
//     and a server-paged table from GET /api/v0/graph/entities. Selecting a
//     row opens its live context in an inspector.
//   - Entity Context & Provenance (lazy): one node's context, relationships,
//     and truth provenance from GET /api/v0/entities/{entity_id}/context.
// The URL also carries ?kind=, ?q=, and ?entity= so a view deep-links.
import { lazy, Suspense, useRef, useState } from "react";
import type { KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import type { EshuApiClient } from "../api/client";
import { PageLoading } from "../components/PageLoading";
import { NodesInventoryTab } from "./nodes/NodesInventoryTab";
import { NODES_TABS, parseNodesTab, withParam } from "./nodes/nodesTabs";
import type { NodesTabId } from "./nodes/nodesTabs";
import "./repositories/repositoriesWorkbench.css";
import "./nodes/nodesWorkbench.css";
import "./liveInventory.css";

const NodesContextTab = lazy(() =>
  import("./nodes/NodesContextTab").then((m) => ({ default: m.NodesContextTab })),
);

export interface NodesPageProps {
  readonly client?: EshuApiClient;
  readonly sourceLabel?: string;
}

// NodesPage keeps its view state in the URL inside a router; rendered
// standalone (no <Router>), it holds the same search state locally so the page
// never calls a router-only hook outside a router.
export function NodesPage(props: NodesPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? <NodesPageRouted {...props} /> : <NodesPageStandalone {...props} />;
}

function NodesPageRouted(props: NodesPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <NodesWorkbench
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(next, { replace: true })}
    />
  );
}

function NodesPageStandalone(props: NodesPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <NodesWorkbench
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function NodesWorkbench({
  client,
  sourceLabel = "live",
  searchParams,
  setSearchParams,
}: NodesPageProps & {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (next: URLSearchParams) => void;
}): React.JSX.Element {
  const activeTab = parseNodesTab(searchParams.get("tab"));
  const kind = (searchParams.get("kind") ?? "").trim() || null;
  const q = searchParams.get("q") ?? "";
  const entity = (searchParams.get("entity") ?? "").trim() || null;
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  function selectTab(nextTab: NodesTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(withParam(searchParams, "tab", nextTab === "inventory" ? null : nextTab));
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = NODES_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = NODES_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  return (
    <div className="page nodes-page">
      <div className="page-intro">
        <h2>Nodes</h2>
        <p>
          Every first-class entity Eshu has materialised in the graph — services, repositories,
          libraries, container images, environments, cloud resources, identity, and networking —
          from <span className="mono">GET /api/v0/graph/entities</span>. Pick a kind, then select a
          node to read its live context and provenance.
        </p>
      </div>

      <div aria-label="Nodes workbench views" className="repo-workbench-tabs" role="tablist">
        {NODES_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`nodes-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "repo-workbench-tab active" : "repo-workbench-tab"}
              id={`nodes-tab-${tab.id}`}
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
        aria-labelledby={`nodes-tab-${activeTab}`}
        id={`nodes-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "inventory" ? (
          <NodesInventoryTab
            client={client}
            initialQuery={q}
            kind={kind}
            onQueryChange={(next) => setSearchParams(withParam(searchParams, "q", next))}
            onSelectEntity={(id) => setSearchParams(withParam(searchParams, "entity", id))}
            onSelectKind={(next) => setSearchParams(withParam(searchParams, "kind", next))}
            selectedId={entity}
            sourceLabel={sourceLabel}
          />
        ) : (
          <Suspense
            fallback={<PageLoading message="Loading node context." title="Loading Node Context" />}
          >
            <NodesContextTab
              client={client}
              entityId={entity}
              onSelectEntity={(id) => setSearchParams(withParam(searchParams, "entity", id))}
            />
          </Suspense>
        )}
      </div>
    </div>
  );
}
