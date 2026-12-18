// pages/ImagesPage.tsx
// Zero-useEffect 3-tab Container Images & Identities Workbench (#12771):
//   - Tab 1 (OCI Inventory): GET /api/v0/images (authoritative graph inventory,
//     preserving route-catalog selectors and honest no-workload-edges contract)
//   - Tab 2 (Reducer Identities): lazy-loaded /identities/count, /inventory,
//     and keyset-paged /identities with source-bridge diagnostics
//   - Tab 3 (Tag History): lazy-loaded GET /api/v0/images/tag-history with
//     sealed string next_cursor continuation.

import { lazy, Suspense, useMemo, useState, type KeyboardEvent } from "react";
import { useSearchParams } from "react-router";

import { ImagesInventoryTab } from "./images/ImagesInventoryTab";
import {
  buildImagesSearchParams,
  clampImagesLimit,
  IMAGES_WORKBENCH_TABS,
  queryStateFromSearch,
  type ImagesWorkbenchTab,
} from "./images/imagesTabState";
import type { EshuApiClient } from "../api/client";
import {
  loadImagesPage,
  type ImageSectionPage,
  type ImagesListPageData,
} from "../api/imageWorkbench";
import { StudioBentoStrip } from "../components/studio/StudioBentoStrip";
import { StudioHeader } from "../components/studio/StudioHeader";
import { useAsyncResource } from "../hooks/useAsyncResource";
import "./liveInventory.css";
import "./imagesPage.css";

const ImagesIdentitiesTab = lazy(() => import("./images/ImagesIdentitiesTab"));
const ImagesTagHistoryTab = lazy(() => import("./images/ImagesTagHistoryTab"));

function distinctCount(values: readonly string[]): number {
  return new Set(values.filter((value) => value !== "")).size;
}

