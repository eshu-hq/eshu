// pages/exposure/ExposureComputeSummaryPanel.tsx
// Rollup summary panel for Tab 2 (Compute Exposure Posture) over
// GET /api/v0/security/compute-posture/summary (#12795): KPI tiles, 6 group_by
// dimensions (eol_status rollup-only + unknown buckets non-clickable),
// offset-history stack pagination for trimmed responses, and Retry.

import {
  COMPUTE_GROUP_BY_OPTIONS,
  isRollupOnlyComputeGroup,
  isUnknownBucket,
} from "./exposureTabState";
import type {
  ComputePostureGroupBy,
  ComputePostureGroupRow,
  ComputePostureSummaryData,
  ExposureSectionPage,
} from "../../api/exposureWorkbench";
import { Badge, Panel, TruthChip } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { fmt, uiTruth } from "../../console/types";

interface ExposureComputeSummaryPanelProps {
  readonly canPrev: boolean;
  readonly error: string | null;
  readonly groupBy: ComputePostureGroupBy;
  readonly loading: boolean;
  readonly offset: number;
  readonly onChangeGroupBy: (next: ComputePostureGroupBy) => void;
  readonly onNextOffset: (nextOffset: number) => void;
  readonly onPrevOffset: () => void;
  readonly onRetry: () => void;
  readonly onSelectBucket: (groupBy: ComputePostureGroupBy, key: string) => void;
  readonly page: ExposureSectionPage<ComputePostureSummaryData> | null;
}

export function ExposureComputeSummaryPanel({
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
}: ExposureComputeSummaryPanelProps): React.JSX.Element {
  const data = page?.data ?? null;
  const groupsMatch = data !== null && data.groupBy.toLowerCase() === groupBy.toLowerCase();
  const groups = groupsMatch ? data.groups : [];
  const truncated = groupsMatch && data.truncated === true;
  const nextOffset = groupsMatch ? data.nextOffset : null;
  const rollupOnly = isRollupOnlyComputeGroup(groupBy);

  return (
    <div className="exposure-summary-section">
      <StudioBentoStrip
        ariaLabel="Compute exposure posture summary"
        tiles={[
          {
            id: "resources",
            kicker: "Compute resources",
            sub: data ? `${fmt(data.totals.totalFindingsCount)} total findings` : "matched fleet",
            tone: "ember",
            value: data ? fmt(data.totals.totalResources) : "—",
          },
          {
            id: "critical",
            kicker: "Critical findings",
            sub: data
              ? `${fmt(data.totals.criticalWithExploitAndFixCount)} exploit+fix · ${fmt(data.totals.withPublicExploit)} w/ exploit`
              : "severity & exploit",
            tone: "crit",
            value: data ? fmt(data.totals.criticalCount) : "—",
          },
          {
            id: "eol",
            kicker: "EOL resources",
            sub: "end-of-life runtimes",
            tone: "warn",
            value: data ? fmt(data.totals.eolResources) : "—",
          },
          {
            id: "fixable",
            kicker: "With fix available",
            sub: data
              ? `OS ${fmt(data.totals.fixOsUpdate)} · Kernel ${fmt(data.totals.fixKernelReboot)} · App ${fmt(data.totals.fixAppDep)}`
              : "actionable remediation",
            tone: "teal",
            value: data ? fmt(data.totals.withFixAvailable) : "—",
          },
        ]}
      />

      <Panel
        action={
          <div className="row exposure-chip-row">
            {page?.truth ? <TruthChip level={uiTruth(page.truth.level)} /> : null}
            <div aria-label="Compute posture grouping dimension" className="seg" role="group">
              {COMPUTE_GROUP_BY_OPTIONS.map((opt) => (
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
          rollupOnly
            ? "GET /api/v0/security/compute-posture/summary · eol_status buckets are rollup-only (use EOL-only filter for list)"
            : "GET /api/v0/security/compute-posture/summary · click a bucket to filter resources below"
        }
        title={`Posture rollup (${groups.length} ${groups.length === 1 ? "bucket" : "buckets"})`}
      >
        {error !== null ? (
          <div className="exposure-error-pad">
            <div className="exposure-error-bar" role="alert">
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
            <p>Loading compute exposure posture summary…</p>
          </div>
        ) : (
          <div className="table-scroll">
            <table className="tbl exposure-table">
              <thead>
                <tr>
                  <th>
                    {COMPUTE_GROUP_BY_OPTIONS.find((o) => o.id === groupBy)?.label ?? groupBy}
                  </th>
                  <th>Resources</th>
                  <th>Severity (C / H / M)</th>
                  <th>Exploit</th>
                  <th>EOL</th>
                  <th>Fixable</th>
                </tr>
              </thead>
              <tbody>
                {groups.map((bucket) => (
                  <ComputeBucketRow
                    bucket={bucket}
                    groupBy={groupBy}
                    key={bucket.key}
                    onSelectBucket={onSelectBucket}
                  />
                ))}
                {groups.length === 0 ? (
                  <tr>
                    <td className="empty" colSpan={6}>
                      No compute posture buckets matched the active filters.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        )}

        {truncated || canPrev ? (
          <div className="pager-row">
            <span className="t-mut exposure-subcell">Offset {offset}</span>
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

function ComputeBucketRow({
  bucket,
  groupBy,
  onSelectBucket,
}: {
  readonly bucket: ComputePostureGroupRow;
  readonly groupBy: ComputePostureGroupBy;
  readonly onSelectBucket: (groupBy: ComputePostureGroupBy, key: string) => void;
}): React.JSX.Element {
  const unknown = isUnknownBucket(bucket.key);
  const nonFilterable = isRollupOnlyComputeGroup(groupBy) || unknown;
  const nonFilterableTitle = isRollupOnlyComputeGroup(groupBy)
    ? "EOL status rollup is informational only; use the EOL-only toggle to filter resources"
    : `Unattributed ${groupBy} bucket cannot be filtered directly`;

  return (
    <tr>
      <td className="t-name">
        {nonFilterable ? (
          <span className="mono t-mut" title={nonFilterableTitle}>
            {bucket.key || "UNKNOWN"}
          </span>
        ) : (
          <button
            className="exposure-bucket-btn mono"
            onClick={() => onSelectBucket(groupBy, bucket.key)}
            type="button"
          >
            {bucket.key}
          </button>
        )}
      </td>
      <td className="mono">{bucket.resourceCount}</td>
      <td>
        <div className="row exposure-badge-row">
          <Badge tone={bucket.criticalCount > 0 ? "crit" : "neutral"}>
            C: {bucket.criticalCount}
          </Badge>
          <Badge tone={bucket.highCount > 0 ? "warn" : "neutral"}>H: {bucket.highCount}</Badge>
          <Badge tone="neutral">M: {bucket.mediumCount}</Badge>
        </div>
      </td>
      <td className="mono">{bucket.withPublicExploitCount}</td>
      <td className="mono">{bucket.eolResourceCount}</td>
      <td className="mono">{bucket.withFixAvailableCount}</td>
    </tr>
  );
}
