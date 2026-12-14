// pages/repositories/RepositoryInspector.tsx
// Inspector for the repository selected in the Directory table (#12804).
// Overview (stats + story, the original detail panel) is the default; the
// Context, Coverage, Infrastructure, and Manifests sections each mount only
// while their inspector tab is active, so selecting a repository fires at
// most the Overview reads plus the one-shot freshness chip -- never every
// per-repository read at once.
import { lazy, Suspense, useState } from "react";

import { RepositoryDeployedInfraSection } from "./RepositoryDeployedInfraSection";
import { RepositoryContextSection, RepositoryCoverageSection } from "./RepositoryInsightSections";
import { RepositoryManifestSection } from "./RepositoryManifestSection";
import { ConnectionUnavailable } from "./RepositoryPagerParts";
import type { EshuApiClient } from "../../api/client";
import { loadRepositoryDetail, type RepoListItem } from "../../api/repoCatalog";
import { Panel } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

// RepositoryFreshnessRow (issue #5143) and RepositoryDetailPanel (issue
// #12647) stay in their own chunks, fetched only when a repository is selected.
const RepositoryFreshnessRow = lazy(() => import("./RepositoryFreshnessChip"));
const RepositoryDetailPanel = lazy(() => import("./RepositoryDetailPanel"));

type InspectorTab = "overview" | "context" | "coverage" | "infrastructure" | "manifests";

const INSPECTOR_TABS: readonly { readonly id: InspectorTab; readonly label: string }[] = [
  { id: "overview", label: "Overview" },
  { id: "context", label: "Context" },
  { id: "coverage", label: "Coverage" },
  { id: "infrastructure", label: "Infrastructure" },
  { id: "manifests", label: "Manifests" },
];

export function RepositoryInspector({
  client,
  selectedId,
  selectedRow,
  onOpenService,
}: {
  readonly client?: EshuApiClient;
  readonly selectedId: string | null;
  readonly selectedRow: RepoListItem | null;
  readonly onOpenService?: (name: string) => void;
}): React.JSX.Element {
  const [tab, setTab] = useState<InspectorTab>("overview");
  const overviewEnabled = client !== undefined && selectedId !== null && tab === "overview";
  const detailRes = useAsyncResource(
    async (signal) =>
      client && selectedId !== null ? loadRepositoryDetail(client, selectedId, { signal }) : null,
    [client, selectedId],
    {
      enabled: overviewEnabled,
      fallbackError: "Failed to load repository detail.",
      resetDataOnReload: true,
    },
  );
  // Only a detail read for the current selection renders: a fast row switch
  // never shows the previous repository's stats or story.
  const detail = detailRes.data?.id === selectedId ? detailRes.data : null;
  const subTitle = selectedId
    ? detail && detail.provenance !== "unavailable"
      ? detail.name
      : (selectedRow?.name ?? detail?.name ?? selectedId)
    : "select a repository";

  return (
    <Panel
      title="Repository detail"
      sub={subTitle}
      action={
        selectedId ? (
          <Suspense fallback={null}>
            <RepositoryFreshnessRow client={client} repoId={selectedId} />
          </Suspense>
        ) : undefined
      }
    >
      {!selectedId ? (
        <p className="empty">Select a repository to see its stats and story.</p>
      ) : (
        <>
          <div className="seg repo-inspector-tabs" role="group" aria-label="Repository inspector">
            {INSPECTOR_TABS.map((entry) => (
              <button
                key={entry.id}
                type="button"
                className={tab === entry.id ? "active" : ""}
                aria-pressed={tab === entry.id}
                onClick={() => setTab(entry.id)}
              >
                {entry.label}
              </button>
            ))}
          </div>
          {tab === "overview" ? (
            !client ? (
              <ConnectionUnavailable />
            ) : detail === null ? (
              <DetailSpinner />
            ) : detail.provenance === "unavailable" ? (
              <p className="empty">Repository detail unavailable from this source.</p>
            ) : (
              <Suspense fallback={<DetailSpinner />}>
                <RepositoryDetailPanel detail={detail} onOpenService={onOpenService} />
              </Suspense>
            )
          ) : tab === "context" ? (
            <RepositoryContextSection client={client} key={selectedId} repositoryId={selectedId} />
          ) : tab === "coverage" ? (
            <RepositoryCoverageSection client={client} key={selectedId} repositoryId={selectedId} />
          ) : tab === "infrastructure" ? (
            <RepositoryDeployedInfraSection
              client={client}
              key={selectedId}
              repositoryId={selectedId}
            />
          ) : (
            <RepositoryManifestSection client={client} key={selectedId} repositoryId={selectedId} />
          )}
        </>
      )}
    </Panel>
  );
}

function DetailSpinner(): React.JSX.Element {
  return (
    <div className="conn-state compact">
      <div className="conn-spinner" aria-hidden />
      <p>Loading detail…</p>
    </div>
  );
}
