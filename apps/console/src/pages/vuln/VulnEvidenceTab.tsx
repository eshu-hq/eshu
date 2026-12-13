// pages/vuln/VulnEvidenceTab.tsx
// Lazy-loaded Tab 3 (Source & CPE evidence) for the Vulnerability Detail Workbench.
// Renders per-source observations, source disagreements, NVD CPE affected
// products, KEV & EPSS observation cards, and evidence fact IDs.

import { formatOrdinal } from "./vulnTabState";
import type { VulnAffectedProduct, VulnDetail } from "../../api/vulnerability";
import { Badge, Panel } from "../../components/atoms";

function formatCpeBounds(product: VulnAffectedProduct): string {
  const parts: string[] = [];
  if (product.versionStartIncluding) parts.push(`>= ${product.versionStartIncluding}`);
  if (product.versionStartExcluding) parts.push(`> ${product.versionStartExcluding}`);
  if (product.versionEndIncluding) parts.push(`<= ${product.versionEndIncluding}`);
  if (product.versionEndExcluding) parts.push(`< ${product.versionEndExcluding}`);
  return parts.length > 0 ? parts.join(", ") : "all versions";
}

export default function VulnEvidenceTab({
  effective,
}: {
  readonly effective: VulnDetail;
}): React.JSX.Element {
  return (
    <div className="vuln-evidence" data-testid="vuln-evidence-tab">
      <Panel
        title={`Advisory sources (${effective.sources.length})`}
        sub="Per-source identity, severity, CVSS vector, and lifecycle timestamps"
      >
        {effective.sources.length === 0 ? (
          <p className="empty">No per-source advisory records present on this detail response.</p>
        ) : (
          <div className="vuln-table-wrap">
            <table className="tbl vuln-evidence-table">
              <thead>
                <tr>
                  <th>Source</th>
                  <th>Advisory ID</th>
                  <th>Severity / CVSS</th>
                  <th>Vector</th>
                  <th>Published / Modified / Withdrawn</th>
                </tr>
              </thead>
              <tbody>
                {effective.sources.map((src, idx) => (
                  <tr key={`${src.source}-${src.advisoryId ?? idx}`}>
                    <td className="mono">{src.source}</td>
                    <td className="mono">{src.advisoryId ?? "—"}</td>
                    <td>
                      <div className="vuln-cell-stack">
                        <span>{src.severityLabel ?? "—"}</span>
                        <small className="mono t-mut">
                          {src.cvssScore !== null ? `CVSS ${src.cvssScore}` : "no score"}
                        </small>
                      </div>
                    </td>
                    <td className="mono vuln-wrap-cell">{src.cvssVector ?? "—"}</td>
                    <td>
                      <div className="vuln-cell-stack mono">
                        <small>Pub: {src.publishedAt ?? "—"}</small>
                        <small>Mod: {src.modifiedAt ?? "—"}</small>
                        {src.withdrawnAt ? (
                          <Badge tone="warn">Withdrawn: {src.withdrawnAt}</Badge>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>

      {effective.sourceDisagreements.length > 0 ? (
        <div className="mt">
          <Panel
            title={`Source disagreements (${effective.sourceDisagreements.length})`}
            sub="Conflicting source observations preserved without silently picking a winner"
          >
            <ul className="vuln-stage-list">
              {effective.sourceDisagreements.map((item, idx) => (
                <li key={`${item.field}-${idx}`} className="vuln-stage-item">
                  <strong className="mono">{item.field}</strong>
                  <div className="vuln-disagreement-values">
                    {item.values.length > 0 ? (
                      item.values.map((val, vIdx) => (
                        <Badge key={`${val.source}-${vIdx}`} tone="warn">
                          {val.source}: {val.value}
                        </Badge>
                      ))
                    ) : (
                      <span className="mono t-mut">{JSON.stringify(item.raw)}</span>
                    )}
                  </div>
                </li>
              ))}
            </ul>
          </Panel>
        </div>
      ) : null}

      <div className="mt">
        <Panel
          title={`Affected products (CPEs) (${effective.affectedProducts.length}${
            effective.truncation.affectedProductsTruncated &&
            effective.truncation.affectedProductCount !== null
              ? ` of ${effective.truncation.affectedProductCount}`
              : ""
          })`}
          sub={
            effective.truncation.affectedProductsTruncated
              ? `Truncated to 50 items out of ${effective.truncation.affectedProductCount ?? "50+"} total CPE matches`
              : "NVD CPE applicability ranges"
          }
        >
          {effective.affectedProducts.length === 0 ? (
            <p className="empty">No NVD CPE product applicability entries recorded.</p>
          ) : (
            <div className="vuln-table-wrap">
              <table className="tbl vuln-evidence-table">
                <thead>
                  <tr>
                    <th>Source</th>
                    <th>CPE criteria</th>
                    <th>Status</th>
                    <th>Version bounds</th>
                  </tr>
                </thead>
                <tbody>
                  {effective.affectedProducts.map((prod, idx) => (
                    <tr key={`${prod.criteria}-${idx}`}>
                      <td className="mono">{prod.source}</td>
                      <td className="mono vuln-wrap-cell">{prod.criteria}</td>
                      <td>
                        <Badge tone={prod.vulnerable ? "crit" : "neutral"}>
                          {prod.vulnerable ? "vulnerable" : "context"}
                        </Badge>
                      </td>
                      <td className="mono">{formatCpeBounds(prod)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Panel>
      </div>

      <div className="vuln-evidence-cards mt">
        <Panel title={`CISA KEV observations (${effective.kevEntries.length})`}>
          {effective.kevEntries.length === 0 ? (
            <p className="empty">Not listed in the CISA Known Exploited Vulnerabilities catalog.</p>
          ) : (
            <ul className="vuln-stage-list">
              {effective.kevEntries.map((kev, idx) => (
                <li key={`${kev.source}-${idx}`} className="vuln-stage-item">
                  <div className="vuln-stage-item-head">
                    <strong className="mono">{kev.source}</strong>
                    {kev.knownRansomwareCampaignUse ? (
                      <Badge tone="crit">Ransomware: {kev.knownRansomwareCampaignUse}</Badge>
                    ) : null}
                  </div>
                  <div className="kv">
                    <div>
                      <span className="t-mut">Date added</span>
                      <span className="mono">{kev.dateAdded ?? "—"}</span>
                    </div>
                    <div>
                      <span className="t-mut">Due date</span>
                      <span className="mono">{kev.dueDate ?? "—"}</span>
                    </div>
                    <div>
                      <span className="t-mut">Required action</span>
                      <span>{kev.requiredAction ?? "—"}</span>
                    </div>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Panel>

        <Panel title="FIRST EPSS observation">
          {effective.epss === null ? (
            <p className="empty">No FIRST EPSS probability observation recorded.</p>
          ) : (
            <div className="kv">
              <div>
                <span className="t-mut">Exploit probability</span>
                <span className="mono">{(effective.epss * 100).toFixed(2)}%</span>
              </div>
              <div>
                <span className="t-mut">Percentile</span>
                <span className="mono">
                  {effective.epssPercentile !== null
                    ? `${formatOrdinal(Math.round(effective.epssPercentile * 100))} (${(effective.epssPercentile * 100).toFixed(2)}%)`
                    : "—"}
                </span>
              </div>
              <div>
                <span className="t-mut">Score date</span>
                <span className="mono">{effective.epssScoreDate ?? "—"}</span>
              </div>
            </div>
          )}
        </Panel>
      </div>

      <div className="mt">
        <Panel
          title={`Evidence fact IDs (${effective.evidenceFactIds.length}${
            effective.truncation.evidenceFactIdsTruncated &&
            effective.truncation.evidenceFactCount !== null
              ? ` of ${effective.truncation.evidenceFactCount}`
              : ""
          })`}
          sub={
            effective.truncation.evidenceFactIdsTruncated
              ? `Truncated to 50 items out of ${effective.truncation.evidenceFactCount ?? "50+"} source facts`
              : "Underlying immutable source facts backing this canonical advisory"
          }
        >
          {effective.evidenceFactIds.length === 0 ? (
            <p className="empty">No evidence fact IDs attached to this advisory response.</p>
          ) : (
            <ul className="vuln-fact-list mono">
              {effective.evidenceFactIds.map((factId) => (
                <li key={factId}>{factId}</li>
              ))}
            </ul>
          )}
        </Panel>
      </div>
    </div>
  );
}
