// pages/exposure/ExposureSecurityGroupsInspector.tsx
// Detail inspector for a selected AWS EC2 Security Group (#12795).

import { Link } from "react-router";

import { formatRulePorts, riskFlagTone } from "./exposureTabState";
import type { SecurityGroupRow, SecurityGroupRuleRow } from "../../api/exposureWorkbench";
import { Badge, Panel } from "../../components/atoms";

interface ExposureSecurityGroupsInspectorProps {
  readonly group: SecurityGroupRow;
  readonly includeRules: boolean;
  readonly onClose: () => void;
}

export function ExposureSecurityGroupsInspector({
  group,
  includeRules,
  onClose,
}: ExposureSecurityGroupsInspectorProps): React.JSX.Element {
  return (
    <div data-testid="exposure-sg-inspector">
      <Panel
        action={
          <button className="btn-ghost" onClick={onClose} type="button">
            Close
          </button>
        }
        sub={`${group.resourceId} · ${group.accountName || group.accountId} · ${group.region}`}
        title={group.name || group.resourceId}
      >
        <div className="exposure-inspector-badges">
          {group.riskFlags.length > 0 ? (
            group.riskFlags.map((flag) => (
              <Badge key={flag} tone={riskFlagTone(flag)}>
                {flag}
              </Badge>
            ))
          ) : (
            <Badge tone="teal">no risk flags</Badge>
          )}
        </div>

        <dl className="exposure-kv">
          <dt>ARN / UID</dt>
          <dd className="mono">{group.arn || group.uid}</dd>

          <dt>Ingress summary</dt>
          <dd className="mono">
            {group.ingressRuleCount} total · {group.internetIngressCount} internet-facing
          </dd>

          <dt>Egress summary</dt>
          <dd className="mono">
            {group.egressRuleCount} total · {group.internetEgressCount} internet-facing
          </dd>

          <dt>Attached ENIs</dt>
          <dd className="mono">{group.attachedEniCount}</dd>
        </dl>

        {!includeRules ? (
          <p className="t-mut exposure-subcell">
            Rule details omitted because include_rules=false is active.
          </p>
        ) : (
          <>
            <RuleSection rules={group.ingressRules} title="Ingress rules" />
            <RuleSection rules={group.egressRules} title="Egress rules" />
          </>
        )}

        <div className="exposure-subsec">
          <h4>ENI attachments ({group.attachments.length})</h4>
          {group.attachments.length === 0 ? (
            <p className="t-mut exposure-subcell">No ENI attachments observed for this group.</p>
          ) : (
            <ul className="exposure-attach-list">
              {group.attachments.map((att) => (
                <li key={att.eniUid || att.eniId}>
                  <span className="mono">{att.eniId || att.eniUid}</span>
                  {att.resourceName || att.resourceId ? (
                    <span className="t-mut">
                      {" "}
                      → {att.resourceName || att.resourceId} ({att.resourceType || "resource"})
                    </span>
                  ) : null}
                </li>
              ))}
            </ul>
          )}
        </div>

        <div className="row exposure-inspector-links">
          <Link
            className="btn-ghost"
            to={`/explorer?q=${encodeURIComponent(group.resourceId || group.name)}`}
          >
            Open in Graph Explorer
          </Link>
        </div>
      </Panel>
    </div>
  );
}

function RuleSection({
  rules,
  title,
}: {
  readonly rules: readonly SecurityGroupRuleRow[];
  readonly title: string;
}): React.JSX.Element {
  return (
    <div className="exposure-subsec">
      <h4>
        {title} ({rules.length})
      </h4>
      {rules.length === 0 ? (
        <p className="t-mut exposure-subcell">No rules recorded.</p>
      ) : (
        <div className="table-scroll">
          <table className="tbl exposure-mini-table">
            <thead>
              <tr>
                <th>Proto</th>
                <th>Ports</th>
                <th>Endpoint</th>
                <th>Scope</th>
              </tr>
            </thead>
            <tbody>
              {rules.map((rule, idx) => (
                <tr key={rule.ruleUid || `${rule.direction}-${idx}`}>
                  <td className="mono">{rule.ipProtocol}</td>
                  <td className="mono">
                    {formatRulePorts(rule.ipProtocol, rule.fromPort, rule.toPort)}
                  </td>
                  <td className="mono">{rule.endpoint || "—"}</td>
                  <td>
                    <Badge tone={rule.isInternet ? "crit" : "teal"}>
                      {rule.isInternet ? "internet" : rule.endpointType || "internal"}
                    </Badge>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
