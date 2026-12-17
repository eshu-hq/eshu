// pages/RepositoriesPage.tsx
// Repositories workbench (#12804). Zero raw effects; three tabs driven by the
// ?tab= URL parameter (local state when rendered without a router), each
// mounted only while active so an inactive tab issues zero network requests:
//   - Directory (default): catalog-backed, client-windowed table + grouped
//     view over the boot repository catalog, with a repository inspector
//     (overview, context, coverage, deployed infrastructure, manifests).
//   - Language Inventory (lazy): offset-paged language buckets and drilldown.
//   - Manifest Dependencies (lazy): keyset-paged declared dependencies.
import { lazy, Suspense, useRef, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import type { EshuApiClient } from "../api/client";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import { StudioHeader } from "../components/studio";
import type { ConsoleModel } from "../console/types";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";
import { RepositoriesDirectoryTab } from "./repositories/RepositoriesDirectoryTab";
import {
  parseRepositoriesTab,
  REPOSITORIES_TABS,
  type RepositoriesTabId,
} from "./repositories/repositoriesTabs";
import "./repositories.css";
import "./repositories/repositoriesWorkbench.css";
import "./liveInventory.css";

const RepositoryLanguagesTab = lazy(() =>
  import("./repositories/RepositoryLanguagesTab").then((m) => ({
    default: m.RepositoryLanguagesTab,
  })),
);
const RepositoryManifestsTab = lazy(() =>
  import("./repositories/RepositoryManifestsTab").then((m) => ({
    default: m.RepositoryManifestsTab,
  })),
);

export interface RepositoriesPageProps {
  readonly client?: EshuApiClient;
  readonly model?: ConsoleModel;
  readonly repositoryCatalog?: RepositoryCatalogState;
  readonly onOpenService?: (name: string) => void;
}

// RepositoriesPage keeps the active tab in ?tab= inside a router; rendered
// standalone (no <Router>), it holds the same search state locally so the page
// never calls a router-only hook outside a router.
export function RepositoriesPage(props: RepositoriesPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <RepositoriesPageRouted {...props} />
  ) : (
    <RepositoriesPageStandalone {...props} />
  );
}

function RepositoriesPageRouted(props: RepositoriesPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <RepositoriesWorkbench
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(next, { replace: true })}
    />
  );
}

function RepositoriesPageStandalone(props: RepositoriesPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <RepositoriesWorkbench
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function RepositoriesWorkbench({
  client,
  model,
  repositoryCatalog,
  onOpenService,
  searchParams,
  setSearchParams,
}: RepositoriesPageProps & {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (next: URLSearchParams) => void;
}): React.JSX.Element {
  const activeTab = parseRepositoriesTab(searchParams.get("tab"));
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  function selectTab(nextTab: RepositoriesTabId): void {
    if (nextTab === activeTab) return;
    const next = new URLSearchParams(searchParams);
    if (nextTab === "directory") next.delete("tab");
    else next.set("tab", nextTab);
    setSearchParams(next);
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = REPOSITORIES_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = REPOSITORIES_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  const repoCount =
    repositoryCatalog && repositoryCatalog.kind !== "loading"
      ? repositoryCatalog.repositories.length
      : (model?.runtime.repositories ?? 0);

  return (
    <div className="page repositories-page">
      <StudioHeader
        badge={repoCount > 0 ? <Badge tone="teal">{`${repoCount} indexed`}</Badge> : undefined}
        description="Browse the live repository inventory, inspect language mix and declared manifests, or group by role, platform, org, and dependency cluster."
        title="Repositories"
      />

      <div aria-label="Repositories workbench views" className="repo-workbench-tabs" role="tablist">
        {REPOSITORIES_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`repositories-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "repo-workbench-tab active" : "repo-workbench-tab"}
              id={`repositories-tab-${tab.id}`}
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
        aria-labelledby={`repositories-tab-${activeTab}`}
        id={`repositories-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "directory" ? (
          <RepositoriesDirectoryTab
            client={client}
            model={model}
            repositoryCatalog={repositoryCatalog}
            onOpenService={onOpenService}
          />
        ) : activeTab === "languages" ? (
          <Suspense
            fallback={
              <PageLoading message="Loading language inventory." title="Loading Languages" />
            }
          >
            <RepositoryLanguagesTab client={client} />
          </Suspense>
        ) : (
          <Suspense
            fallback={
              <PageLoading message="Loading manifest dependencies." title="Loading Manifests" />
            }
          >
            <RepositoryManifestsTab client={client} repositoryCatalog={repositoryCatalog} />
          </Suspense>
        )}
      </div>
    </div>
  );
}
