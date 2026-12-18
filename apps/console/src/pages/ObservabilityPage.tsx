// pages/ObservabilityPage.tsx
// Zero-useEffect 4-tab Observability workbench:
//   - Coverage & Matrix: GET /api/v0/observability/coverage/correlations
//   - Dashboards (lazy): GET /api/v0/observability/dashboards
//   - Rules & Alerts (lazy): GET /api/v0/observability/rules
//   - Signals & Telemetry (lazy): GET /api/v0/observability/signals
// Each tab owns its own async resource and mounts only when active.

import { lazy, Suspense, useRef, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { ObservabilityCoverageTab } from "./observability/ObservabilityCoverageTab";
import {
  buildObservabilityTabSearch,
  OBSERVABILITY_TABS,
  parseObservabilityTab,
  type ObservabilityTabId,
} from "./observability/observabilityTabState";
import "./observability/observabilityWorkbench.css";
import type { EshuApiClient } from "../api/client";
import { OBSERVABILITY_PROVIDERS } from "../api/eshuObservability";
import { PageLoading } from "../components/PageLoading";
import { StudioHeader } from "../components/studio";

const ObservabilityDashboardsTab = lazy(() =>
  import("./observability/ObservabilityDashboardsTab").then((m) => ({
    default: m.ObservabilityDashboardsTab,
  })),
);
const ObservabilityRulesTab = lazy(() =>
  import("./observability/ObservabilityRulesTab").then((m) => ({
    default: m.ObservabilityRulesTab,
  })),
);
const ObservabilitySignalsTab = lazy(() =>
  import("./observability/ObservabilitySignalsTab").then((m) => ({
    default: m.ObservabilitySignalsTab,
  })),
);

const PROVIDER_ANCHORS = OBSERVABILITY_PROVIDERS.join(", ");

export function ObservabilityPage({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <ObservabilityPageRouted client={client} />
  ) : (
    <ObservabilityPageStandalone client={client} />
  );
}

function ObservabilityPageRouted({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const activeTab = parseObservabilityTab(searchParams.get("tab"));
  return (
    <ObservabilityShell
      activeTab={activeTab}
      client={client}
      onSelectTab={(nextTab) => {
        if (nextTab === activeTab) return;
        setSearchParams(buildObservabilityTabSearch(nextTab), { replace: true });
      }}
    />
  );
}

function ObservabilityPageStandalone({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [activeTab, setActiveTab] = useState<ObservabilityTabId>("coverage");
  return (
    <ObservabilityShell
      activeTab={activeTab}
      client={client}
      onSelectTab={(nextTab) => setActiveTab(nextTab)}
    />
  );
}

function ObservabilityShell({
  activeTab,
  client,
  onSelectTab,
}: {
  readonly activeTab: ObservabilityTabId;
  readonly client?: EshuApiClient;
  readonly onSelectTab: (nextTab: ObservabilityTabId) => void;
}): React.JSX.Element {
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = OBSERVABILITY_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = OBSERVABILITY_TABS[nextIndex];
    if (!target) return;
    onSelectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  const lazyFallback = <PageLoading message="Loading observability tab." title="Loading tab" />;

  return (
    <div className="page">
      <StudioHeader
        description={`Live coverage correlations and fleet observability assets (dashboards, rules, alerts, logs, traces, and scrape targets). Provider anchors: ${PROVIDER_ANCHORS}.`}
        eyebrow="Observability · Coverage & Telemetry"
        title="Observability"
      />

      <div aria-label="Observability workbench views" className="obs-tabs" role="tablist">
        {OBSERVABILITY_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`observability-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "obs-tab active" : "obs-tab"}
              id={`observability-tab-${tab.id}`}
              key={tab.id}
              onClick={() => onSelectTab(tab.id)}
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
        aria-labelledby={`observability-tab-${activeTab}`}
        id={`observability-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "coverage" ? (
          <ObservabilityCoverageTab client={client} />
        ) : activeTab === "dashboards" ? (
          <Suspense fallback={lazyFallback}>
            <ObservabilityDashboardsTab client={client} />
          </Suspense>
        ) : activeTab === "rules" ? (
          <Suspense fallback={lazyFallback}>
            <ObservabilityRulesTab client={client} />
          </Suspense>
        ) : (
          <Suspense fallback={lazyFallback}>
            <ObservabilitySignalsTab client={client} />
          </Suspense>
        )}
      </div>
    </div>
  );
}
