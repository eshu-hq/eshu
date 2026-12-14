// pages/findings/FindingsCloudInspector.tsx
// Detail inspector panel for a selected CloudSecurityFindingRow (#12791).

import { Link } from "react-router";

import { formatIsoDate, severityTone } from "./findingsTabState";
import type { CloudSecurityFindingRow } from "../../api/findingsWorkbench";
import { Badge, Panel } from "../../components/atoms";

interface FindingsCloudInspectorProps {
  readonly finding: CloudSecurityFindingRow;
  readonly inRouter: boolean;
  readonly onClose: () => void;
}

export function FindingsCloudInspector({
  finding,
  inRouter,
  onClose,
}: FindingsCloudInspectorProps): React.JSX.Element {
  return (
    <div data-testid="cloud-finding-inspector">
      <Panel
        action={
          <div className="row findings-card-actions">
            {finding.cveId && inRouter ? (
              <Link
                className="btn-ghost"
                to={`/vulnerabilities/${encodeURIComponent(finding.cveId)}`}
              >
                Open {finding.cveId}
              </Link>
            ) : null}
            {finding.consoleUrl ? (
              <a
                className="btn-ghost"
                href={finding.consoleUrl}
                rel="noopener noreferrer"
                target="_blank"
              >
                Cloud console
              </a>
            ) : null}
            <button className="btn-ghost" onClick={onClose} type="button">
              Close
            </button>
          </div>
        }
        sub={`${finding.productName || finding.sourceService} · ${finding.findingType}`}
        title={finding.title || finding.findingId}
      >
        <div className="findings-inspector-body">
          <div className="row findings-badge-row">
            <Badge tone={severityTone(finding.severityLabel)}>{finding.severityLabel}</Badge>
            <Badge tone={finding.recordState === "ACTIVE" ? "crit" : "teal"}>
              {finding.recordState || "UNKNOWN"}
            </Badge>
            {finding.workflowStatus ? <Badge tone="neutral">{finding.workflowStatus}</Badge> : null}
            {finding.exploitAvailable === true ? (
              <Badge tone="crit">Exploit available</Badge>
            ) : null}
            {finding.fixAvailable === true ? <Badge tone="teal">Fix available</Badge> : null}
            {finding.sourceServices.length > 1 ? (
              <Badge tone="warn">Deduped ({finding.sourceServices.join(", ")})</Badge>
            ) : null}
          </div>

          <dl className="findings-kv-grid">
            <div>
              <dt>Finding ID</dt>
              <dd className="mono">{finding.findingId || finding.uid}</dd>
            </div>
            <div>
              <dt>Account / Region</dt>
              <dd className="mono">
                {finding.accountId || "—"}
                {finding.accountName ? ` (${finding.accountName})` : ""} · {finding.region || "—"}
              </dd>
            </div>
            <div>
              <dt>Category</dt>
              <dd className="mono">{finding.category || "—"}</dd>
            </div>
            <div>
              <dt>Severity score / Events</dt>
              <dd className="mono">
                {finding.severityScore !== null ? finding.severityScore : "—"} ·{" "}
                {finding.eventCount !== null ? `${finding.eventCount} events` : "—"}
              </dd>
            </div>
            <div>
              <dt>First seen</dt>
              <dd className="mono">{formatIsoDate(finding.firstSeenAt)}</dd>
            </div>
            <div>
              <dt>Last seen</dt>
              <dd className="mono">{formatIsoDate(finding.lastSeenAt)}</dd>
            </div>
            <div>
              <dt>Dedup key</dt>
              <dd className="mono">{finding.dedupKey || "—"}</dd>
            </div>
            {finding.actionSummary ? (
              <div>
                <dt>Action signal</dt>
                <dd className="mono">
                  {[
                    finding.actionType,
                    finding.actionSummary.direction,
                    finding.actionSummary.protocol,
                    finding.actionSummary.remotePort !== null
                      ? `port ${finding.actionSummary.remotePort}`
                      : "",
                    finding.actionSummary.blocked === true
                      ? "blocked"
                      : finding.actionSummary.blocked === false
                        ? "not blocked"
                        : "",
                  ]
                    .filter(Boolean)
                    .join(" · ") || "—"}
                </dd>
              </div>
            ) : null}
            {finding.actorSummary ? (
              <div>
                <dt>Actor signal</dt>
                <dd className="mono">
                  {[
                    finding.actorSummary.remoteIp,
                    finding.actorSummary.remoteAsn,
                    finding.actorSummary.remoteCountry,
                    finding.actorSummary.principalArn,
                  ]
                    .filter(Boolean)
                    .join(" · ") || "—"}
                </dd>
              </div>
            ) : null}
          </dl>

          {finding.affectedResources.length > 0 ? (
            <div className="findings-subblock">
              <h4 className="findings-subhead">
                Affected resources ({finding.affectedResources.length})
              </h4>
              <ul className="findings-resource-list">
                {finding.affectedResources.map((res) => (
                  <li className="findings-resource-item" key={res.resourceUid || res.resourceId}>
                    <div className="cell-stack">
                      <span className="mono">{res.resourceId || res.resourceUid}</span>
                      <span className="t-mut mono findings-subcell">
                        {res.resourceType}
                        {res.resourceArn ? ` · ${res.resourceArn}` : ""}
                      </span>
                    </div>
                    {inRouter ? (
                      <Link
                        className="btn-ghost"
                        to={`/explorer?q=${encodeURIComponent(res.resourceId || res.resourceUid)}`}
                      >
                        Explore resource
                      </Link>
                    ) : null}
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </div>
      </Panel>
    </div>
  );
}
