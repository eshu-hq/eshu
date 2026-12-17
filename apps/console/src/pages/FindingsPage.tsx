// pages/FindingsPage.tsx
// Zero-useEffect 4-tab Security Findings & Scanning Alerts Workbench (#12791):
//   - Tab 1 (Unified Worklist): dead-code + reachable vulnerability worklist
//   - Tab 2 (Cloud Security Findings): GET /api/v0/security/findings/summary + /findings
//   - Tab 3 (Code Scanning): GET /api/v0/supply-chain/code-scanning/alerts
//   - Tab 4 (Secret Scanning): GET /api/v0/supply-chain/secret-scanning/alerts (metadata_only)

import { lazy, Suspense, useMemo, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import {
  buildFindingsSearchParams,
  FINDINGS_WORKBENCH_TABS,
  queryStateFromSearch,
  TAB_SCOPED_QUERY_KEYS,
  type FindingsWorkbenchTab,
} from "./findings/findingsTabState";
import { FindingsWorklistTab } from "./findings/FindingsWorklistTab";
import type { EshuApiClient } from "../api/client";
import { Badge } from "../components/atoms";
import { StudioHeader } from "../components/studio";
import "../components/studio/studioPrimitives.css";
import type { ConsoleModel } from "../console/types";
import type { RepositoryCatalogState } from "../repositoryCatalogLifecycle";
import "./liveInventory.css";
import "./findingsPage.css";

const FindingsCloudTab = lazy(() => import("./findings/FindingsCloudTab"));
const FindingsCodeScanningTab = lazy(() => import("./findings/FindingsCodeScanningTab"));
const FindingsSecretScanningTab = lazy(() => import("./findings/FindingsSecretScanningTab"));

export interface FindingsPageProps {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly repositoryCatalog?: RepositoryCatalogState;
}

export function FindingsPage(props: FindingsPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  if (inRouter) return <FindingsPageRouterBound {...props} />;
  return <FindingsPageStandalone {...props} />;
}

function FindingsPageRouterBound(props: FindingsPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <FindingsPageContent
      {...props}
      inRouter
      searchParams={searchParams}
      setSearchParams={setSearchParams}
    />
  );
}

function FindingsPageStandalone(props: FindingsPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState<URLSearchParams>(() => new URLSearchParams());
  return (
    <FindingsPageContent
      {...props}
      inRouter={false}
      searchParams={searchParams}
      setSearchParams={setSearchParams}
    />
  );
}

interface FindingsPageContentProps extends FindingsPageProps {
  readonly inRouter: boolean;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (next: URLSearchParams) => void;
}

function FindingsPageContent({
  client,
  inRouter,
  model,
  repositoryCatalog,
  searchParams,
  setSearchParams,
}: FindingsPageContentProps): React.JSX.Element {
  const query = useMemo(() => queryStateFromSearch(searchParams), [searchParams]);

  function patchQuery(patch: Readonly<Record<string, string | null>>): void {
    setSearchParams(buildFindingsSearchParams(searchParams, patch));
  }

  function selectTab(nextTab: FindingsWorkbenchTab): void {
    if (nextTab === query.tab) return;
    // Clear tab-scoped filters on tab switch so incompatible filter domains
    // (e.g. Cloud uppercase severity vs Code Scanning lowercase severity, or
    // Code Scanning state vs Secret Scanning state) never leak across tabs.
    const cleared: Record<string, string | null> = { tab: nextTab };
    for (const key of TAB_SCOPED_QUERY_KEYS) cleared[key] = null;
    patchQuery(cleared);
  }

  function onTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, idx: number): void {
    const count = FINDINGS_WORKBENCH_TABS.length;
    let nextIdx = -1;
    if (event.key === "ArrowRight") nextIdx = (idx + 1) % count;
    else if (event.key === "ArrowLeft") nextIdx = (idx - 1 + count) % count;
    else if (event.key === "Home") nextIdx = 0;
    else if (event.key === "End") nextIdx = count - 1;
    if (nextIdx >= 0) {
      event.preventDefault();
      const target = FINDINGS_WORKBENCH_TABS[nextIdx];
      if (!target) return;
      selectTab(target.id);
      document.getElementById(`findings-tab-${target.id}`)?.focus();
    }
  }

  return (
    <div className="page findings-page" style={{ maxWidth: "none" }}>
      <StudioHeader
        badge={
          <Badge tone={client ? "teal" : "warn"}>
            {client ? "4 security workbenches" : "offline snapshot"}
          </Badge>
        }
        description="Unified worklist for dead code and reachable vulnerabilities, plus paginated cloud security findings, code scanning alerts, and metadata-only secret scanning alerts."
        eyebrow="Security · Findings"
        title="Findings"
      />

      <div aria-label="Findings workbench views" className="seg findings-tabs" role="tablist">
        {FINDINGS_WORKBENCH_TABS.map((item, idx) => {
          const active = query.tab === item.id;
          return (
            <button
              aria-controls={`findings-panel-${item.id}`}
              aria-selected={active}
              className={active ? "active" : undefined}
              id={`findings-tab-${item.id}`}
              key={item.id}
              onClick={() => selectTab(item.id)}
              onKeyDown={(e) => onTabKeyDown(e, idx)}
              role="tab"
              tabIndex={active ? 0 : -1}
              type="button"
            >
              {item.label}
            </button>
          );
        })}
      </div>

      <div
        aria-labelledby={`findings-tab-${query.tab}`}
        id={`findings-panel-${query.tab}`}
        role="tabpanel"
      >
        {query.tab === "worklist" ? (
          <FindingsWorklistTab inRouter={inRouter} model={model} />
        ) : (
          <Suspense
            fallback={
              <div className="conn-state compact" role="status">
                <div aria-hidden className="conn-spinner" />
                <p>Loading findings view…</p>
              </div>
            }
          >
            {query.tab === "cloud" ? (
              <FindingsCloudTab
                client={client}
                inRouter={inRouter}
                onPatchQuery={patchQuery}
                query={query}
              />
            ) : query.tab === "code" ? (
              <FindingsCodeScanningTab
                client={client}
                inRouter={inRouter}
                onPatchQuery={patchQuery}
                query={query}
                repositoryCatalog={repositoryCatalog}
              />
            ) : (
              <FindingsSecretScanningTab
                client={client}
                inRouter={inRouter}
                onPatchQuery={patchQuery}
                query={query}
                repositoryCatalog={repositoryCatalog}
              />
            )}
          </Suspense>
        )}
      </div>
    </div>
  );
}
