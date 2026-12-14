// pages/ReplatformingPage.tsx
// Zero-useEffect 5-tab Replatforming & Cloud Portability workbench:
//   - Tab 1 (default): Rogue & IaC Coverage (GET /api/v0/replatforming/posture + rogue-resources)
//   - Tab 2 (lazy):    Cloud Migration Estimator (GCP / Azure / Kubernetes target readiness)
//   - Tab 3 (lazy):    Rollups & Readiness (POST /api/v0/replatforming/rollups)
//   - Tab 4 (lazy):    Import Plans (POST /api/v0/replatforming/plans)
//   - Tab 5 (lazy):    Ownership Packets (POST /api/v0/replatforming/ownership-packets)
// Only the active tab mounts, so inactive tabs issue zero requests.

import { lazy, Suspense, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { ReplatformingPostureTab } from "./replatforming/ReplatformingPostureTab";
import {
  buildReplatformingTabSearch,
  isDriftScopedTab,
  parseReplatformingOffset,
  parseReplatformingTab,
  REPLATFORMING_TABS,
  type ReplatformingTabId,
} from "./replatforming/replatformingTabState";
import { ReplatformingFilters, type ReplatformingFormState } from "./ReplatformingFilters";
import {
  formFromSearch,
  hasAnchor,
  inventoryStatus,
  searchFromForm,
} from "./replatformingPageModel";
import { RouterSafeLink } from "./repositories/RouterSafeLink";
import "./replatformingPage.css";
import "./replatforming/replatformingWorkbench.css";
import type { EshuApiClient } from "../api/client";
import type { TargetCloud } from "../api/replatformingPosture";
import { loadReplatformingSelectors } from "../api/replatformingSelectors";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import type { ConsoleModel } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";

const ReplatformingMigrationTab = lazy(() =>
  import("./replatforming/ReplatformingMigrationTab").then((m) => ({
    default: m.ReplatformingMigrationTab,
  })),
);

const ReplatformingRollupsTab = lazy(() =>
  import("./replatforming/ReplatformingRollupsTab").then((m) => ({
    default: m.ReplatformingRollupsTab,
  })),
);

const ReplatformingPlansTab = lazy(() =>
  import("./replatforming/ReplatformingPlansTab").then((m) => ({
    default: m.ReplatformingPlansTab,
  })),
);

const ReplatformingOwnershipTab = lazy(() =>
  import("./replatforming/ReplatformingOwnershipTab").then((m) => ({
    default: m.ReplatformingOwnershipTab,
  })),
);

const staticNonGoals = [
  "does not run Terraform or any migration",
  "does not import resources or mutate cloud state",
  "does not write user repositories",
  "does not promote provider observations to ownership truth without reducer-owned evidence",
] as const;

export interface ReplatformingPageProps {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
}

type SetSearch = (next: URLSearchParams, options?: { readonly replace?: boolean }) => void;

export function ReplatformingPage(props: ReplatformingPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <ReplatformingPageRouted {...props} />
  ) : (
    <ReplatformingPageStandalone {...props} />
  );
}

function ReplatformingPageRouted(props: ReplatformingPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <ReplatformingWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next, opts) => setSearchParams(next, opts)}
    />
  );
}

