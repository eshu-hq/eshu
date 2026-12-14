// pages/exposure/ExposureCloudflareEdgeInspector.tsx
// Detail inspector for a selected Cloudflare DNS record or WAF ruleset (#12795).
// WAF rules display expression fingerprints only (raw expressions are redacted).

import { Link } from "react-router";

import { bypassStateTone } from "./exposureTabState";
import type { CloudflareDnsRecordRow, CloudflareResourceRefRow } from "../../api/exposureWorkbench";
import { Badge, Panel } from "../../components/atoms";

export type SelectedEdgeItem =
  | { readonly kind: "dns"; readonly record: CloudflareDnsRecordRow }
  | { readonly kind: "waf"; readonly ruleset: CloudflareResourceRefRow };

interface ExposureCloudflareEdgeInspectorProps {
  readonly item: SelectedEdgeItem;
  readonly onClose: () => void;
}

export function ExposureCloudflareEdgeInspector({
  item,
  onClose,
}: ExposureCloudflareEdgeInspectorProps): React.JSX.Element {
  if (item.kind === "dns") {
    const rec = item.record;
    return (
      <div data-testid="exposure-edge-inspector">
        <Panel
          action={
            <button className="btn-ghost" onClick={onClose} type="button">
              Close
            </button>
          }
          sub={`DNS record · ${rec.accountId || "—"}`}
          title={rec.name || rec.resourceId}
        >
          <div className="exposure-inspector-badges">
            <Badge tone={bypassStateTone(rec.originBypassState, rec.originBypassRisk)}>
              {rec.originBypassState || (rec.originBypassRisk ? "bypass_risk" : "unknown")}
            </Badge>
            <Badge tone={rec.proxied ? "teal" : "warn"}>
              {rec.proxied ? "proxied" : "direct (gray cloud)"}
            </Badge>
            {rec.downstreamToxicHostCount > 0 ? (
              <Badge tone="crit">{rec.downstreamToxicHostCount} toxic host(s)</Badge>
            ) : null}
          </div>

          <dl className="exposure-kv">
            <dt>Record UID</dt>
            <dd className="mono">{rec.uid}</dd>

            <dt>Origin bypass evidence</dt>
            <dd>{rec.originBypassReason || "No origin bypass evidence recorded."}</dd>

            <dt>Matched origin UID</dt>
            <dd className="mono">{rec.matchedOriginUid || "Unmatched"}</dd>

            <dt>State</dt>
            <dd className="mono">{rec.state || "—"}</dd>
          </dl>

          {rec.matchedOriginUid ? (
            <div className="row exposure-inspector-links">
              <Link
                className="btn-ghost"
                to={`/explorer?q=${encodeURIComponent(rec.matchedOriginUid)}`}
              >
                Inspect origin in Graph Explorer
              </Link>
            </div>
          ) : null}
        </Panel>
      </div>
    );
  }

  const rs = item.ruleset;
  const actionEntries = Object.entries(rs.actionCounts);

  return (
    <div data-testid="exposure-edge-inspector">
      <Panel
        action={
          <button className="btn-ghost" onClick={onClose} type="button">
            Close
          </button>
        }
        sub={`WAF ruleset · ${rs.zoneName || rs.zoneId || rs.accountId}`}
        title={rs.name || rs.resourceId}
      >
        <div className="exposure-inspector-badges">
          <Badge tone="teal">{rs.phase || "waf"}</Badge>
          {rs.kind ? <Badge tone="neutral">{rs.kind}</Badge> : null}
          {rs.ruleCount !== null ? (
            <Badge tone="neutral">
              {rs.enabledRuleCount ?? 0}/{rs.ruleCount} enabled
            </Badge>
          ) : null}
        </div>

        <dl className="exposure-kv">
          <dt>Ruleset UID</dt>
          <dd className="mono">{rs.uid}</dd>

          {actionEntries.length > 0 ? (
            <>
              <dt>Action counts</dt>
              <dd className="mono">
                {actionEntries.map(([act, count]) => `${act}: ${count}`).join(" · ")}
              </dd>
            </>
          ) : null}

          {rs.managedRulesetRefs.length > 0 ? (
            <>
              <dt>Managed ruleset refs</dt>
              <dd className="mono">{rs.managedRulesetRefs.join(", ")}</dd>
            </>
          ) : null}
        </dl>

        <div className="exposure-subsec">
          <h4>Rule summaries ({rs.ruleSummaries.length})</h4>
          <p className="t-mut exposure-subcell">
            Expression fingerprints shown; raw WAF filter expressions are redacted.
          </p>
          {rs.ruleSummaries.length === 0 ? (
            <p className="t-mut exposure-subcell">No rule summaries recorded.</p>
          ) : (
            <div className="table-scroll">
              <table className="tbl exposure-mini-table">
                <thead>
                  <tr>
                    <th>Action</th>
                    <th>Description</th>
                    <th>Fingerprint</th>
                  </tr>
                </thead>
                <tbody>
                  {rs.ruleSummaries.map((rule, idx) => (
                    <tr key={rule.ruleId || `${rule.ref}-${idx}`}>
                      <td>
                        <Badge tone={rule.action === "block" ? "crit" : "teal"}>
                          {rule.action || "—"}
                        </Badge>
                      </td>
                      <td>
                        <div className="cell-stack">
                          <span>{rule.description || rule.ref || rule.ruleId}</span>
                          <span className="t-mut exposure-subcell">
                            {rule.category || "rule"} · {rule.enabled ? "enabled" : "disabled"}
                          </span>
                        </div>
                      </td>
                      <td className="mono">{rule.expressionFingerprint || "—"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {rs.ruleSummariesTruncated ? (
            <p className="t-mut exposure-subcell">
              Rule summary list was truncated by the backend.
            </p>
          ) : null}
        </div>
      </Panel>
    </div>
  );
}
