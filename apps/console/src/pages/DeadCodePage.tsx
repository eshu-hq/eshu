// pages/DeadCodePage.tsx
// Zero-useEffect 3-tab Dead Code Workbench (#12806):
//   - Tab 1 (default): Repository Scan (POST /api/v0/code/dead-code)
//   - Tab 2 (lazy): Cross-Repo Liveness (POST /api/v0/code/dead-code/cross-repo)
//   - Tab 3 (lazy): Investigation Packet (POST /api/v0/code/dead-code/investigate)

import { lazy, Suspense, useRef, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { DeadCodeScanTab } from "./deadCode/DeadCodeScanTab";
import {
  buildDeadCodeTabSearch,
  DEAD_CODE_TABS,
  parseDeadCodeTab,
  type DeadCodeTabId,
} from "./deadCode/deadCodeTabState";
import "./deadCode/deadCodeWorkbench.css";
import "./liveInventory.css";
import type { EshuApiClient } from "../api/client";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import { StudioHeader } from "../components/studio";
import "../components/studio/studioPrimitives.css";
import type { ConsoleModel } from "../console/types";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";

const DeadCodeCrossRepoTab = lazy(() =>
  import("./deadCode/DeadCodeCrossRepoTab").then((m) => ({
    default: m.DeadCodeCrossRepoTab,
  })),
);

const DeadCodeInvestigationTab = lazy(() =>
  import("./deadCode/DeadCodeInvestigationTab").then((m) => ({
    default: m.DeadCodeInvestigationTab,
  })),
);

export interface DeadCodePageProps {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly repositoryCatalog?: RepositoryCatalogState;
}

export function DeadCodePage(props: DeadCodePageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? <DeadCodePageRouted {...props} /> : <DeadCodePageStandalone {...props} />;
}

function DeadCodePageRouted(props: DeadCodePageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <DeadCodeWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next, opts) => setSearchParams(next, opts)}
    />
  );
}

function DeadCodePageStandalone(props: DeadCodePageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <DeadCodeWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function DeadCodeWorkbenchShell({
  client,
  model,
  repositoryCatalog,
  searchParams,
  setSearchParams,
}: DeadCodePageProps & {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}): React.JSX.Element {
  const activeTab = parseDeadCodeTab(searchParams.get("tab"));
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  function selectTab(nextTab: DeadCodeTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildDeadCodeTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = DEAD_CODE_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = DEAD_CODE_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  const indexedRepos = repositoryCatalog?.repositories.length ?? 0;

  return (
    <div className="page dead-code-page">
      <StudioHeader
        badge={
          <Badge tone="teal">
            {indexedRepos > 0
              ? `${indexedRepos} indexed ${indexedRepos === 1 ? "repository" : "repositories"}`
              : "Graph-backed"}
          </Badge>
        }
        description="Inspect graph-backed dead-code candidates, cross-repo liveness classifications, and bounded investigation packets grouped by repository. Select a location to open the source file."
        eyebrow="Services · Dead Code"
        title="Dead code"
      />

      <div aria-label="Dead-code workbench views" className="dead-code-tabs" role="tablist">
        {DEAD_CODE_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`dead-code-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "dead-code-tab active" : "dead-code-tab"}
              id={`dead-code-tab-${tab.id}`}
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
        aria-labelledby={`dead-code-tab-${activeTab}`}
        id={`dead-code-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "scan" ? (
          <DeadCodeScanTab
            client={client}
            model={model}
            repositoryCatalog={repositoryCatalog}
            searchParams={searchParams}
            setSearchParams={setSearchParams}
          />
        ) : activeTab === "cross-repo" ? (
          <Suspense
            fallback={
              <PageLoading
                message="Loading cross-repo liveness classification."
                title="Loading Cross-Repo Liveness"
              />
            }
          >
            <DeadCodeCrossRepoTab
              client={client}
              repositoryCatalog={repositoryCatalog}
              searchParams={searchParams}
              setSearchParams={setSearchParams}
            />
          </Suspense>
        ) : (
          <Suspense
            fallback={
              <PageLoading
                message="Loading dead-code investigation packet."
                title="Loading Investigation Packet"
              />
            }
          >
            <DeadCodeInvestigationTab
              client={client}
              repositoryCatalog={repositoryCatalog}
              searchParams={searchParams}
              setSearchParams={setSearchParams}
            />
          </Suspense>
        )}
      </div>
    </div>
  );
}
