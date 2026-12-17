// pages/findings/FindingsCloudSummaryPanel.tsx
// Rollup summary panel for Tab 2 (Cloud Security Findings) over
// GET /api/v0/security/findings/summary (#12791): 6 group_by dimensions,
// offset pagination, clickable non-unknown buckets, and offset-preserving Retry.

import { CLOUD_GROUP_BY_OPTIONS, isUnknownBucket, severityTone } from "./findingsTabState";
import type {
  CloudFindingsSummaryData,
  CloudFindingsSummaryGroupRow,
  FindingsSectionPage,
  SecurityFindingSummaryGroupBy,
} from "../../api/findingsWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { fmt, uiTruth } from "../../console/types";

interface FindingsCloudSummaryPanelProps {
  readonly canPrev: boolean;
  readonly error: string | null;
  readonly groupBy: SecurityFindingSummaryGroupBy;
  readonly loading: boolean;
  readonly offset: number;
  readonly onChangeGroupBy: (next: SecurityFindingSummaryGroupBy) => void;
  readonly onNextOffset: (nextOffset: number) => void;
  readonly onPrevOffset: () => void;
  readonly onRetry: () => void;
  readonly onSelectBucket: (groupBy: SecurityFindingSummaryGroupBy, key: string) => void;
  readonly page: FindingsSectionPage<CloudFindingsSummaryData> | null;
}

const SEVERITY_ORDER = ["CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"] as const;

