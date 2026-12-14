// pages/findings/FindingsCodeScanningInspector.tsx
// Detail inspector panel for a selected CodeScanningAlertItem (#12791).

import { Link } from "react-router";

import { alertStateTone, formatIsoDate, severityTone, shortSha } from "./findingsTabState";
import type { CodeScanningAlertItem } from "../../api/findingsWorkbench";
import { Badge, Panel } from "../../components/atoms";

interface FindingsCodeScanningInspectorProps {
  readonly alert: CodeScanningAlertItem;
  readonly inRouter: boolean;
  readonly onClose: () => void;
}

export function FindingsCodeScanningInspector({
  alert,
  inRouter,
  onClose,
}: FindingsCodeScanningInspectorProps): React.JSX.Element {
  const lineRange =
    alert.startLine !== null
      ? alert.endLine !== null && alert.endLine !== alert.startLine
        ? `L${alert.startLine}-L${alert.endLine}`
        : `L${alert.startLine}`
      : "";

  return (
    <div data-testid="code-scanning-inspector">
      <Panel
        action={
          <div className="row findings-card-actions">
            {inRouter && (alert.repositoryName || alert.repositoryId) ? (
              <Link
                className="btn-ghost"
                to={`/explorer?q=${encodeURIComponent(alert.repositoryName || alert.repositoryId)}`}
              >
                Explore repo
              </Link>
            ) : null}
            {alert.sourceUrl ? (
              <a
                className="btn-ghost"
                href={alert.sourceUrl}
                rel="noopener noreferrer"
                target="_blank"
              >
                Open alert
              </a>
            ) : null}
            <button className="btn-ghost" onClick={onClose} type="button">
              Close
            </button>
          </div>
        }
        sub={`${alert.repositoryName || alert.repositoryId} · ${alert.toolName}${alert.toolVersion ? ` ${alert.toolVersion}` : ""}`}
        title={alert.ruleName || alert.ruleId || alert.alertKey}
      >
        <div className="findings-inspector-body">
          <div className="row findings-badge-row">
            <Badge tone={severityTone(alert.severity)}>{alert.severity || "unknown"}</Badge>
            <Badge tone={alertStateTone(alert.state)}>{alert.state || "unknown"}</Badge>
            {alert.ruleSeverity ? <Badge tone="neutral">rule: {alert.ruleSeverity}</Badge> : null}
            {alert.cwes.map((cwe) => (
              <Badge key={cwe} tone="teal">
                {cwe}
              </Badge>
            ))}
          </div>

          <dl className="findings-kv-grid">
            <div>
              <dt>Rule ID</dt>
              <dd className="mono">{alert.ruleId || "—"}</dd>
            </div>
            <div>
              <dt>Alert key / Number</dt>
              <dd className="mono">
                {alert.alertKey}
                {alert.providerAlertNumber !== null ? ` (#${alert.providerAlertNumber})` : ""}
              </dd>
            </div>
            <div>
              <dt>File location</dt>
              <dd className="mono">
                {alert.filePath ? `${alert.filePath}${lineRange ? `:${lineRange}` : ""}` : "—"}
              </dd>
            </div>
            <div>
              <dt>Ref / Commit</dt>
              <dd className="mono">
                {alert.ref || "—"}
                {alert.commitSha ? ` @ ${shortSha(alert.commitSha)}` : ""}
              </dd>
            </div>
            <div>
              <dt>Provider / Scope</dt>
              <dd className="mono">
                {alert.provider || "—"} · {alert.scopeId || "—"}
              </dd>
            </div>
            <div>
              <dt>Category</dt>
              <dd className="mono">{alert.category || "—"}</dd>
            </div>
            <div>
              <dt>Updated / Observed</dt>
              <dd className="mono">
                {formatIsoDate(alert.providerUpdatedAt)} · {formatIsoDate(alert.observedAt)}
              </dd>
            </div>
            {alert.dismissedReason || alert.closedAt ? (
              <div>
                <dt>Dismissed / Closed</dt>
                <dd className="mono">
                  {alert.dismissedReason || "—"}
                  {alert.closedAt ? ` · ${formatIsoDate(alert.closedAt)}` : ""}
                </dd>
              </div>
            ) : null}
          </dl>
        </div>
      </Panel>
    </div>
  );
}