export function ImagesPage({
  client,
  sourceLabel = "live",
}: {
  readonly client?: EshuApiClient;
  readonly sourceLabel?: string;
}): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  const query = useMemo(() => queryStateFromSearch(searchParams), [searchParams]);

  const limit = clampImagesLimit(query.limit, 50, 200);
  const invScopeKey = `${query.repositoryId}|${query.tag}|${query.digest}|${limit}`;
  const [paging, setPaging] = useState({ scope: invScopeKey, offset: 0 });
  if (paging.scope !== invScopeKey) setPaging({ scope: invScopeKey, offset: 0 });
  const offset = paging.scope === invScopeKey ? paging.offset : 0;
  const [reloadNonce, setReloadNonce] = useState(0);

  const canLoad = client !== undefined;
  const inventoryResource = useAsyncResource<ImageSectionPage<ImagesListPageData>>(
    (signal) =>
      loadImagesPage(
        client!,
        {
          limit,
          offset,
          digest: query.digest || undefined,
          repositoryId: query.repositoryId || undefined,
          tag: query.tag || undefined,
        },
        { signal },
      ),
    [client, invScopeKey, offset, reloadNonce],
    {
      enabled: canLoad && query.tab === "inventory",
      initialLoading: canLoad && query.tab === "inventory",
      resetDataOnReload: true,
      fallbackError: "failed to load container image inventory",
    },
  );

  const imageRows = inventoryResource.data?.data.images ?? null;
  const kpiUnavailable =
    !canLoad ||
    (inventoryResource.loading && imageRows === null) ||
    inventoryResource.error !== null;
  const displayRows = imageRows ?? [];
  const registryCount = distinctCount(displayRows.map((img) => img.registry));
  const repositoryCount = distinctCount(displayRows.map((img) => img.repository));
  const taggedCount = displayRows.filter((img) => img.tag !== "").length;

  function patchQuery(patch: Readonly<Record<string, string | null>>): void {
    setSearchParams(buildImagesSearchParams(searchParams, patch));
  }

  function selectTab(nextTab: ImagesWorkbenchTab): void {
    if (nextTab !== query.tab) patchQuery({ tab: nextTab });
  }

  function pivotTab(
    nextTab: ImagesWorkbenchTab,
    patch: Readonly<Record<string, string | null>>,
  ): void {
    setSearchParams(buildImagesSearchParams(searchParams, { ...patch, tab: nextTab }));
  }

  function onTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, idx: number): void {
    const count = IMAGES_WORKBENCH_TABS.length;
    let nextIdx = -1;
    if (event.key === "ArrowRight") nextIdx = (idx + 1) % count;
    else if (event.key === "ArrowLeft") nextIdx = (idx - 1 + count) % count;
    else if (event.key === "Home") nextIdx = 0;
    else if (event.key === "End") nextIdx = count - 1;
    if (nextIdx >= 0) {
      event.preventDefault();
      const target = IMAGES_WORKBENCH_TABS[nextIdx];
      if (!target) return;
      selectTab(target.id);
      document.getElementById(`images-tab-${target.id}`)?.focus();
    }
  }

  return (
    <div className="page images-page" style={{ maxWidth: "none" }}>
      <StudioHeader
        eyebrow="Supply Chain · Container Images"
        title="Container Images"
        description="Inspect OCI registry image inventory, reducer-resolved identities, and tag mutation history across container registries."
      />

      <div className="mt">
        <div
          aria-label="Container image workbench views"
          className="seg images-tabs"
          role="tablist"
        >
          {IMAGES_WORKBENCH_TABS.map((item, idx) => {
            const active = query.tab === item.id;
            return (
              <button
                aria-controls={`images-panel-${item.id}`}
                aria-selected={active}
                className={active ? "active" : undefined}
                id={`images-tab-${item.id}`}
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
          aria-labelledby={`images-tab-${query.tab}`}
          id={`images-panel-${query.tab}`}
          role="tabpanel"
        >
          {query.tab === "inventory" ? (
            <>
              <StudioBentoStrip
                ariaLabel="Container image inventory posture"
                tiles={[
                  {
                    id: "loaded",
                    kicker: "Images loaded",
                    sub: "bounded page from OCI inventory",
                    tone: "teal",
                    value: kpiUnavailable || imageRows === null ? "—" : displayRows.length,
                  },
                  {
                    id: "registries",
                    kicker: "Registries",
                    sub: "distinct in this page",
                    tone: "teal",
                    value: kpiUnavailable || imageRows === null ? "—" : registryCount,
                  },
                  {
                    id: "repositories",
                    kicker: "Repositories",
                    sub: "image repositories",
                    tone: "violet",
                    value: kpiUnavailable || imageRows === null ? "—" : repositoryCount,
                  },
                  {
                    id: "tagged",
                    kicker: "Tagged",
                    sub: "rows with tags",
                    tone: "ember",
                    value: kpiUnavailable || imageRows === null ? "—" : taggedCount,
                  },
                ]}
              />
              <div className="mt">
                <ImagesInventoryTab
                  canLoad={canLoad}
                  error={inventoryResource.error}
                  limit={limit}
                  loading={inventoryResource.loading}
                  offset={offset}
                  onNext={(nextOffset) => setPaging({ scope: invScopeKey, offset: nextOffset })}
                  onPatchQuery={patchQuery}
                  onPivot={pivotTab}
                  onPrev={() =>
                    setPaging({ scope: invScopeKey, offset: Math.max(0, offset - limit) })
                  }
                  onRetry={() => setReloadNonce((n) => n + 1)}
                  page={inventoryResource.data}
                  query={query}
                  sourceLabel={sourceLabel}
                />
              </div>
            </>
          ) : (
            <Suspense
              fallback={
                <div className="conn-state compact" role="status">
                  <div aria-hidden className="conn-spinner" />
                  <p>Loading container images view…</p>
                </div>
              }
            >
              {query.tab === "identities" ? (
                <ImagesIdentitiesTab
                  client={client}
                  onPatchQuery={patchQuery}
                  onPivot={pivotTab}
                  query={query}
                />
              ) : (
                <ImagesTagHistoryTab
                  client={client}
                  onPatchQuery={patchQuery}
                  onPivot={pivotTab}
                  query={query}
                  sourceLabel={sourceLabel}
                />
              )}
            </Suspense>
          )}
        </div>
      </div>
    </div>
  );
}
