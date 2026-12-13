import type { EshuTruth } from "../../api/envelope";
import { FreshDot, TruthChip } from "../../components/atoms";
import { uiFresh, uiTruth } from "../../console/types";

export function CicdTruthSummary({
  truth,
}: {
  readonly truth: EshuTruth | null;
}): React.JSX.Element {
  if (truth === null) {
    return <span className="t-mut">truth envelope unavailable</span>;
  }
  return (
    <span className="cicd-truth">
      <span className="mono">{truth.capability}</span>
      <TruthChip level={uiTruth(truth.level)} />
      <FreshDot state={uiFresh(truth.freshness.state)} />
    </span>
  );
}

export function CicdLoading({ label }: { readonly label: string }): React.JSX.Element {
  return (
    <div className="conn-state compact" role="status">
      <div className="conn-spinner" aria-hidden />
      <p>{label}</p>
    </div>
  );
}

export function CicdCellStack({
  sub,
  title,
}: {
  readonly sub?: string;
  readonly title: string;
}): React.JSX.Element {
  return (
    <div className="cicd-cell-stack">
      <span className="t-name">{title}</span>
      {sub ? <small className="mono">{sub}</small> : null}
    </div>
  );
}

export function formatLabel(value: string): string {
  return value.replace(/_/g, " ");
}

export function shortSha(value: string): string {
  return value.length > 12 ? value.slice(0, 12) : value;
}

export function shortDigest(value: string): string {
  if (value.startsWith("sha256:") && value.length > 19) {
    return `${value.slice(0, 19)}...`;
  }
  return value;
}

export function formatTimestamp(value: string): string {
  if (!value) return "—";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date
    .toISOString()
    .replace("T", " ")
    .replace(/\.\d+Z$/, "Z");
}

export function classToken(value: string): string {
  return value.toLowerCase().replace(/[^a-z0-9_-]/g, "-");
}

export function statusToneClass(value: string): string {
  const normalized = value.trim().toLowerCase();
  if (normalized === "success" || normalized === "completed" || normalized === "active") {
    return "cicd-status-success";
  }
  if (
    normalized === "failure" ||
    normalized === "failed" ||
    normalized === "error" ||
    normalized === "cancelled" ||
    normalized === "timed_out"
  ) {
    return "cicd-status-failure";
  }
  if (
    normalized === "in_progress" ||
    normalized === "queued" ||
    normalized === "pending" ||
    normalized === "waiting"
  ) {
    return "cicd-status-pending";
  }
  return "cicd-status-neutral";
}
