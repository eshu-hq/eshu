// pages/findings/FindingsSecretScanningInspector.tsx
// Metadata-only inspector panel for a selected SecretScanningAlertItem (#12791).
// Never displays raw secret values, match snippets, or dismissal comments.

import { Link } from "react-router";

import { alertStateTone, formatIsoDate, shortSha, validityTone } from "./findingsTabState";
import type { SecretScanningAlertItem } from "../../api/findingsWorkbench";
import { Badge, Panel } from "../../components/atoms";

interface FindingsSecretScanningInspectorProps {
  readonly alert: SecretScanningAlertItem;
  readonly inRouter: boolean;
  readonly onClose: () => void;
}

export function FindingsSecretScanningInspector({
  alert,
  inRouter,
  onClose,
}: FindingsSecretScanningInspectorProps): React.JSX.Element {
  const lineRange =
    alert.startLine !== null
      ? alert.endLine !== null && alert.endLine !== alert.startLine
        ? `L${alert.startLine}-L${alert.endLine}`
        : `L${alert.startLine}`
      : "";

  return (
    <div data-testid="secret-scanning-inspector">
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
        sub={`${alert.repositoryName || alert.repositoryId} · metadata-only alert record`}
        title={alert.secretTypeDisplayName || alert.secretType || alert.alertKey}
      >
        <div className="findings-inspector-body">
          <div className="row findings-badge-row">
            <Badge tone={alertStateTone(alert.state)}>{alert.state || "unknown"}</Badge>
            <Badge tone={validityTone(alert.validity)}>
              validity: {alert.validity || "unknown"}
            </Badge>
            {alert.resolution ? <Badge tone="teal">resolution: {alert.resolution}</Badge> : null}
            {alert.publiclyLeaked === true ? <Badge tone="crit">Publicly leaked</Badge> : null}
            {alert.pushProtectionBypassed === true ? (
              <Badge tone="warn">Push protection bypassed</Badge>
            ) : null}
            {alert.multiRepo === true ? <Badge tone="warn">Multi-repo</Badge> : null}
          </div>

          <dl className="findings-kv-grid">
            <div>
              <dt>Secret type</dt>
              <dd className="mono">{alert.secretType || "—"}</dd>
            </div>
            <div>
              <dt>Alert key / Number</dt>
              <dd className="mono">
                {alert.alertKey}
                {alert.providerAlertNumber !== null ? ` (#${alert.providerAlertNumber})` : ""}
              </dd>
            </div>
            <div>
              <dt>Location type</dt>
              <dd className="mono">{alert.locationType || "—"}</dd>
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
              <dt>Updated / Observed</dt>
              <dd className="mono">
                {formatIsoDate(alert.providerUpdatedAt)} · {formatIsoDate(alert.observedAt)}
              </dd>
            </div>
            {alert.closedAt ? (
              <div>
                <dt>Closed at</dt>
                <dd className="mono">{formatIsoDate(alert.closedAt)}</dd>
              </div>
            ) : null}
          </dl>
        </div>
      </Panel>
    </div>
  );
}
