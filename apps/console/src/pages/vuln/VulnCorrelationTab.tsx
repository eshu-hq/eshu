// pages/vuln/VulnCorrelationTab.tsx
// Lazy-loaded Tab 2 (6-stage correlation) for the Vulnerability Detail Workbench.
// Fetches GET /api/v0/security/cve/{cve_id}/correlation via useAsyncResource
// with AbortSignal and Retry, rendering summary rollups, all 6 stages, and
// explicit missing-bridge disclosures.

import { useState } from "react";
import { Link } from "react-router";

import { resolveCorrelationCveId } from "./vulnTabState";
import type { EshuApiClient } from "../../api/client";
import { loadAdvisoryCveCorrelation, type AdvisoryCveCorrelation } from "../../api/cveCorrelation";
import type { VulnDetail } from "../../api/vulnerability";
import { Badge, FreshDot, Panel, StatTile, TruthChip } from "../../components/atoms";
import { uiFresh, uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export default function VulnCorrelationTab({
  id,
  effective,
  client,
}: {
  readonly id: string;
  readonly effective: VulnDetail;
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const cveId = resolveCorrelationCveId(id, effective);
  const [retryNonce, setRetryNonce] = useState(0);

  const resource = useAsyncResource<AdvisoryCveCorrelation>(
    (signal) => loadAdvisoryCveCorrelation(client!, cveId!, { signal }),
    [client, cveId, retryNonce],
    {
      enabled: client !== undefined && cveId !== null,
      initialLoading: client !== undefined && cveId !== null,
      resetDataOnReload: true,
      fallbackError: "failed to load 6-stage CVE correlation",
    },
  );

  if (cveId === null) {
    return (
      <Panel title="6-stage CVE correlation unavailable">
        <p className="empty">
          Advisory <span className="mono">{id}</span> does not have a mapped CVE identifier yet.
          End-to-end 6-stage correlation (
          <span className="mono">GET /api/v0/security/cve/{"{cve_id}"}/correlation</span>) requires
          a canonical <span className="mono">CVE-YYYY-NNNN</span> identifier.
        </p>
      </Panel>
    );
  }

  if (client === undefined) {
    return (
      <Panel title="6-stage CVE correlation">
        <p className="empty">Connect to a live or demo API client to run CVE correlation.</p>
      </Panel>
    );
  }

  if (resource.loading && resource.data === null) {
    return (
      <div className="conn-state compact" role="status">
        <div className="conn-spinner" aria-hidden />
        <p>Correlating {cveId} across advisory, code, alerts, containers, cloud, and hosts…</p>
      </div>
    );
  }

  if (resource.error && resource.data === null) {
    return (
      <Panel title={`6-stage correlation (${cveId})`}>
        <div className="vuln-banner vuln-banner-warn" role="alert">
          <span>{resource.error}</span>
          <button type="button" className="btn-ghost" onClick={() => setRetryNonce((n) => n + 1)}>
            Retry
          </button>
        </div>
      </Panel>
    );
  }

  const data = resource.data;
  if (!data) {
    return (
      <Panel title={`6-stage correlation (${cveId})`}>
        <p className="empty">No correlation data returned for {cveId}.</p>
      </Panel>
    );
  }

  return (
    <div className="vuln-correlation" data-testid="vuln-correlation-tab">
      <div className="vuln-corr-header">
        <div className="vuln-corr-meta">
          <span className="mono">CVE target: {data.cveId}</span>
          <Badge tone={data.summary.correlatesCodeAndCloud ? "crit" : "neutral"}>
            {data.summary.correlatesCodeAndCloud
              ? "Code + Cloud overlap"
              : "No code + cloud overlap"}
          </Badge>
          {data.scoped ? <Badge tone="warn">Scoped token view</Badge> : null}
          {data.truth ? (
            <>
              <TruthChip level={uiTruth(data.truth.level)} />
              <FreshDot state={uiFresh(data.truth.freshness.state)} />
            </>
          ) : null}
        </div>
        <button type="button" className="btn-ghost" onClick={() => setRetryNonce((n) => n + 1)}>
          Refresh correlation
        </button>
      </div>

      <div className="vuln-corr-stats mt">
        <StatTile label="Code repos" value={data.summary.codeReposCount} color="var(--teal)" />
        <StatTile label="Alerts" value={data.summary.alertsCount} color="var(--ember)" />
        <StatTile
          label="Container images"
          value={data.summary.containerImagesCount}
          color="var(--teal)"
        />
        <StatTile label="SBOMs" value={data.summary.sbomAttachmentsCount} color="var(--teal)" />
        <StatTile
          label="Cloud findings"
          value={data.summary.cloudFindingsCount}
          color="var(--crit)"
          sub={
            data.summary.cloudAccounts.length > 0
              ? `${data.summary.cloudAccounts.length} account(s)`
              : "no accounts"
          }
        />
        <StatTile label="Toxic hosts" value={data.summary.toxicHostsCount} color="var(--crit)" />
      </div>

      <div className="vuln-corr-grid mt">
        <Panel title="1. Advisory metadata">
          {data.vulnerability ? (
            <div className="kv">
              <div>
                <span className="t-mut">Severity / CVSS</span>
                <span className="mono">
                  {data.vulnerability.severityLabel ?? "—"} · {data.vulnerability.cvssScore ?? "—"}
                </span>
              </div>
              <div>
                <span className="t-mut">Known exploited</span>
                <span>{data.vulnerability.knownExploited ? "Yes (KEV)" : "No"}</span>
              </div>
              <div>
                <span className="t-mut">Sources</span>
                <span className="mono">
                  {data.vulnerability.sources.length > 0
                    ? data.vulnerability.sources.join(", ")
                    : "—"}
                </span>
              </div>
              <div>
                <span className="t-mut">Fixed versions</span>
                <span className="mono">
                  {data.vulnerability.fixedVersions.length > 0
                    ? data.vulnerability.fixedVersions.join(", ")
                    : "—"}
                </span>
              </div>
            </div>
          ) : (
            <p className="empty">No advisory summary attached to this correlation bundle.</p>
          )}
        </Panel>

        <Panel title={`2. Code impact (${data.codeImpact.length})`}>
          {data.codeImpact.length === 0 ? (
            <p className="empty">No supply-chain code impact findings matched {data.cveId}.</p>
          ) : (
            <ul className="vuln-stage-list">
              {data.codeImpact.map((item) => (
                <li key={item.findingId} className="vuln-stage-item">
                  <div className="vuln-stage-item-head">
                    {item.repositoryId ? (
                      <Link
                        className="link-btn mono"
                        to={`/repositories/${encodeURIComponent(item.repositoryId)}/source`}
                      >
                        {item.repositoryName} ↗
                      </Link>
                    ) : (
                      <span className="mono">{item.repositoryName}</span>
                    )}
                    <Badge tone={item.impactStatus.startsWith("not_affected") ? "teal" : "crit"}>
                      {item.impactStatus}
                    </Badge>
                  </div>
                  <small className="mono t-mut">
                    {[
                      item.packageName,
                      item.observedVersion ? `v${item.observedVersion}` : null,
                      item.runtimeReachability,
                      item.priorityBucket,
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </small>
                </li>
              ))}
            </ul>
          )}
        </Panel>

        <Panel title={`3. Provider security alerts (${data.securityAlerts.length})`}>
          {data.securityAlerts.length === 0 ? (
            <p className="empty">No provider security alerts reconciled for {data.cveId}.</p>
          ) : (
            <ul className="vuln-stage-list">
              {data.securityAlerts.map((alert) => (
                <li key={alert.reconciliationId} className="vuln-stage-item">
                  <div className="vuln-stage-item-head">
                    <span className="mono">{alert.repositoryName ?? alert.reconciliationId}</span>
                    <Badge tone={alert.reconciliationStatus === "matched" ? "teal" : "warn"}>
                      {alert.reconciliationStatus ?? alert.providerState ?? "open"}
                    </Badge>
                  </div>
                  <small className="mono t-mut">
                    {[alert.provider, alert.packageName, alert.manifestPath, alert.severity]
                      .filter(Boolean)
                      .join(" · ")}
                  </small>
                </li>
              ))}
            </ul>
          )}
        </Panel>

        <Panel
          title={`4. Containers & SBOMs (${data.containersAndSboms.containerImages.length} images · ${data.containersAndSboms.sbomAttachments.length} SBOMs)`}
        >
          {data.containersAndSboms.containerImages.length === 0 &&
          data.containersAndSboms.sbomAttachments.length === 0 ? (
            <p className="empty">No verified container image identities or SBOM attachments.</p>
          ) : (
            <div className="vuln-stage-stack">
              {data.containersAndSboms.containerImages.map((img) => (
                <div key={img.identityId ?? img.digest} className="vuln-stage-item">
                  <div className="vuln-stage-item-head">
                    <span className="mono">{img.imageRef ?? img.digest}</span>
                    {img.outcome ? <Badge tone="teal">{img.outcome}</Badge> : null}
                  </div>
                  <small className="mono t-mut">
                    {[img.digest, img.sourceRevision].filter(Boolean).join(" · ")}
                  </small>
                </div>
              ))}
              {data.containersAndSboms.sbomAttachments.map((att) => (
                <div key={att.attachmentId} className="vuln-stage-item">
                  <div className="vuln-stage-item-head">
                    <span className="mono">{att.format ?? att.artifactKind ?? "SBOM"}</span>
                    <Badge tone={att.verificationStatus === "verified" ? "teal" : "warn"}>
                      {att.verificationStatus ?? att.attachmentStatus ?? "attached"}
                    </Badge>
                  </div>
                  <small className="mono t-mut">
                    {[
                      att.attachmentId,
                      att.componentCount !== null ? `${att.componentCount} components` : null,
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </small>
                </div>
              ))}
            </div>
          )}
        </Panel>

        <Panel title={`5. Cloud runtime findings (${data.cloudRuntime.length})`}>
          {data.cloudRuntime.length === 0 ? (
            <p className="empty">No active cloud runtime findings matched {data.cveId}.</p>
          ) : (
            <ul className="vuln-stage-list">
              {data.cloudRuntime.map((cf) => (
                <li key={cf.uid} className="vuln-stage-item">
                  <div className="vuln-stage-item-head">
                    <span>{cf.title ?? cf.findingType ?? cf.uid}</span>
                    {cf.severityLabel ? <Badge tone="crit">{cf.severityLabel}</Badge> : null}
                  </div>
                  <small className="mono t-mut">
                    {[
                      cf.sourceService ?? cf.provider,
                      cf.accountName ?? cf.accountId,
                      cf.region,
                      cf.affectedResourceIds.length > 0
                        ? `resources: ${cf.affectedResourceIds.join(", ")}`
                        : null,
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </small>
                </li>
              ))}
            </ul>
          )}
        </Panel>

        <Panel title={`6. Toxic host blast radius (${data.blastRadius.length})`}>
          {data.blastRadius.length === 0 ? (
            <p className="empty">No overlapping toxic combination hosts matched this CVE.</p>
          ) : (
            <ul className="vuln-stage-list">
              {data.blastRadius.map((host) => (
                <li key={host.findingUid} className="vuln-stage-item">
                  <div className="vuln-stage-item-head">
                    <span className="mono">{host.hostUid}</span>
                    <Badge tone="crit">
                      {host.riskScore !== null
                        ? `risk ${host.riskScore}`
                        : (host.severity ?? "high")}
                    </Badge>
                  </div>
                  <small className="t-mut">
                    {[host.title, host.ruleId, host.accountId, host.region]
                      .filter(Boolean)
                      .join(" · ")}
                  </small>
                </li>
              ))}
            </ul>
          )}
        </Panel>
      </div>

      <div className="mt">
        <Panel
          title={`Missing bridges (${data.missingBridges.length})`}
          sub="Explicitly surfaced absent cross-domain links — never fabricated"
        >
          {data.missingBridges.length === 0 ? (
            <p className="empty">All cross-domain correlation bridges were verified.</p>
          ) : (
            <ul className="vuln-stage-list">
              {data.missingBridges.map((bridge, idx) => (
                <li key={`${bridge.stage}-${bridge.code}-${idx}`} className="vuln-stage-item">
                  <div className="vuln-stage-item-head">
                    <strong className="mono">{bridge.stage}</strong>
                    <Badge tone="warn">{bridge.code}</Badge>
                  </div>
                  <p className="vuln-bridge-detail">{bridge.detail}</p>
                </li>
              ))}
            </ul>
          )}
        </Panel>
      </div>
    </div>
  );
}