export function FindingsCloudSummaryPanel({
  canPrev,
  error,
  groupBy,
  loading,
  offset,
  onChangeGroupBy,
  onNextOffset,
  onPrevOffset,
  onRetry,
  onSelectBucket,
  page,
}: FindingsCloudSummaryPanelProps): React.JSX.Element {
  const data = page?.data ?? null;
  const groups = data?.groups ?? [];
  const truncated = data?.truncated === true;
  const nextOffset = data?.nextOffset ?? null;
  const isRollupOnlyDimension = groupBy === "resource_type";

  return (
    <div className="findings-summary-section">
      <StudioBentoStrip
        ariaLabel="Cloud security findings posture"
        tiles={[
          {
            id: "total",
            kicker: "Cloud findings",
            sub: `grouped by ${groupBy}`,
            tone: "ember",
            value: data ? fmt(data.totalFindings) : "—",
          },
          {
            id: "exploit",
            kicker: "Exploit available",
            sub: "known exploit signal",
            tone: "crit",
            value: data ? fmt(data.totals.exploitAvailable) : "—",
          },
          {
            id: "fix",
            kicker: "Fix available",
            sub: "remediation published",
            tone: "teal",
            value: data ? fmt(data.totals.fixAvailable) : "—",
          },
          {
            id: "deduped",
            kicker: "Cross-tool deduped",
            sub: "multi-product matches",
            tone: "neutral",
            value: data ? fmt(data.totals.crossToolDeduped) : "—",
          },
        ]}
      />

      <Panel
        action={
          <div className="row findings-chip-row">
            {page?.truth ? <TruthChip level={uiTruth(page.truth.level)} /> : null}
            <div aria-label="Summary grouping dimension" className="seg" role="group">
              {CLOUD_GROUP_BY_OPTIONS.map((opt) => (
                <button
                  aria-pressed={groupBy === opt.id}
                  className={groupBy === opt.id ? "active" : undefined}
                  key={opt.id}
                  onClick={() => onChangeGroupBy(opt.id)}
                  type="button"
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>
        }
        className="flush"
        sub={
          isRollupOnlyDimension
            ? "GET /api/v0/security/findings/summary · resource_type buckets are rollup-only (list filters by resource UID, ID, or ARN)"
            : "GET /api/v0/security/findings/summary · click a bucket to filter the table below"
        }
        title={`Summary rollup (${groups.length} ${groups.length === 1 ? "bucket" : "buckets"})`}
      >
        {error !== null ? (
          <div className="findings-error-pad">
            <div className="findings-error-bar" role="alert">
              <span>{error}</span>
              <button className="btn-ghost" onClick={onRetry} type="button">
                Retry summary
              </button>
            </div>
          </div>
        ) : null}

        {loading && groups.length === 0 && error === null ? (
          <div className="conn-state compact" role="status">
            <div aria-hidden className="conn-spinner" />
            <p>Loading cloud security findings summary…</p>
          </div>
        ) : (
          <div className="table-scroll">
            <table className="tbl findings-table">
              <thead>
                <tr>
                  <th>{CLOUD_GROUP_BY_OPTIONS.find((o) => o.id === groupBy)?.label ?? groupBy}</th>
                  <th>Count</th>
                  <th>Severity breakdown</th>
                  <th>Exploit</th>
                  <th>Fix</th>
                  <th>Deduped</th>
                </tr>
              </thead>
              <tbody>
                {groups.map((bucket) => (
                  <SummaryBucketRow
                    bucket={bucket}
                    groupBy={groupBy}
                    key={bucket.key}
                    onSelectBucket={onSelectBucket}
                  />
                ))}
                {groups.length === 0 ? (
                  <tr>
                    <td className="empty" colSpan={6}>
                      No cloud finding buckets matched the active filters.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        )}

        {truncated || canPrev ? (
          <div className="pager-row">
            <span className="t-mut findings-subcell">
              Offset {offset}
              {data?.totalGroups !== null && data?.totalGroups !== undefined
                ? ` of ${data.totalGroups} buckets`
                : ""}
            </span>
            <button
              className="btn-ghost"
              disabled={!canPrev || loading}
              onClick={onPrevOffset}
              type="button"
            >
              Previous buckets
            </button>
            <button
              className="btn-ghost"
              disabled={!truncated || nextOffset === null || loading}
              onClick={() => {
                if (nextOffset !== null) onNextOffset(nextOffset);
              }}
              type="button"
            >
              Next buckets
            </button>
          </div>
        ) : null}
      </Panel>
    </div>
  );
}

function SummaryBucketRow({
  bucket,
  groupBy,
  onSelectBucket,
}: {
  readonly bucket: CloudFindingsSummaryGroupRow;
  readonly groupBy: SecurityFindingSummaryGroupBy;
  readonly onSelectBucket: (groupBy: SecurityFindingSummaryGroupBy, key: string) => void;
}): React.JSX.Element {
  const unknown = isUnknownBucket(bucket.key);
  const nonFilterable = groupBy === "resource_type" || unknown;
  const nonFilterableTitle =
    groupBy === "resource_type"
      ? "Resource type rollup is informational only; cloud findings filter by resource UID, ID, or ARN"
      : `Unattributed ${groupBy} bucket cannot be filtered directly`;
  return (
    <tr>
      <td className="t-name">
        <div className="cell-stack">
          {nonFilterable ? (
            <span className="mono t-mut" title={nonFilterableTitle}>
              {bucket.key || "unattributed"}
            </span>
          ) : (
            <button
              className="findings-bucket-btn mono"
              onClick={() => onSelectBucket(groupBy, bucket.key)}
              type="button"
            >
              {bucket.key}
            </button>
          )}
          {bucket.accountName ? (
            <span className="t-mut findings-subcell">{bucket.accountName}</span>
          ) : null}
        </div>
      </td>
      <td className="mono">{bucket.count}</td>
      <td>
        <div className="row findings-badge-row">
          {SEVERITY_ORDER.filter((sev) => (bucket.bySeverity[sev] ?? 0) > 0).map((sev) => (
            <Badge key={sev} tone={severityTone(sev)}>
              {sev}: {bucket.bySeverity[sev]}
            </Badge>
          ))}
        </div>
      </td>
      <td className="mono">{bucket.exploitAvailableCount}</td>
      <td className="mono">{bucket.fixAvailableCount}</td>
      <td className="mono">{bucket.crossToolDedupedCount}</td>
    </tr>
  );
}
