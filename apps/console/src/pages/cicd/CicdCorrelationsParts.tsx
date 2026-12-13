import { Link } from "react-router";

import { CicdCellStack, classToken, formatLabel, shortDigest, shortSha } from "./cicdFormat";
import type { CicdCorrelationFormState } from "./cicdUrlState";
import type {
  CICDCollectorReadiness,
  CICDRunCorrelationCount,
  CICDRunCorrelationInventory,
  CICDRunCorrelationRow,
} from "../../api/cicdRunCorrelations";
import { fmt } from "../../console/types";

export function CollectorReadinessBadge({
  readiness,
}: {
  readonly readiness: CICDCollectorReadiness;
}): React.JSX.Element | null {
  if (
    readiness.readinessState === "not_configured" ||
    readiness.readinessState === "readiness_unavailable"
  ) {
    return null;
  }
  const label =
    readiness.readinessState === "ready_with_results"
      ? `${readiness.collectorKind}: ready`
      : `${readiness.collectorKind}: ready (0 results)`;
  return <span className="cicd-readiness-badge cicd-readiness-ready">{label}</span>;
}

export function CollectorReadinessBanner({
  readiness,
}: {
  readonly readiness: CICDCollectorReadiness;
}): React.JSX.Element | null {
  if (readiness.readinessState === "not_configured") {
    return (
      <div className="cicd-readiness-banner cicd-readiness-warn" role="status">
        <strong>Collector not configured:</strong> No enabled{" "}
        <span className="mono">{readiness.collectorKind}</span> collector is registered, so zero
        rows reflect a disabled collection lane rather than proven absence.
      </div>
    );
  }
  if (readiness.readinessState === "readiness_unavailable") {
    return (
      <div className="cicd-readiness-banner cicd-readiness-alert" role="alert">
        <strong>Collector readiness unavailable:</strong> The readiness probe for{" "}
        <span className="mono">{readiness.collectorKind}</span> failed; do not treat zero rows as a
        confirmed empty scope.
      </div>
    );
  }
  return null;
}

export function CicdRollupGrid({
  count,
}: {
  readonly count: CICDRunCorrelationCount;
}): React.JSX.Element {
  return (
    <div className="cicd-rollups">
      <Rollup title="Outcome" values={count.byOutcome} />
      <Rollup title="Environment" values={count.byEnvironment} />
      <Rollup title="Provider" values={count.byProvider} />
    </div>
  );
}

function Rollup({
  title,
  values,
}: {
  readonly title: string;
  readonly values: Record<string, number>;
}): React.JSX.Element {
  const rows = Object.entries(values).sort((a, b) => b[1] - a[1]);
  return (
    <div className="cicd-rollup">
      <strong>{title}</strong>
      {rows.map(([key, value]) => (
        <span key={key}>
          {formatLabel(key)} <b>{fmt(value)}</b>
        </span>
      ))}
      {rows.length === 0 ? <span>no buckets</span> : null}
    </div>
  );
}

export function CicdBucketList({
  applied,
  inventory,
  onSelectBucket,
}: {
  readonly applied: CicdCorrelationFormState;
  readonly inventory: CICDRunCorrelationInventory;
  readonly onSelectBucket: (dimension: string, value: string) => void;
}): React.JSX.Element {
  if (inventory.buckets.length === 0) {
    return <p className="empty">No inventory buckets returned.</p>;
  }
  return (
    <div className="cicd-buckets">
      {inventory.buckets.map((bucket) => {
        const dimension = bucket.dimension || inventory.groupBy;
        const active = isBucketActive(applied, dimension, bucket.value);
        const selectable = bucket.value !== "unlabeled" && bucket.value !== "unknown";
        return (
          <button
            aria-pressed={active}
            className={`cicd-bucket-btn${active ? " active" : ""}`}
            disabled={!selectable}
            key={`${dimension}:${bucket.value}`}
            onClick={() => onSelectBucket(dimension, bucket.value)}
            type="button"
          >
            <strong>{formatLabel(bucket.value)}</strong>
            <span>{fmt(bucket.count)} rows</span>
          </button>
        );
      })}
    </div>
  );
}

function isBucketActive(
  applied: CicdCorrelationFormState,
  dimension: string,
  value: string,
): boolean {
  if (dimension === "outcome") return applied.outcome === value;
  if (dimension === "environment") return applied.environment === value;
  if (dimension === "provider") return applied.provider === value;
  if (dimension === "repository_id") return applied.repositoryId === value;
  return false;
}

export function CicdCorrelationsTable({
  onSelect,
  rows,
  selectedId,
}: {
  readonly onSelect: (row: CICDRunCorrelationRow) => void;
  readonly rows: readonly CICDRunCorrelationRow[];
  readonly selectedId: string | null;
}): React.JSX.Element {
  if (rows.length === 0) {
    return <p className="empty">No run correlations match this bounded scope.</p>;
  }
  return (
    <div className="cicd-table-wrap">
      <table className="tbl cicd-table">
        <thead>
          <tr>
            <th>Run</th>
            <th>Scope</th>
            <th>Artifact</th>
            <th>Truth</th>
            <th>Links</th>
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => {
            const isSelected = selectedId === row.correlationId;
            return (
              <tr className={isSelected ? "cicd-row selected" : "cicd-row"} key={row.correlationId}>
                <td>
                  <div className="cicd-cell-stack">
                    <button
                      aria-pressed={isSelected}
                      className="cicd-row-open"
                      onClick={() => onSelect(row)}
                      type="button"
                    >
                      {row.runId || row.correlationId}
                    </button>
                    <small className="mono">
                      {[row.provider, row.correlationKind].filter(Boolean).join(" | ")}
                    </small>
                  </div>
                </td>
                <td>
                  <div className="cicd-cell-stack">
                    <span className="t-name">{row.repositoryId || "repository unknown"}</span>
                    <div className="cicd-scope-sub">
                      {row.environment ? <small className="mono">{row.environment}</small> : null}
                      {row.environmentEvidence === "deploy_event" ? (
                        <span className="cicd-env-badge cicd-env-deploy">deploy event</span>
                      ) : row.environmentEvidence === "declared" ? (
                        <span className="cicd-env-badge cicd-env-declared">declared</span>
                      ) : null}
                      {row.commitSha ? (
                        <small className="mono">{shortSha(row.commitSha)}</small>
                      ) : null}
                    </div>
                  </div>
                </td>
                <td>
                  <CicdCellStack
                    sub={row.reason}
                    title={shortDigest(row.artifactDigest) || row.imageRef || "no artifact"}
                  />
                </td>
                <td>
                  <span className={`cicd-outcome cicd-outcome-${classToken(row.outcome)}`}>
                    {formatLabel(row.outcome)}
                  </span>
                </td>
                <td>
                  <span className="cicd-links">
                    {row.repositoryId ? (
                      <Link
                        className="btn-ghost"
                        to={`/repositories/${encodeURIComponent(row.repositoryId)}/source`}
                      >
                        Repository
                      </Link>
                    ) : null}
                    {row.canonicalTarget ? (
                      <Link
                        className="btn-ghost"
                        to={`/impact?kind=service&target=${encodeURIComponent(row.canonicalTarget)}`}
                      >
                        Impact
                      </Link>
                    ) : null}
                  </span>
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
