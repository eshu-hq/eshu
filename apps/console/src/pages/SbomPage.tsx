// pages/SbomPage.tsx
// Zero-useEffect 3-tab SBOM & Attestations Workbench (#12782) wired to all 4
// Go supply-chain SBOM endpoints:
//   - GET /api/v0/supply-chain/sbom-attestations/attachments/count
//   - GET /api/v0/supply-chain/sbom-attestations/attachments/inventory
//   - GET /api/v0/supply-chain/sbom-attestations/attachments
//   - GET /api/v0/supply-chain/sbom-components

import { lazy, Suspense, useMemo, useState, type KeyboardEvent } from "react";
import { useInRouterContext, useSearchParams } from "react-router";

import { SbomSubjectsTab } from "./sbom/SbomSubjectsTab";
import {
  buildSbomSearchParams,
  clampSbomLimit,
  queryStateFromSearch,
  SBOM_WORKBENCH_TABS,
  type SbomWorkbenchTab,
} from "./sbom/sbomTabState";
import type { EshuApiClient } from "../api/client";
import {
  loadSbomAttachmentCount,
  loadSbomAttachmentInventory,
  type SbomAttachmentCountData,
  type SbomAttachmentInventoryData,
  type SbomSectionPage,
} from "../api/sbomWorkbench";
import { StudioBentoStrip } from "../components/studio/StudioBentoStrip";
import {
  buildRepoPickerOptions,
  buildServicePickerOptions,
  type RepoPickerSource,
  type ServicePickerSource,
} from "../components/studio/studioEntityOptions";
import { StudioHeader } from "../components/studio/StudioHeader";
import { fmt } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import "./liveInventory.css";
import "./sbomPage.css";

const SbomAttachmentsTab = lazy(() => import("./sbom/SbomAttachmentsTab"));
const SbomComponentsTab = lazy(() => import("./sbom/SbomComponentsTab"));

export interface SbomPageProps {
  readonly client?: EshuApiClient;
  readonly repositories?: readonly RepoPickerSource[];
  readonly services?: readonly ServicePickerSource[];
  readonly sourceLabel?: string;
}

export function SbomPage(props: SbomPageProps): React.JSX.Element {
  const inRouter = useInRouterContext();
  if (inRouter) return <SbomPageRouterBound {...props} />;
  return <SbomPageStandalone {...props} />;
}

function SbomPageRouterBound(props: SbomPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useSearchParams();
  return (
    <SbomPageContent
      {...props}
      inRouter
      searchParams={searchParams}
      setSearchParams={setSearchParams}
    />
  );
}

function SbomPageStandalone(props: SbomPageProps): React.JSX.Element {
  const [searchParams, setSearchParams] = useState<URLSearchParams>(() => new URLSearchParams());
  return (
    <SbomPageContent
      {...props}
      inRouter={false}
      searchParams={searchParams}
      setSearchParams={setSearchParams}
    />
  );
}

interface SbomPageContentProps extends SbomPageProps {
  readonly inRouter: boolean;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (next: URLSearchParams) => void;
}