function ReplatformingPageStandalone(props: ReplatformingPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <ReplatformingWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function ReplatformingWorkbenchShell({
  client,
  searchParams,
  setSearchParams,
}: ReplatformingPageProps & {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: SetSearch;
}): React.JSX.Element {
  const canLoad = client !== undefined;
  const activeTab = parseReplatformingTab(searchParams.get("tab"), searchParams);
  const driftScoped = isDriftScopedTab(activeTab);
  const applied = formFromSearch(searchParams);
  const offset = parseReplatformingOffset(searchParams.get("offset"));
  const appliedKey = searchFromForm(applied).toString();
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  const [targetCloud, setTargetCloud] = useState<TargetCloud>("gcp");
  const [draftSource, setDraftSource] = useState(appliedKey);
  const [form, setForm] = useState<ReplatformingFormState>(() => applied);
  const [reloadKey, setReloadKey] = useState(0);
  const [selectorRetry, setSelectorRetry] = useState(0);
  if (draftSource !== appliedKey) {
    setDraftSource(appliedKey);
    setForm(applied);
  }

  // Only load the AWS drift collector selector inventory when a drift-scoped
  // tab is active so Tab 1 (Rogue & IaC Coverage) and Tab 2 (Cloud Migration
  // Estimator) stay fast and focused on whole-estate cloud posture.
  const selectors = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Live Eshu API client unavailable."));
      return loadReplatformingSelectors(client, { signal });
    },
    [client, selectorRetry],
    {
      enabled: canLoad && driftScoped,
      fallbackError: "failed to load selector inventory",
      initialLoading: canLoad && driftScoped,
      resetDataOnReload: true,
    },
  );
  const inventory = selectors.data;
  const statusMessage = driftScoped
    ? inventoryStatus(inventory, selectors.loading, hasAnchor(applied))
    : "";

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const params = searchFromForm(form, activeTab);
    if (searchFromForm(form).toString() === appliedKey) {
      setReloadKey((key) => key + 1);
      if (params.toString() !== searchParams.toString()) {
        setSearchParams(params, { replace: true });
      }
      return;
    }
    setSearchParams(params);
  }

  function setPageOffset(nextOffset: number): void {
    setSearchParams(searchFromForm({ ...applied, offset: String(nextOffset) }, activeTab));
  }

  function selectTab(nextTab: ReplatformingTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildReplatformingTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = REPLATFORMING_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = REPLATFORMING_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  const tabProps = {
    applied,
    client,
    offset,
    onPageOffset: setPageOffset,
    reloadKey,
  };

  return (
    <div className="page replatforming-page" style={{ maxWidth: "none" }}>
      <div className="page-intro replatforming-intro">
        <div>
          <div style={{ display: "flex", alignItems: "center", gap: 10, flexWrap: "wrap" }}>
            <h2>Replatforming &amp; Cloud Portability</h2>
            <Badge tone="warn">read only</Badge>
          </div>
          <p>
            Identify rogue cloud resources unmanaged by Terraform, Terragrunt, Crossplane, or
            Kubernetes, and estimate what it takes to move IaC and non-IaC workloads to another
            cloud provider.
          </p>
        </div>
        <RouterSafeLink className="replatforming-intro-link" to="/cloud-drift">
          Inspect cloud drift evidence →
        </RouterSafeLink>
      </div>

      <div aria-label="Replatforming workbench views" className="replatforming-tabs" role="tablist">
        {REPLATFORMING_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`replatforming-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "replatforming-tab active" : "replatforming-tab"}
              id={`replatforming-tab-${tab.id}`}
              key={tab.id}
              onClick={() => selectTab(tab.id)}
              onKeyDown={(event) => handleTabKeyDown(event, index)}
              ref={(element) => {
                tabRefs.current[tab.id] = element;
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

      {driftScoped ? (
        <>
          <ReplatformingFilters
            canLoad={canLoad}
            form={form}
            inventory={inventory}
            onChange={setForm}
            onSubmit={submit}
          />
          {!canLoad ? <p className="inline-state">Live Eshu API connection unavailable.</p> : null}
          {statusMessage ? <p className="inline-state">{statusMessage}</p> : null}
          {selectors.error !== null ? (
            <div className="replatforming-error-bar" role="alert">
              <span className="src-err">Selector inventory unavailable: {selectors.error}</span>
              <button
                className="btn-ghost"
                onClick={() => setSelectorRetry((nonce) => nonce + 1)}
                type="button"
              >
                Retry
              </button>
            </div>
          ) : null}
        </>
      ) : null}

      <div
        aria-labelledby={`replatforming-tab-${activeTab}`}
        className="replatforming-panel"
        id={`replatforming-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "posture" ? (
          <ReplatformingPostureTab
            client={client}
            onOpenMigrationTab={() => selectTab("migration")}
            targetCloud={targetCloud}
          />
        ) : activeTab === "migration" ? (
          <Suspense
            fallback={
              <PageLoading
                className="replatforming-tab-loading"
                message="Loading cloud migration estimator."
                title="Loading Cloud Migration Estimator"
              />
            }
          >
            <ReplatformingMigrationTab
              client={client}
              onTargetCloudChange={setTargetCloud}
              targetCloud={targetCloud}
            />
          </Suspense>
        ) : activeTab === "rollups" ? (
          <Suspense
            fallback={
              <PageLoading
                className="replatforming-tab-loading"
                message="Loading drift rollup view."
                title="Loading Rollups"
              />
            }
          >
            <ReplatformingRollupsTab {...tabProps} />
          </Suspense>
        ) : activeTab === "plans" ? (
          <Suspense
            fallback={
              <PageLoading
                className="replatforming-tab-loading"
                message="Loading migration plan view."
                title="Loading Migration Plans"
              />
            }
          >
            <ReplatformingPlansTab {...tabProps} />
          </Suspense>
        ) : (
          <Suspense
            fallback={
              <PageLoading
                className="replatforming-tab-loading"
                message="Loading ownership packet view."
                title="Loading Ownership Packets"
              />
            }
          >
            <ReplatformingOwnershipTab {...tabProps} />
          </Suspense>
        )}
      </div>

      <div className="replatforming-boundary mt">
        <strong>No-execution boundary</strong>
        {staticNonGoals.map((goal) => (
          <span key={goal}>{goal}</span>
        ))}
      </div>
    </div>
  );
}
