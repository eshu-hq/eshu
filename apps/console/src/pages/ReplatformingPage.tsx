// pages/ReplatformingPage.tsx
// Zero-useEffect 3-tab Replatforming workbench (#12820):
//   - Tab 1 (default): Rollups & Readiness (POST /api/v0/replatforming/rollups)
//   - Tab 2 (lazy):    Migration Plans     (POST /api/v0/replatforming/plans)
//   - Tab 3 (lazy):    Ownership Packets   (POST /api/v0/replatforming/ownership-packets)
// The shell owns the bounded selector inventory (GET /api/v0/replatforming/selectors),
// the shared scope form, and ?tab= sync. Only the active tab mounts, so an
// inactive tab issues zero requests until it is selected.

import { lazy, Suspense, useRef, useState, type FormEvent, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { ReplatformingRollupsTab } from "./replatforming/ReplatformingRollupsTab";
import {
  buildReplatformingTabSearch,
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
import { loadReplatformingSelectors } from "../api/replatformingSelectors";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import type { ConsoleModel } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";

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
  const activeTab = parseReplatformingTab(searchParams.get("tab"));
  const applied = formFromSearch(searchParams);
  const offset = parseReplatformingOffset(searchParams.get("offset"));
  const appliedKey = searchFromForm(applied).toString();
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  // The draft follows the submitted URL whenever the scope or page changes
  // (back/forward, pagination, deep link), adjusted during render rather than
  // in an effect.
  const [draftSource, setDraftSource] = useState(appliedKey);
  const [form, setForm] = useState<ReplatformingFormState>(() => applied);
  const [reloadKey, setReloadKey] = useState(0);
  const [selectorRetry, setSelectorRetry] = useState(0);
  if (draftSource !== appliedKey) {
    setDraftSource(appliedKey);
    setForm(applied);
  }

  const selectors = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("Live Eshu API client unavailable."));
      return loadReplatformingSelectors(client, { signal });
    },
    [client, selectorRetry],
    {
      enabled: canLoad,
      fallbackError: "failed to load selector inventory",
      initialLoading: canLoad,
      resetDataOnReload: true,
    },
  );
  const inventory = selectors.data;
  const statusMessage = inventoryStatus(inventory, selectors.loading, hasAnchor(applied));

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const params = searchFromForm(form, activeTab);
    // Compare canonical scope keys, not raw URLs: a reordered deep link or a
    // tab switch can spell the same scope differently, and the tab fetch keys
    // on the canonical form, so only a reload nonce re-runs it.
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
        <h2>Replatforming plans</h2>
        <Badge tone="warn">read only</Badge>
        <RouterSafeLink className="replatforming-intro-link" to="/cloud-drift">
          Inspect cloud drift evidence
        </RouterSafeLink>
      </div>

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

      <div className="replatforming-boundary mt">
        <strong>No-execution boundary</strong>
        {staticNonGoals.map((goal) => (
          <span key={goal}>{goal}</span>
        ))}
      </div>

      <div
        aria-label="Replatforming workbench views"
        className="replatforming-tabs mt"
        role="tablist"
      >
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

      <div
        aria-labelledby={`replatforming-tab-${activeTab}`}
        className="replatforming-panel"
        id={`replatforming-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "rollups" ? (
          <ReplatformingRollupsTab {...tabProps} />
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
    </div>
  );
}
