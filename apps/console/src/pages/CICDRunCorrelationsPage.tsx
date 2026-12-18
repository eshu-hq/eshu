import { lazy, Suspense, useRef, useState, type KeyboardEvent } from "react";
import { useSearchParams } from "react-router";

import type { EshuApiClient } from "../api/client";
import type { RepoListItem } from "../api/repoCatalog";
import { Badge } from "../components/atoms";
import { StudioHeader } from "../components/studio";
import type { ConsoleModel } from "../console/types";
import { CicdLoading } from "./cicd/cicdFormat";
import {
  activeCicdTab,
  CICD_TABS,
  correlationFiltersFromSearch,
  correlationSearchParams,
  EMPTY_CORRELATION_FORM,
  sharedFiltersFromCorrelation,
  type CicdCorrelationFormState,
  type CicdTab,
} from "./cicd/cicdUrlState";
import "./cicdRunCorrelationsPage.css";

const CicdCorrelationsPanel = lazy(() => import("./cicd/CicdCorrelationsPanel"));
const CicdRunsPanel = lazy(() => import("./cicd/CicdRunsPanel"));
const CicdDeploymentsPanel = lazy(() => import("./cicd/CicdDeploymentsPanel"));

export function CICDRunCorrelationsPage({
  client,
  model,
  repositories = [],
}: {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly repositories?: readonly RepoListItem[];
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const [demoCleared, setDemoCleared] = useState(false);
  const tabRefs = useRef<Partial<Record<CicdTab, HTMLButtonElement | null>>>({});
  const demoMode = model.source === "demo";
  const canLoad = (model.source === "live" || demoMode) && client !== undefined;
  const tab = activeCicdTab(searchParams);
  const applied = correlationFiltersFromSearch(searchParams, demoMode, demoCleared);
  const sharedFilters = sharedFiltersFromCorrelation(applied);

  const selectTab = (next: CicdTab, focus = false): void => {
    if (next !== tab) setSearchParams(correlationSearchParams(next, applied));
    if (focus) tabRefs.current[next]?.focus();
  };
  const resetCorrelationFilters = (): void => {
    if (demoMode) setDemoCleared(true);
    setSearchParams(correlationSearchParams(tab, EMPTY_CORRELATION_FORM));
  };
  const pivotToCorrelations = (target: Partial<CicdCorrelationFormState>): void => {
    if (demoMode) setDemoCleared(true);
    setSearchParams(
      correlationSearchParams("correlations", {
        ...EMPTY_CORRELATION_FORM,
        ...target,
        inventoryGroup: applied.inventoryGroup,
        limit: applied.limit,
      }),
    );
  };

  const onTabKey = (event: KeyboardEvent<HTMLButtonElement>): void => {
    const index = CICD_TABS.findIndex((entry) => entry.id === tab);
    const last = CICD_TABS.length - 1;
    const nextIdx: Record<string, number> = {
      ArrowLeft: index === 0 ? last : index - 1,
      ArrowRight: index === last ? 0 : index + 1,
      End: last,
      Home: 0,
    };
    const targetIndex = nextIdx[event.key];
    if (targetIndex === undefined) return;
    event.preventDefault();
    const target = CICD_TABS[targetIndex];
    if (target) selectTab(target.id, true);
  };

  return (
    <div className="page cicd-page" style={{ maxWidth: "none" }}>
      <StudioHeader
        badge={
          <Badge tone={canLoad ? "teal" : "warn"}>
            {canLoad ? (demoMode ? "demo fixtures" : "live API") : "connect live API"}
          </Badge>
        }
        description="Inspect workflow runs, deployment correlations, and artifact-to-commit evidence."
        eyebrow="Delivery · CI/CD Correlations"
        title="CI/CD run correlations"
      />
      <div aria-label="CI/CD workbench views" className="seg cicd-tabs" role="tablist">
        {CICD_TABS.map((entry) => (
          <button
            aria-controls={tab === entry.id ? `cicd-panel-${entry.id}` : undefined}
            aria-selected={tab === entry.id}
            className={tab === entry.id ? "active" : ""}
            id={`cicd-tab-${entry.id}`}
            key={entry.id}
            onClick={() => selectTab(entry.id)}
            onKeyDown={onTabKey}
            ref={(node) => {
              tabRefs.current[entry.id] = node;
            }}
            role="tab"
            tabIndex={tab === entry.id ? 0 : -1}
            type="button"
          >
            {entry.label}
          </button>
        ))}
      </div>
      <div aria-labelledby={`cicd-tab-${tab}`} id={`cicd-panel-${tab}`} role="tabpanel">
        <Suspense fallback={<CicdLoading label="Loading CI/CD view..." />}>
          {tab === "correlations" ? (
            <CicdCorrelationsPanel
              applied={applied}
              canLoad={canLoad}
              client={client}
              demoMode={demoMode}
              onApply={(next) => setSearchParams(correlationSearchParams(tab, next))}
              onReset={resetCorrelationFilters}
              repositories={repositories}
            />
          ) : tab === "runs" ? (
            <CicdRunsPanel
              canLoad={canLoad}
              client={client}
              onPivotCorrelate={pivotToCorrelations}
              sharedFilters={sharedFilters}
            />
          ) : (
            <CicdDeploymentsPanel
              canLoad={canLoad}
              client={client}
              onPivotCorrelate={pivotToCorrelations}
              sharedFilters={sharedFilters}
            />
          )}
        </Suspense>
      </div>
    </div>
  );
}