function SbomPageContent({
  client,
  inRouter,
  repositories = [],
  searchParams,
  services = [],
  setSearchParams,
  sourceLabel = "live",
}: SbomPageContentProps): React.JSX.Element {
  const query = useMemo(() => queryStateFromSearch(searchParams), [searchParams]);
  const repoOptions = useMemo(() => buildRepoPickerOptions(repositories), [repositories]);
  const serviceOptions = useMemo(() => buildServicePickerOptions(services), [services]);
  const limit = clampSbomLimit(query.limit, 50, 500);

  const scopeKey = [
    query.attachmentStatus,
    query.artifactKind,
    query.repositoryId,
    query.serviceId,
    query.workloadId,
  ].join("|");
  const invKey = `${scopeKey}|${query.groupBy}|${limit}`;

  const [paging, setPaging] = useState({ scope: invKey, offset: 0 });
  if (paging.scope !== invKey) setPaging({ scope: invKey, offset: 0 });
  const offset = paging.scope === invKey ? paging.offset : 0;
  const [reloadNonce, setReloadNonce] = useState(0);

  const canLoad = client !== undefined;

  const countResource = useAsyncResource<SbomSectionPage<SbomAttachmentCountData>>(
    (signal) =>
      loadSbomAttachmentCount(
        client!,
        {
          attachmentStatus: query.attachmentStatus || undefined,
          artifactKind: query.artifactKind || undefined,
          repositoryId: query.repositoryId || undefined,
          serviceId: query.serviceId || undefined,
          workloadId: query.workloadId || undefined,
        },
        { signal },
      ),
    [client, scopeKey, reloadNonce],
    {
      enabled: canLoad,
      initialLoading: canLoad,
      resetDataOnReload: false,
      fallbackError: "SBOM attachment count unavailable",
    },
  );

  const inventoryResource = useAsyncResource<SbomSectionPage<SbomAttachmentInventoryData>>(
    (signal) =>
      loadSbomAttachmentInventory(
        client!,
        {
          groupBy: query.groupBy,
          limit,
          offset,
          attachmentStatus: query.attachmentStatus || undefined,
          artifactKind: query.artifactKind || undefined,
          repositoryId: query.repositoryId || undefined,
          serviceId: query.serviceId || undefined,
          workloadId: query.workloadId || undefined,
        },
        { signal },
      ),
    [client, invKey, offset, reloadNonce],
    {
      enabled: canLoad && query.tab === "subjects",
      initialLoading: canLoad && query.tab === "subjects",
      resetDataOnReload: true,
      fallbackError: "SBOM attachment inventory unavailable",
    },
  );

  const summary = countResource.data?.data ?? null;
  const summaryUnavailable = !canLoad || countResource.error !== null || summary === null;
  const total = summary?.totalAttachments ?? 0;
  const verified = summary?.byAttachmentStatus.attached_verified ?? 0;
  const sbomCount = summary?.byArtifactKind.sbom ?? 0;
  const attestCount = summary?.byArtifactKind.attestation ?? 0;

  function patchQuery(patch: Readonly<Record<string, string | null>>): void {
    setSearchParams(buildSbomSearchParams(searchParams, patch));
  }

  function selectTab(nextTab: SbomWorkbenchTab): void {
    if (nextTab !== query.tab) patchQuery({ tab: nextTab });
  }

  function pivotTab(
    nextTab: SbomWorkbenchTab,
    patch: Readonly<Record<string, string | null>>,
  ): void {
    setSearchParams(buildSbomSearchParams(searchParams, { ...patch, tab: nextTab }));
  }

  function onTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, idx: number): void {
    const count = SBOM_WORKBENCH_TABS.length;
    let nextIdx = -1;
    if (event.key === "ArrowRight") nextIdx = (idx + 1) % count;
    else if (event.key === "ArrowLeft") nextIdx = (idx - 1 + count) % count;
    else if (event.key === "Home") nextIdx = 0;
    else if (event.key === "End") nextIdx = count - 1;
    if (nextIdx >= 0) {
      event.preventDefault();
      const target = SBOM_WORKBENCH_TABS[nextIdx];
      if (!target) return;
      selectTab(target.id);
      document.getElementById(`sbom-tab-${target.id}`)?.focus();
    }
  }

  return (
    <div className="page sbom-page" style={{ maxWidth: "none" }}>
      <StudioHeader
        eyebrow="Supply Chain · SBOM & Attestations"
        title="SBOM & Attestations"
        description="Track container SBOMs, in-toto attestations, and indexed package components across your repositories, workloads, and services."
      />

      <StudioBentoStrip
        ariaLabel="SBOM attestation posture"
        tiles={[
          {
            id: "attachments",
            kicker: "Attachments",
            sub: summaryUnavailable ? "API not available" : "subject attachments",
            tone: "teal",
            value: summaryUnavailable ? "—" : fmt(total),
          },
          {
            id: "verified",
            kicker: "Verified",
            sub: "policy-verified attachments",
            tone: "teal",
            value: summaryUnavailable ? "—" : `${fmt(verified)}/${fmt(total || 0)}`,
          },
          {
            id: "sbom",
            kicker: "SBOM docs",
            sub: "CycloneDX & SPDX",
            tone: "violet",
            value: summaryUnavailable ? "—" : fmt(sbomCount),
          },
          {
            id: "attestations",
            kicker: "Attestations",
            sub: "in-toto attestations",
            tone: "ember",
            value: summaryUnavailable ? "—" : fmt(attestCount),
          },
        ]}
      />

      <div className="mt">
        <div aria-label="SBOM workbench views" className="seg sbom-tabs" role="tablist">
          {SBOM_WORKBENCH_TABS.map((item, idx) => {
            const active = query.tab === item.id;
            return (
              <button
                aria-controls={`sbom-panel-${item.id}`}
                aria-selected={active}
                className={active ? "active" : undefined}
                id={`sbom-tab-${item.id}`}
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
          aria-labelledby={`sbom-tab-${query.tab}`}
          id={`sbom-panel-${query.tab}`}
          role="tabpanel"
        >
          {query.tab === "subjects" ? (
            <SbomSubjectsTab
              canLoad={canLoad}
              client={client}
              inRouter={inRouter}
              inventoryError={inventoryResource.error}
              inventoryLoading={inventoryResource.loading}
              inventoryPage={inventoryResource.data}
              offset={offset}
              onNextOffset={(nextOffset) => setPaging({ scope: invKey, offset: nextOffset })}
              onPatchQuery={patchQuery}
              onPivot={pivotTab}
              onPrevOffset={() => setPaging({ scope: invKey, offset: Math.max(0, offset - limit) })}
              onRetryInventory={() => setReloadNonce((n) => n + 1)}
              query={query}
              repoOptions={repoOptions}
              serviceOptions={serviceOptions}
              sourceLabel={sourceLabel}
            />
          ) : (
            <Suspense
              fallback={
                <div className="conn-state compact" role="status">
                  <div aria-hidden className="conn-spinner" />
                  <p>Loading SBOM view…</p>
                </div>
              }
            >
              {query.tab === "attachments" ? (
                <SbomAttachmentsTab
                  client={client}
                  inRouter={inRouter}
                  onPatchQuery={patchQuery}
                  onPivot={pivotTab}
                  query={query}
                  repoOptions={repoOptions}
                  serviceOptions={serviceOptions}
                />
              ) : (
                <SbomComponentsTab
                  client={client}
                  inRouter={inRouter}
                  onPatchQuery={patchQuery}
                  onPivot={pivotTab}
                  query={query}
                  repoOptions={repoOptions}
                />
              )}
            </Suspense>
          )}
        </div>
      </div>
    </div>
  );
}
