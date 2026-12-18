// pages/ChangedSincePage.tsx
// Zero-useEffect, zero-setTimeout 3-tab Changed Since workbench (#12821):
//   - Tab 1 (default): Generation Delta (GET /api/v0/freshness/changed-since + bounded /generations)
//   - Tab 2 (lazy): Service Changes (GET /api/v0/freshness/services/changed-since)
//   - Tab 3 (lazy): Packet Comparison (evidencePacketDelta.ts)
// Supports standalone router-free rendering via useInRouterContext().

import { lazy, Suspense, useRef, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { ChangedSinceDeltaTab } from "./changedSince/ChangedSinceDeltaTab";
import {
  buildChangedSinceTabSearch,
  CHANGED_SINCE_TABS,
  parseChangedSinceTab,
  type ChangedSinceTabId,
} from "./changedSince/changedSinceTabState";
import type { EshuApiClient } from "../api/client";
import type { RepoListItem } from "../api/repoCatalog";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import { StudioHeader } from "../components/studio";
import "./changedSincePage.css";

const ChangedSinceServiceTab = lazy(() =>
  import("./changedSince/ChangedSinceServiceTab").then((module) => ({
    default: module.ChangedSinceServiceTab,
  })),
);

const ChangedSincePacketTab = lazy(() =>
  import("./changedSince/ChangedSincePacketTab").then((module) => ({
    default: module.ChangedSincePacketTab,
  })),
);

export interface ChangedSincePageProps {
  readonly client?: EshuApiClient;
  readonly repositories?: readonly RepoListItem[];
}

export function ChangedSincePage(props: ChangedSincePageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <ChangedSincePageRouted {...props} />
  ) : (
    <ChangedSincePageStandalone {...props} />
  );
}

function ChangedSincePageRouted(props: ChangedSincePageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <ChangedSinceWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next, opts) => setSearchParams(next, opts)}
    />
  );
}

function ChangedSincePageStandalone(props: ChangedSincePageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <ChangedSinceWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function ChangedSinceWorkbenchShell({
  client,
  repositories = [],
  searchParams,
  setSearchParams,
}: ChangedSincePageProps & {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}): React.JSX.Element {
  const activeTab = parseChangedSinceTab(searchParams);
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  function selectTab(nextTab: ChangedSinceTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildChangedSinceTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = CHANGED_SINCE_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = CHANGED_SINCE_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  return (
    <div className="page changed-since-page" style={{ maxWidth: "none" }}>
      <StudioHeader
        badge={<Badge tone="teal">freshness</Badge>}
        description="Compare repository and service graph state across retained ingestion generations and inspect evidence packet deltas."
        eyebrow="Graph · Freshness & Deltas"
        title="Changed Since"
      />

      <div aria-label="Changed Since workbench views" className="changed-since-tabs" role="tablist">
        {CHANGED_SINCE_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`changed-since-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "changed-since-tab active" : "changed-since-tab"}
              id={`changed-since-tab-${tab.id}`}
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
        aria-labelledby={`changed-since-tab-${activeTab}`}
        id={`changed-since-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "delta" ? (
          <ChangedSinceDeltaTab
            client={client}
            onSwitchTab={selectTab}
            repositories={repositories}
            searchParams={searchParams}
            setSearchParams={setSearchParams}
          />
        ) : activeTab === "service" ? (
          <Suspense
            fallback={
              <PageLoading
                message="Loading service lineage changes."
                title="Loading Service Changes"
              />
            }
          >
            <ChangedSinceServiceTab
              client={client}
              onSwitchTab={selectTab}
              repositories={repositories}
              searchParams={searchParams}
              setSearchParams={setSearchParams}
            />
          </Suspense>
        ) : (
          <Suspense
            fallback={
              <PageLoading
                message="Loading evidence packet comparison."
                title="Loading Packet Comparison"
              />
            }
          >
            <ChangedSincePacketTab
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
