// pages/VulnDetailPage.tsx
// 3-tab Vulnerability Detail Workbench shell (#12759):
//   - Tab 1 (Overview & impact): advisory KPIs, alerts, identity/packages rail,
//     keyset-paged impact findings with inspector, and evidence packet.
//   - Tab 2 (6-stage correlation): lazy-loaded end-to-end CVE correlation.
//   - Tab 3 (Source & CPE evidence): lazy-loaded source/CPE/KEV/EPSS evidence.

import { lazy, Suspense, useMemo, useState } from "react";
import { useParams, useSearchParams } from "react-router";

import { VulnDetailHeader, VulnTabList, VulnUnavailableState } from "./vuln/VulnDetailChrome";
import { vulnSearchWithTab, vulnTabFromSearch, type VulnDetailTab } from "./vuln/vulnTabState";
import type { EshuApiClient } from "../api/client";
import { detailFromModelRow, loadVulnerabilityDetail, type VulnDetail } from "../api/vulnerability";
import type { ConsoleModel } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import "./vuln/vulnDetailPage.css";

const VulnOverviewTab = lazy(() => import("./vuln/VulnOverviewTab"));
const VulnCorrelationTab = lazy(() => import("./vuln/VulnCorrelationTab"));
const VulnEvidenceTab = lazy(() => import("./vuln/VulnEvidenceTab"));

export function VulnDetailPage({
  model,
  client,
}: {
  readonly model: ConsoleModel;
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const { id = "" } = useParams<{ id: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const [detailRetryNonce, setDetailRetryNonce] = useState(0);

  const tab = vulnTabFromSearch(searchParams);
  const detailResource = useAsyncResource<VulnDetail>(
    (signal) => loadVulnerabilityDetail(client!, id, { signal }),
    [client, id, detailRetryNonce],
    {
      enabled: client !== undefined,
      initialLoading: client !== undefined,
      resetDataOnReload: true,
      fallbackError: "failed to load advisory detail",
    },
  );

  const detail = detailResource.data?.id === id ? detailResource.data : null;
  const loading =
    client !== undefined &&
    (detailResource.loading || (detail === null && detailResource.error === null));

  const fallback = useMemo(
    () =>
      detail?.provenance === "unavailable" || detail?.provenance === "empty"
        ? detailFromModelRow(id, model.vulnerabilities)
        : null,
    [detail, id, model.vulnerabilities],
  );
  const effective = useMemo(
    () => (detail?.provenance === "live" ? detail : (fallback ?? detail)),
    [detail, fallback],
  );
  const detailError = detail?.errorDetail ?? detailResource.error;

  const selectTab = (next: VulnDetailTab): void => {
    if (next !== tab) setSearchParams(vulnSearchWithTab(searchParams, next));
  };

  const retryDetail = (): void => setDetailRetryNonce((n) => n + 1);

  return (
    <div className="page vuln-page">
      <VulnDetailHeader id={id} effective={effective} />

      {loading ? (
        <div className="conn-state" role="status">
          <div className="conn-spinner" aria-hidden />
          <p>Loading advisory…</p>
        </div>
      ) : !effective ||
        effective.provenance === "unavailable" ||
        effective.provenance === "empty" ? (
        <VulnUnavailableState
          detailError={detailError}
          canRetry={client !== undefined}
          onRetry={retryDetail}
        />
      ) : (
        <>
          <VulnTabList tab={tab} onSelect={selectTab} />
          <div aria-labelledby={`vuln-tab-${tab}`} id={`vuln-panel-${tab}`} role="tabpanel">
            <Suspense
              fallback={
                <div className="conn-state compact" role="status">
                  <div className="conn-spinner" aria-hidden />
                  <p>Loading advisory view…</p>
                </div>
              }
            >
              {tab === "overview" ? (
                <VulnOverviewTab
                  id={id}
                  effective={effective}
                  detailError={detailError}
                  onRetryDetail={retryDetail}
                  client={client}
                  vulnerabilities={model.vulnerabilities}
                />
              ) : tab === "correlation" ? (
                <VulnCorrelationTab id={id} effective={effective} client={client} />
              ) : (
                <VulnEvidenceTab effective={effective} />
              )}
            </Suspense>
          </div>
        </>
      )}
    </div>
  );
}
