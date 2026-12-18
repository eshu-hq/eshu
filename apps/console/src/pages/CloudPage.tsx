// pages/CloudPage.tsx
// Cloud workbench shell (#1643, #12705): three tabs over one route, synced to
// the URL so every view and filter set is linkable. Resources (default) shows
// fleet totals, facets, the enriched resource table and inspector; Canonical
// Inventory (?tab=inventory, GET /api/v0/cloud/inventory) is the reducer-owned
// readback; Topology (?tab=topology) is the layered account graph. The tab and
// applied filters are derived from the URL, never mirrored into state, and each
// panel is lazy-loaded so its code stays out of the eager main bundle.
import { lazy, Suspense, useRef } from "react";
import { useSearchParams } from "react-router";

import {
  CLOUD_TABS,
  activeCloudTab,
  cloudFilterKey,
  cloudSearchParams,
  filtersFromParams,
  toggleCloudFilter,
} from "./cloud/cloudFilters";
import type { CloudFilterField, CloudFilters, CloudTab } from "./cloud/cloudFilters";
import { CloudFilterToolbar } from "./cloud/CloudFilterToolbar";
import { CloudLoading } from "./cloud/CloudPagerBar";
import type { EshuApiClient } from "../api/client";
import type { RepoListItem } from "../api/repoCatalog";
import { StudioHeader } from "../components/studio";
import "../components/studio/studioPrimitives.css";
import "./cloud/cloud.css";

const CloudResourcesPanel = lazy(() => import("./cloud/CloudResourcesPanel"));
const CloudInventoryPanel = lazy(() => import("./CloudInventoryPanel"));
const CloudTopologyPanel = lazy(() => import("./cloud/CloudTopologyPanel"));

export function CloudPage({
  client,
  repositories = [],
  sourceLabel = "live",
}: {
  readonly client?: EshuApiClient;
  readonly repositories?: readonly RepoListItem[];
  readonly sourceLabel?: string;
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = activeCloudTab(searchParams);
  const filters = filtersFromParams(searchParams);
  const filterKey = cloudFilterKey(filters);
  const tabRefs = useRef<Partial<Record<CloudTab, HTMLButtonElement | null>>>({});

  const applyFilters = (next: CloudFilters): void => {
    setSearchParams(cloudSearchParams(tab, next));
  };
  const toggleFilter = (field: Exclude<CloudFilterField, "managementOrigin">, value: string) => {
    applyFilters(toggleCloudFilter(filters, field, value));
  };
  const selectTab = (next: CloudTab, focus = false): void => {
    if (next !== tab) setSearchParams(cloudSearchParams(next, filters));
    if (focus) tabRefs.current[next]?.focus();
  };
  const onTabKey = (event: React.KeyboardEvent<HTMLButtonElement>): void => {
    const index = CLOUD_TABS.findIndex((entry) => entry.id === tab);
    const last = CLOUD_TABS.length - 1;
    const target =
      event.key === "ArrowRight"
        ? CLOUD_TABS[index === last ? 0 : index + 1]
        : event.key === "ArrowLeft"
          ? CLOUD_TABS[index === 0 ? last : index - 1]
          : event.key === "Home"
            ? CLOUD_TABS[0]
            : event.key === "End"
              ? CLOUD_TABS[last]
              : undefined;
    if (target === undefined) return;
    event.preventDefault();
    selectTab(target.id, true);
  };

  return (
    <div className="page cloud-page">
      <StudioHeader
        eyebrow="Infrastructure · Cloud Fleet"
        title="Cloud"
        description="Explore cloud resources, fleet totals and facets for any scope, IaC management ownership, canonical inventory readback, and layered account topology."
      />
      <CloudFilterToolbar
        key={filterKey}
        applied={filters}
        repositories={repositories}
        onApply={applyFilters}
      />
      <div className="seg cloud-tabs" role="tablist" aria-label="Cloud views">
        {CLOUD_TABS.map((entry) => (
          <button
            key={entry.id}
            ref={(node) => {
              tabRefs.current[entry.id] = node;
            }}
            type="button"
            id={`cloud-tab-${entry.id}`}
            role="tab"
            aria-selected={tab === entry.id}
            aria-controls={tab === entry.id ? `cloud-panel-${entry.id}` : undefined}
            className={tab === entry.id ? "active" : ""}
            tabIndex={tab === entry.id ? 0 : -1}
            onClick={() => selectTab(entry.id)}
            onKeyDown={onTabKey}
          >
            {entry.label}
          </button>
        ))}
      </div>
      <div id={`cloud-panel-${tab}`} role="tabpanel" aria-labelledby={`cloud-tab-${tab}`}>
        <Suspense fallback={<CloudLoading label="Loading view…" />}>
          {tab === "resources" ? (
            <CloudResourcesPanel
              client={client}
              filters={filters}
              filterKey={filterKey}
              sourceLabel={sourceLabel}
              onToggleFilter={toggleFilter}
            />
          ) : tab === "inventory" ? (
            <CloudInventoryPanel
              client={client}
              provider={filters.provider}
              accountId={filters.accountId}
              managementOrigin={filters.managementOrigin}
            />
          ) : (
            <CloudTopologyPanel client={client} filters={filters} filterKey={filterKey} />
          )}
        </Suspense>
      </div>
    </div>
  );
}
