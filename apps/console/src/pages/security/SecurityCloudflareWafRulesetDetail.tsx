// pages/security/SecurityCloudflareWafRulesetDetail.tsx
// Expandable WAF ruleset detail: zone/phase header plus inspectable
// rule_summaries served by GET /api/v0/security/edge/cloudflare (#12491).

import type { CloudflareEdgeRecord } from "../../api/securityCommandTypes";

export interface SecurityCloudflareWafRulesetDetailProps {
  readonly record: CloudflareEdgeRecord;
  readonly onClose: () => void;
}

export function SecurityCloudflareWafRulesetDetail({
  record,
  onClose,
}: SecurityCloudflareWafRulesetDetailProps): React.JSX.Element {
  const summaries = record.rule_summaries ?? [];
  const actionCounts = Object.entries(record.action_counts ?? {}).sort(([a], [b]) =>
    a.localeCompare(b),
  );
  const managedRefs = record.managed_ruleset_refs ?? [];

  return (
    <div className="sec-drawer" aria-label={`WAF ruleset rules for ${record.name}`}>
      <div className="sec-panel-hd">
        <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
          <strong className="mono">{record.name}</strong>
          {record.zone_name ? <span className="sec-pill">Zone: {record.zone_name}</span> : null}
          {record.phase ? <span className="sec-pill mono">{record.phase}</span> : null}
          {record.kind ? <span className="sec-pill">{record.kind}</span> : null}
          {record.rule_count !== undefined ? (
            <span className="sec-pill sec-pill-ok">
              Rules enabled/total: {record.enabled_rule_count ?? "—"} / {record.rule_count}
            </span>
          ) : null}
        </div>
        <button type="button" className="sec-chip" onClick={onClose}>
          Close ruleset
        </button>
      </div>

      {actionCounts.length > 0 ? (
        <p className="sec-muted">
          Actions:{" "}
          {actionCounts.map(([action, count]) => (
            <span key={action} className="sec-pill" style={{ marginRight: 6 }}>
              {action}: {count}
            </span>
          ))}
        </p>
      ) : null}

      {managedRefs.length > 0 ? (
        <p className="sec-muted">
          Managed rulesets:{" "}
          {managedRefs.map((ref) => (
            <span key={ref} className="sec-pill mono" style={{ marginRight: 6 }}>
              {ref}
            </span>
          ))}
        </p>
      ) : null}

      {summaries.length === 0 ? (
        <p className="sec-muted">
          No rule summaries were reported for this ruleset by the Cloudflare collector.
        </p>
      ) : (
        <>
          {record.rule_summaries_truncated ? (
            <p className="sec-muted">
              Showing first {summaries.length} ruleset rule summaries (bounded preview; see total
              rule count above).
            </p>
          ) : null}
          <div className="sec-tbl-wrap">
            <table className="sec-tbl">
              <caption className="sec-muted">Rules in {record.name}</caption>
              <thead>
                <tr>
                  <th>Rule</th>
                  <th>Description</th>
                  <th>Action</th>
                  <th>Enabled</th>
                  <th>Category</th>
                  <th>Ref</th>
                  <th>Expression fingerprint</th>
                </tr>
              </thead>
              <tbody>
                {summaries.map((rule) => (
                  <tr key={rule.rule_id || rule.ref || rule.description}>
                    <td className="mono">{rule.rule_id || "—"}</td>
                    <td>{rule.description ?? "—"}</td>
                    <td>
                      <span className="sec-pill mono">{rule.action || "—"}</span>
                    </td>
                    <td>
                      {rule.enabled ? (
                        <span className="sec-pill sec-pill-ok">Enabled</span>
                      ) : (
                        <span className="sec-pill sec-pill-high">Disabled</span>
                      )}
                    </td>
                    <td className="mono">{rule.category ?? "—"}</td>
                    <td className="mono">{rule.ref ?? "—"}</td>
                    <td className="mono">{rule.expression_fingerprint ?? "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </div>
  );
}
