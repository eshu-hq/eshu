// pages/ExposurePathPage.tsx
// Exposure Path & Attack Surface Workbench (#3403, #12795).
// Zero-useEffect 4-tab console surface:
//   - Tab 1 (default): Service Ingress Path (entrypoint-first ingress chain + Advanced handler trace)
//   - Tab 2 (lazy): Compute Exposure Posture (summary rollup + resource posture list)
//   - Tab 3 (lazy): Security Groups (AWS EC2 security group risk flags, rules, and ENI attachments)
//   - Tab 4 (lazy): Cloudflare Edge (DNS origin-bypass risks, zones, WAF rulesets, and Access apps)

import { lazy, Suspense, useRef, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { ExposureIngressTab } from "./exposure/ExposureIngressTab";
import {
  buildExposureTabSearch,
  EXPOSURE_TABS,
  parseExposureTab,
  type ExposureTabId,
} from "./exposure/exposureTabState";
import "./exposure/exposureWorkbench.css";
import "./exposurePathPage.css";
import type { EshuApiClient } from "../api/client";
import { Badge } from "../components/atoms";
import { PageLoading } from "../components/PageLoading";
import { StudioHeader } from "../components/studio";
import "../components/studio/studioPrimitives.css";
import type { ServiceRow } from "../console/types";

const ExposureComputeTab = lazy(() =>
  import("./exposure/ExposureComputeTab").then((m) => ({ default: m.ExposureComputeTab })),
);
const ExposureSecurityGroupsTab = lazy(() =>
  import("./exposure/ExposureSecurityGroupsTab").then((m) => ({
    default: m.ExposureSecurityGroupsTab,
  })),
);
const ExposureCloudflareEdgeTab = lazy(() =>
  import("./exposure/ExposureCloudflareEdgeTab").then((m) => ({
    default: m.ExposureCloudflareEdgeTab,
  })),
);

export interface ExposurePathPageProps {
  readonly catalogTruncated?: boolean;
  readonly client?: EshuApiClient;
  readonly services?: readonly ServiceRow[];
}

export function ExposurePathPage(props: ExposurePathPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  return inRouter ? (
    <ExposurePathPageRouted {...props} />
  ) : (
    <ExposurePathPageStandalone {...props} />
  );
}

function ExposurePathPageRouted(props: ExposurePathPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <ExposureWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next, opts) => setSearchParams(next, opts)}
    />
  );
}

function ExposurePathPageStandalone(props: ExposurePathPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams());
  return (
    <ExposureWorkbenchShell
      {...props}
      searchParams={searchParams}
      setSearchParams={(next) => setSearchParams(new URLSearchParams(next))}
    />
  );
}

function ExposureWorkbenchShell({
  catalogTruncated = false,
  client,
  searchParams,
  services = [],
  setSearchParams,
}: ExposurePathPageProps & {
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}): React.JSX.Element {
  const canLoad = client !== undefined;
  const activeTab = parseExposureTab(searchParams.get("tab"));
  const tabRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  function selectTab(nextTab: ExposureTabId): void {
    if (nextTab === activeTab) return;
    setSearchParams(buildExposureTabSearch(searchParams, nextTab), { replace: true });
  }

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, index: number): void {
    const count = EXPOSURE_TABS.length;
    let nextIndex: number | null = null;
    if (event.key === "ArrowRight") nextIndex = (index + 1) % count;
    else if (event.key === "ArrowLeft") nextIndex = (index - 1 + count) % count;
    else if (event.key === "Home") nextIndex = 0;
    else if (event.key === "End") nextIndex = count - 1;
    if (nextIndex === null) return;
    event.preventDefault();
    const target = EXPOSURE_TABS[nextIndex];
    if (!target) return;
    selectTab(target.id);
    tabRefs.current[target.id]?.focus();
  }

  return (
    <div className="page exposure-page">
      <StudioHeader
        badge={
          <Badge tone={canLoad ? "teal" : "warn"}>
            {canLoad ? "live API" : "connect live API"}
          </Badge>
        }
        description="Follow proven service ingress chains, triage internet-exposed compute posture, inspect AWS security group rules, and verify Cloudflare origin-bypass and WAF controls."
        eyebrow="Security · Exposure"
        title="Exposure Path"
      />

      <div aria-label="Exposure workbench views" className="exposure-tabs" role="tablist">
        {EXPOSURE_TABS.map((tab, index) => {
          const isSelected = tab.id === activeTab;
          return (
            <button
              aria-controls={`exposure-panel-${tab.id}`}
              aria-selected={isSelected}
              className={isSelected ? "exposure-tab active" : "exposure-tab"}
              id={`exposure-tab-${tab.id}`}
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
        aria-labelledby={`exposure-tab-${activeTab}`}
        id={`exposure-panel-${activeTab}`}
        role="tabpanel"
      >
        {activeTab === "ingress" ? (
          <ExposureIngressTab
            catalogTruncated={catalogTruncated}
            client={client}
            searchParams={searchParams}
            services={services}
            setSearchParams={setSearchParams}
          />
        ) : activeTab === "compute" ? (
          <Suspense
            fallback={
              <PageLoading
                message="Loading compute exposure posture."
                title="Loading Compute Exposure Posture"
              />
            }
          >
            <ExposureComputeTab
              client={client}
              searchParams={searchParams}
              setSearchParams={setSearchParams}
            />
          </Suspense>
        ) : activeTab === "security-groups" ? (
          <Suspense
            fallback={
              <PageLoading message="Loading AWS security groups." title="Loading Security Groups" />
            }
          >
            <ExposureSecurityGroupsTab
              client={client}
              searchParams={searchParams}
              setSearchParams={setSearchParams}
            />
          </Suspense>
        ) : (
          <Suspense
            fallback={
              <PageLoading
                message="Loading Cloudflare edge posture."
                title="Loading Cloudflare Edge"
              />
            }
          >
            <ExposureCloudflareEdgeTab
              client={client}
              searchParams={searchParams}
              setSearchParams={setSearchParams}
            />
          </Suspense>
        )}
      </div>
    </div>
  );
}
