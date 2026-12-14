// pages/repositories/RepositoryInsightSections.tsx
// Single-read inspector sections for the selected repository (#12804):
//   - Context:  GET /api/v0/repositories/{id}/context?evidence_detail=handles
//               (identity-row projection keeps the payload bounded)
//   - Coverage: GET /api/v0/repositories/{id}/coverage
// Each mounts only while its inspector tab is active, aborts on unmount or
// repository switch, and clears to an error bar with Retry on failure.
import { useState } from "react";

import { ConnectionUnavailable, LoadingState, RetryErrorBar } from "./RepositoryPagerParts";
import type { EshuApiClient } from "../../api/client";
import {
  loadRepositoryContextSummary,
  loadRepositoryCoverage,
} from "../../api/repositoryWorkbench";
import { Badge } from "../../components/atoms";
import { useAsyncResource } from "../../hooks/useAsyncResource";

interface SectionProps {
  readonly client?: EshuApiClient;
  readonly repositoryId: string;
}

function countText(value: number | null): string {
  return value === null ? "—" : String(value);
}

export function RepositoryContextSection({
  client,
  repositoryId,
}: SectionProps): React.JSX.Element {
  const [retry, setRetry] = useState(0);
  const enabled = client !== undefined && repositoryId !== "";
  const res = useAsyncResource(
    async (signal) =>
      client ? loadRepositoryContextSummary(client, repositoryId, { signal }) : null,
    [client, repositoryId, retry],
    {
      enabled,
      fallbackError: "Failed to load repository context.",
      initialLoading: enabled,
      resetDataOnReload: true,
    },
  );
  const data = res.data?.data ?? null;
  if (!client) return <ConnectionUnavailable />;
  if (res.error !== null) {
    return <RetryErrorBar message={res.error} onRetry={() => setRetry((n) => n + 1)} />;
  }
  if (data === null) return <LoadingState message="Loading repository context…" />;
  return (
    <div data-testid="repository-context-section">
      <dl className="repo-kv">
        <dt>Files</dt>
        <dd className="mono">{countText(data.fileCount)}</dd>
        <dt>Workloads</dt>
        <dd className="mono">{countText(data.workloadCount)}</dd>
        <dt>Platforms</dt>
        <dd className="mono">{countText(data.platformCount)}</dd>
        <dt>Dependencies</dt>
        <dd className="mono">{countText(data.dependencyCount)}</dd>
        <dt>Relationships</dt>
        <dd className="mono">{data.relationshipCount}</dd>
        <dt>Consumers</dt>
        <dd className="mono">{data.consumerCount}</dd>
      </dl>
      {data.languageBreakdown.length > 0 ? (
        <div className="repo-chip-row">
          {data.languageBreakdown.slice(0, 12).map((row) => (
            <Badge key={row.language} tone="violet">
              {row.language} {row.count}
            </Badge>
          ))}
        </div>
      ) : null}
      {data.partialReasons.length > 0 ? (
        <p className="t-mut repo-subcell">Partial: {data.partialReasons.join(", ")}</p>
      ) : null}
    </div>
  );
}

export function RepositoryCoverageSection({
  client,
  repositoryId,
}: SectionProps): React.JSX.Element {
  const [retry, setRetry] = useState(0);
  const enabled = client !== undefined && repositoryId !== "";
  const res = useAsyncResource(
    async (signal) => (client ? loadRepositoryCoverage(client, repositoryId, { signal }) : null),
    [client, repositoryId, retry],
    {
      enabled,
      fallbackError: "Failed to load repository coverage.",
      initialLoading: enabled,
      resetDataOnReload: true,
    },
  );
  const data = res.data?.data ?? null;
  if (!client) return <ConnectionUnavailable />;
  if (res.error !== null) {
    return <RetryErrorBar message={res.error} onRetry={() => setRetry((n) => n + 1)} />;
  }
  if (data === null) return <LoadingState message="Loading coverage…" />;
  return (
    <div data-testid="repository-coverage-section">
      <dl className="repo-kv">
        <dt>Completeness</dt>
        <dd>
          <Badge tone={data.completenessState === "complete" ? "teal" : "warn"}>
            {data.completenessState}
          </Badge>
        </dd>
        <dt>Indexed files</dt>
        <dd className="mono">{data.fileCount}</dd>
        <dt>Indexed entities</dt>
        <dd className="mono">{data.entityCount}</dd>
        <dt>Gaps (graph / content)</dt>
        <dd className="mono">
          {data.graphGapCount} / {data.contentGapCount}
        </dd>
        <dt>Last indexed</dt>
        <dd className="mono">{data.contentLastIndexedAt || "—"}</dd>
      </dl>
      {data.languages.length > 0 ? (
        <div className="repo-chip-row">
          {data.languages.map((row) => (
            <Badge key={row.language} tone="neutral">
              {row.language} {row.fileCount}
            </Badge>
          ))}
          {data.languagesTruncated ? (
            <span className="t-mut repo-subcell">more not shown</span>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
