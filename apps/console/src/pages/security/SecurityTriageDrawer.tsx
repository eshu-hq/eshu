// pages/security/SecurityTriageDrawer.tsx
// Evidence drawer for the selected finding in the Security Command triage
// queue, with clickable drilldowns into host blast radius, CVE tracing,
// security groups, cloud inventory, and remediation tracking.

import { Link } from "react-router";

import { severityPillClass } from "./SecurityTriageTab";
import type { SecurityFindingRow } from "../../api/securityCommandTypes";
import { formatAccountDisplay, formatResourceIdentity } from "../../console/identityFormat";

export interface SecurityTriageDrawerProps {
  readonly finding: SecurityFindingRow;
  readonly cveId: string | null;
  readonly onInspectHost: (hostId: string) => void;
  readonly onInspectRemediation: (accountId?: string) => void;
  readonly onInspectCve: (cveId: string) => void;
}

export function SecurityTriageDrawer({
  finding,
  cveId,
  onInspectHost,
  onInspectRemediation,
  onInspectCve,
}: SecurityTriageDrawerProps): React.JSX.Element {
  return (
    <div className="sec-drawer" aria-label="Finding evidence drawer">
      <div className="sec-panel-hd">
        <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
          <span className={severityPillClass(finding.severity)}>{finding.severity}</span>
          <strong>{finding.title}</strong>
          {finding.delegated_admin_duplicates ? (
            <span className="sec-pill sec-pill-info">
              +{finding.delegated_admin_duplicates} delegated-admin copy merged
            </span>
          ) : null}
        </div>
        <div className="sec-toolbar">
          {finding.affected_resources[0] ? (
            <button
              type="button"
              className="sec-btn sec-btn-primary"
              onClick={() => onInspectHost(finding.affected_resources[0].resource_id)}
            >
              Open 7-Section Blast Radius →
            </button>
          ) : null}
          {cveId ? (
            <button
              type="button"
              className="sec-btn sec-btn-primary"
              onClick={() => onInspectCve(cveId)}
            >
              Trace {cveId} →
            </button>
          ) : null}
          <button
            type="button"
            className="sec-btn"
            onClick={() => onInspectRemediation(finding.account_id)}
          >
            Open Remediation Tracker →
          </button>
        </div>
      </div>
      <div className="sec-grid-2">
        <div className="sec-box">
          <h4>Finding Evidence</h4>
          <div className="mono">ID: {finding.finding_id}</div>
          <div className="mono">Dedup key: {finding.dedup_key}</div>
          <div>
            Account:{" "}
            <button
              type="button"
              className="sec-link mono"
              onClick={() => onInspectRemediation(finding.account_id)}
            >
              {formatAccountDisplay(finding.account_id, finding.account_name).combined} ↗
            </button>{" "}
            {finding.region ? `· ${finding.region}` : ""}
          </div>
          {finding.description ? <p style={{ margin: "4px 0 0" }}>{finding.description}</p> : null}
        </div>
        <div className="sec-box">
          <h4>Affected Resources ({finding.affected_resources.length})</h4>
          {finding.affected_resources.length === 0 ? (
            <span className="sec-muted">
              NOT_OBSERVED — no linked cloud resource on this finding copy.
            </span>
          ) : (
            finding.affected_resources.map((res) => {
              const resId = formatResourceIdentity({
                id: res.resource_id,
                name: res.name,
              });
              const isSg = res.resource_type.includes("security_group");
              const isHost =
                res.resource_type.includes("ec2_instance") || res.resource_id.startsWith("i-");
              return (
                <div key={res.uid || res.resource_id} className="mono">
                  <span>{res.resource_type}: </span>
                  {isHost ? (
                    <button
                      type="button"
                      className="sec-link mono"
                      onClick={() => onInspectHost(res.resource_id)}
                    >
                      {resId.combined} →
                    </button>
                  ) : isSg ? (
                    <Link
                      className="sec-link mono"
                      to={`/security?tab=edge&q=${encodeURIComponent(res.name || res.resource_id)}`}
                    >
                      {resId.combined} ↗
                    </Link>
                  ) : (
                    <Link
                      className="sec-link mono"
                      to={`/cloud?q=${encodeURIComponent(res.resource_id)}`}
                    >
                      {resId.combined} ↗
                    </Link>
                  )}
                </div>
              );
            })
          )}
          <div className="sec-muted">
            Exploit available:{" "}
            <span className="mono">
              {finding.exploit_available === null || finding.exploit_available === undefined
                ? "NOT_OBSERVED"
                : String(finding.exploit_available)}
            </span>{" "}
            · Fix available:{" "}
            <span className="mono">
              {finding.fix_available === null || finding.fix_available === undefined
                ? "NOT_OBSERVED"
                : String(finding.fix_available)}
            </span>
          </div>
        </div>
      </div>
    </div>
  );
}
