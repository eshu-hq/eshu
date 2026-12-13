// pages/images/ImagesIdentitiesSummaryPanel.tsx
// Reducer identity aggregate summary (GET .../identities/count) and grouped
// inventory buckets (GET .../identities/inventory) with group_by switcher and
// offset pagination.

import { useState } from "react";

import { ImagesTruthBar } from "./ImagesShared";
import {
  formatImageLabel,
  IDENTITY_GROUP_BY_OPTIONS,
  identityBadgeTone,
  type ImagesQueryState,
} from "./imagesTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadImageIdentityCount,
  loadImageIdentityInventoryPage,
  type ImageIdentityAggregateQuery,
  type ImageIdentityCountData,
  type ImageIdentityInventoryData,
  type ImageSectionPage,
} from "../../api/imageWorkbench";
import { Badge, Panel } from "../../components/atoms";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export function ImagesIdentitiesSummaryPanel({
  client,
  filterKey,
  onPatchQuery,
  query,
  scopeFilter,
}: {
  readonly client?: EshuApiClient;
  readonly filterKey: string;
  readonly onPatchQuery: (patch: Readonly<Record<string, string | null>>) => void;
  readonly query: ImagesQueryState;
  readonly scopeFilter: ImageIdentityAggregateQuery;
}): React.JSX.Element {
  const canLoad = client !== undefined;
  const invScopeKey = `${filterKey}|${query.groupBy}`;
  const [invPaging, setInvPaging] = useState({ scope: invScopeKey, offset: 0 });
  if (invPaging.scope !== invScopeKey) setInvPaging({ scope: invScopeKey, offset: 0 });
  const invOffset = invPaging.scope === invScopeKey ? invPaging.offset : 0;
  const [countReload, setCountReload] = useState(0);
  const [invReload, setInvReload] = useState(0);

  const countResource = useAsyncResource<ImageSectionPage<ImageIdentityCountData>>(
    (signal) => loadImageIdentityCount(client!, scopeFilter, { signal }),
    [client, filterKey, countReload],
    {
      enabled: canLoad,
      initialLoading: false,
      resetDataOnReload: true,
      fallbackError: "failed to load container image identity counts",
    },
  );

  const inventoryResource = useAsyncResource<ImageSectionPage<ImageIdentityInventoryData>>(
    (signal) =>
      loadImageIdentityInventoryPage(
        client!,
        { ...scopeFilter, groupBy: query.groupBy, limit: 12, offset: invOffset },
        { signal },
      ),
    [client, invScopeKey, invOffset, invReload],
    {
      enabled: canLoad,
      initialLoading: false,
      resetDataOnReload: true,
      fallbackError: "failed to load container image identity inventory",
    },
  );

  const countData = countResource.data?.data ?? null;
  const invData = inventoryResource.data?.data ?? null;

  function applyBucketPivot(dimension: string, value: string): void {
    if (dimension === "outcome") onPatchQuery({ outcome: value });
    else if (dimension === "repository_id") onPatchQuery({ repository_id: value });
  }

  return (
    <Panel
      action={
        <div className="images-group-bar">
          <label className="images-inline-label">
            <span>Group by</span>
            <select
              aria-label="Group identities by"
              className="popover-input"
              onChange={(e) => onPatchQuery({ group_by: e.target.value })}
              value={query.groupBy}
            >
              {IDENTITY_GROUP_BY_OPTIONS.map((opt) => (
                <option key={opt.id} value={opt.id}>
                  {opt.label}
                </option>
              ))}
            </select>
          </label>
        </div>
      }
      sub="Reducer-owned identity aggregates — click any outcome or repository bucket to list matching facts"
      title="Identity summary & grouped inventory"
    >
      <div className="images-tab-body">
        <ImagesTruthBar
          truth={countResource.data?.truth ?? inventoryResource.data?.truth ?? null}
        />
        {countResource.error ? (
          <div className="images-error-bar" role="alert">
            <span className="src-err">{countResource.error}</span>
            <button
              className="btn-ghost"
              disabled={countResource.loading}
              onClick={() => setCountReload((n) => n + 1)}
              type="button"
            >
              Retry
            </button>
          </div>
        ) : null}

        {countData ? (
          <div className="images-summary-grid">
            <div className="images-summary-card">
              <strong>Total identities</strong>
              <div className="images-summary-total">{fmt(countData.totalIdentities)}</div>
            </div>
            <div className="images-summary-card">
              <strong>By outcome</strong>
              {Object.entries(countData.byOutcome).length === 0 ? (
                <span className="t-mut">No outcome counts.</span>
              ) : (
                Object.entries(countData.byOutcome).map(([bucket, count]) =>
                  bucket === "exact_digest" || bucket === "tag_resolved" ? (
                    <button
                      className="images-bucket-btn"
                      key={bucket}
                      onClick={() => onPatchQuery({ outcome: bucket })}
                      type="button"
                    >
                      <span>{formatImageLabel(bucket)}</span>
                      <Badge tone={identityBadgeTone(bucket)}>{fmt(count)}</Badge>
                    </button>
                  ) : (
                    <div className="images-bucket-row" key={bucket}>
                      <span>{formatImageLabel(bucket)}</span>
                      <Badge tone="neutral">{fmt(count)}</Badge>
                    </div>
                  ),
                )
              )}
            </div>
            <div className="images-summary-card">
              <strong>By identity strength</strong>
              {Object.entries(countData.byIdentityStrength).length === 0 ? (
                <span className="t-mut">No strength counts.</span>
              ) : (
                Object.entries(countData.byIdentityStrength).map(([bucket, count]) => (
                  <div className="images-bucket-row" key={bucket}>
                    <span>{formatImageLabel(bucket)}</span>
                    <Badge tone={identityBadgeTone(bucket)}>{fmt(count)}</Badge>
                  </div>
                ))
              )}
            </div>
          </div>
        ) : countResource.loading ? (
          <p className="empty">Loading identity summary…</p>
        ) : null}

        {inventoryResource.error ? (
          <div className="images-error-bar" role="alert">
            <span className="src-err">{inventoryResource.error}</span>
            <button
              className="btn-ghost"
              disabled={inventoryResource.loading}
              onClick={() => setInvReload((n) => n + 1)}
              type="button"
            >
              Retry
            </button>
          </div>
        ) : invData ? (
          <div className="images-buckets-panel">
            <div className="images-buckets-list">
              {invData.buckets.length === 0 ? (
                <span className="t-mut">No grouped buckets returned.</span>
              ) : (
                invData.buckets.map((b) => {
                  const clickable =
                    (b.dimension === "outcome" &&
                      (b.value === "exact_digest" || b.value === "tag_resolved")) ||
                    (b.dimension === "repository_id" &&
                      b.value !== "" &&
                      b.value.toLowerCase() !== "unknown");
                  return clickable ? (
                    <button
                      className="images-bucket-chip"
                      key={`${b.dimension}:${b.value}`}
                      onClick={() => applyBucketPivot(b.dimension, b.value)}
                      type="button"
                    >
                      <span className="mono">{b.value}</span>
                      <Badge tone={identityBadgeTone(b.value)}>{fmt(b.count)}</Badge>
                    </button>
                  ) : (
                    <div className="images-bucket-chip static" key={`${b.dimension}:${b.value}`}>
                      <span className="mono">{formatImageLabel(b.value)}</span>
                      <Badge tone={identityBadgeTone(b.value)}>{fmt(b.count)}</Badge>
                    </div>
                  );
                })
              )}
            </div>
            {invOffset > 0 || invData.nextOffset !== null ? (
              <div className="images-mini-pager">
                <button
                  className="btn-ghost"
                  disabled={inventoryResource.loading || invOffset === 0}
                  onClick={() =>
                    setInvPaging({ scope: invScopeKey, offset: Math.max(0, invOffset - 12) })
                  }
                  type="button"
                >
                  Prev buckets
                </button>
                <button
                  className="btn-ghost"
                  disabled={inventoryResource.loading || invData.nextOffset === null}
                  onClick={() => {
                    if (invData.nextOffset !== null) {
                      setInvPaging({ scope: invScopeKey, offset: invData.nextOffset });
                    }
                  }}
                  type="button"
                >
                  Next buckets
                </button>
              </div>
            ) : null}
          </div>
        ) : null}
      </div>
    </Panel>
  );
}
