// pages/vuln/VulnOverviewTab.tsx
// Tab 1 (Overview & impact) of the Vulnerability Detail Workbench.
// Renders alerts, KPI stat tiles, identity/packages/references rail, paged
// impact findings, and the supply-chain investigation evidence packet reader.

import { useMemo, useState } from "react";

import { VulnAlertsBanner } from "./VulnAlertsBanner";
import { VulnImpactFindingsPanel } from "./VulnImpactFindingsPanel";
import { cweHref, formatOrdinal } from "./vulnTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadSupplyChainImpactPacket,
  type InvestigationPacketResult,
  type SupplyChainImpactPacketQuery,
} from "../../api/investigationPacket";
import { sanitizeExternalHttpUrl, type VulnDetail } from "../../api/vulnerability";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { InvestigationEvidencePacketReader } from "../../components/InvestigationEvidencePacketReader";
import { SEVERITY_COLOR, type Severity, type VulnRow } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

const sevColor = (s: string): string =>
  SEVERITY_COLOR[(s as Severity) in SEVERITY_COLOR ? (s as Severity) : "medium"];

function buildPacketQuery(
  id: string,
  detail: VulnDetail,
  selectedPackage: string,
): SupplyChainImpactPacketQuery | null {
  if (detail.provenance === "unavailable" || detail.provenance === "empty") return null;
  const firstPkg = detail.packages.find((pkg) => (pkg.packageId ?? pkg.name).trim().length > 0);
  const packageId =
    selectedPackage.trim() || (firstPkg ? (firstPkg.packageId ?? firstPkg.name).trim() : "");
  if (!packageId) return null;
  const base = /^CVE-/i.test(id) ? { cveId: id } : { advisoryId: id };
  return { ...base, maxSourceFacts: 50, packageId };
}

export default function VulnOverviewTab({
  id,
  effective,
  detailError,
  onRetryDetail,
  client,
  vulnerabilities,
}: {
  readonly id: string;
  readonly effective: VulnDetail;
  readonly detailError: string | null;
  readonly onRetryDetail: () => void;
  readonly client?: EshuApiClient;
  readonly vulnerabilities: readonly VulnRow[];
}): React.JSX.Element {
  const [pkgState, setPkgState] = useState<{ readonly id: string; readonly value: string }>({
    id,
    value: "",
  });
  if (pkgState.id !== id) setPkgState({ id, value: "" });
  const pkgFilter = pkgState.id === id ? pkgState.value : "";

  const [packetPkgState, setPacketPkgState] = useState<{
    readonly id: string;
    readonly value: string;
  }>({ id, value: "" });
  if (packetPkgState.id !== id) setPacketPkgState({ id, value: "" });
  const chosenPacketPkg = packetPkgState.id === id ? packetPkgState.value : "";

  const [packetRetryNonce, setPacketRetryNonce] = useState(0);

  const packetQuery = useMemo(
    () => buildPacketQuery(id, effective, chosenPacketPkg),
    [id, effective, chosenPacketPkg],
  );
  const packetKey = packetQuery
    ? `${packetQuery.cveId ?? ""}|${packetQuery.advisoryId ?? ""}|${packetQuery.packageId ?? ""}|${packetRetryNonce}`
    : "";

  const packetResource = useAsyncResource<InvestigationPacketResult>(
    (signal) => loadSupplyChainImpactPacket(client!, packetQuery!, { signal }),
    [client, packetKey],
    {
      enabled: client !== undefined && packetQuery !== null,
      initialLoading: false,
      resetDataOnReload: true,
      fallbackError: "failed to load supply-chain impact packet",
    },
  );

  const epssSub = [
    effective.epssPercentile !== null
      ? `${formatOrdinal(Math.round(effective.epssPercentile * 100))} percentile`
      : null,
    effective.epssScoreDate ? `scored ${effective.epssScoreDate}` : null,
    "exploit probability",
  ]
    .filter(Boolean)
    .join(" · ");

  const safeRefs = effective.references
    .map((r) => sanitizeExternalHttpUrl(r))
    .filter((r): r is string => r !== null);

  return (
    <div className="vuln-overview">
      <VulnAlertsBanner
        detail={effective}
        detailError={detailError}
        onRetryDetail={onRetryDetail}
      />

      <div className="grid g-4">
        <StatTile
          label="Severity"
          value={effective.severity}
          color={sevColor(effective.severity)}
          sub={effective.kev ? "KEV-listed" : "not on KEV"}
        />
        <StatTile
          label="CVSS"
          value={effective.cvss ?? "—"}
          color="var(--crit)"
          sub={effective.cvssVector ?? "no vector"}
        />
        <StatTile
          label="EPSS"
          value={
            effective.epss !== null
              ? effective.epss * 100 < 1
                ? `${(effective.epss * 100).toFixed(2)}%`
                : `${(effective.epss * 100).toFixed(0)}%`
              : "—"
          }
          color="var(--ember)"
          sub={epssSub}
        />
        <StatTile
          label="Fix"
          value={effective.fixedVersion ?? "—"}
          color={effective.fixedVersion ? "var(--teal)" : "var(--crit)"}
          sub={effective.fixedVersion ? "patch available" : "no fixed version"}
        />
      </div>

      <div className="vuln-workbench-grid mt">
        <div className="vuln-rail">
          <Panel title="Identity">
            <div className="kv">
              <div>
                <span className="t-mut">Canonical</span>
                <span className="mono">{effective.canonicalId}</span>
              </div>
              <div>
                <span className="t-mut">CVE</span>
                <span className="mono vuln-id-links">
                  {effective.cveIds.length > 0
                    ? effective.cveIds.map((cve) => (
                        <a
                          key={cve}
                          className="link-btn"
                          href={`https://nvd.nist.gov/vuln/detail/${encodeURIComponent(cve)}`}
                          target="_blank"
                          rel="noreferrer"
                        >
                          {cve} ↗
                        </a>
                      ))
                    : "—"}
                </span>
              </div>
              <div>
                <span className="t-mut">GHSA</span>
                <span className="mono vuln-id-links">
                  {effective.ghsaIds.length > 0
                    ? effective.ghsaIds.map((ghsa) => (
                        <a
                          key={ghsa}
                          className="link-btn"
                          href={`https://github.com/advisories/${encodeURIComponent(ghsa)}`}
                          target="_blank"
                          rel="noreferrer"
                        >
                          {ghsa} ↗
                        </a>
                      ))
                    : "—"}
                </span>
              </div>
              <div>
                <span className="t-mut">OSV</span>
                <span className="mono vuln-id-links">
                  {effective.osvIds.length > 0
                    ? effective.osvIds.map((osv) => (
                        <a
                          key={osv}
                          className="link-btn"
                          href={`https://osv.dev/vulnerability/${encodeURIComponent(osv)}`}
                          target="_blank"
                          rel="noreferrer"
                        >
                          {osv} ↗
                        </a>
                      ))
                    : "—"}
                </span>
              </div>
              <div>
                <span className="t-mut">CWE</span>
                <span className="mono vuln-id-links">
                  {effective.cwes.length > 0
                    ? effective.cwes.map((cwe) => {
                        const href = cweHref(cwe);
                        return href ? (
                          <a
                            key={cwe}
                            className="link-btn"
                            href={href}
                            target="_blank"
                            rel="noreferrer"
                          >
                            {cwe} ↗
                          </a>
                        ) : (
                          <span key={cwe}>{cwe}</span>
                        );
                      })
                    : "—"}
                </span>
              </div>
              {effective.sourceFreshness || effective.sourceConfidence ? (
                <div>
                  <span className="t-mut">Freshness / Confidence</span>
                  <span className="mono">
                    {[effective.sourceFreshness, effective.sourceConfidence]
                      .filter(Boolean)
                      .join(" · ")}
                  </span>
                </div>
              ) : null}
              {effective.latestObservedAt ? (
                <div>
                  <span className="t-mut">Latest observed</span>
                  <span className="mono">{effective.latestObservedAt}</span>
                </div>
              ) : null}
            </div>
          </Panel>

          <Panel
            title={`Affected packages (${effective.packages.length}${
              effective.truncation.affectedPackagesTruncated &&
              effective.truncation.affectedPackageCount !== null
                ? ` of ${effective.truncation.affectedPackageCount}`
                : ""
            })`}
          >
            {effective.packages.length === 0 ? (
              <p className="empty">No affected packages reported.</p>
            ) : (
              <ul className="plain-list vuln-pkg-list">
                {effective.packages.map((p, i) => {
                  const pkgKey = p.packageId ?? p.name;
                  const activePkg = pkgFilter === pkgKey;
                  return (
                    <li key={`${pkgKey}-${i}`} className="vuln-pkg-item">
                      <div className="vuln-pkg-head">
                        <button
                          type="button"
                          aria-pressed={activePkg}
                          className={`link-btn mono vuln-pkg-btn${activePkg ? " active" : ""}`}
                          title="Click to filter affected repositories by this package"
                          onClick={() => setPkgState({ id, value: activePkg ? "" : pkgKey })}
                        >
                          {p.name}
                        </button>
                        {p.fixedVersions && p.fixedVersions.length > 0 ? (
                          <div className="vuln-fix-badges">
                            {p.fixedVersions.map((fv) => (
                              <Badge key={fv} tone="teal">
                                {fv}
                              </Badge>
                            ))}
                          </div>
                        ) : p.fixedVersion ? (
                          <Badge tone="teal">{p.fixedVersion}</Badge>
                        ) : (
                          <Badge tone="crit">none</Badge>
                        )}
                      </div>
                      {p.ecosystem || p.affectedRange ? (
                        <div className="vuln-pkg-meta mono">
                          {p.ecosystem ? <Badge tone="neutral">{p.ecosystem}</Badge> : null}
                          {p.affectedRange ? (
                            <span className="t-mut">{p.affectedRange}</span>
                          ) : null}
                        </div>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            )}
          </Panel>

          {safeRefs.length > 0 ? (
            <Panel
              title={`References (${safeRefs.length}${
                effective.truncation.referencesTruncated &&
                effective.truncation.referenceCount !== null
                  ? ` of ${effective.truncation.referenceCount}`
                  : ""
              })`}
            >
              <ul className="plain-list vuln-ref-list">
                {safeRefs.slice(0, 12).map((r) => (
                  <li key={r}>
                    <a
                      className="link-btn mono vuln-ref-link"
                      href={r}
                      target="_blank"
                      rel="noreferrer"
                    >
                      {r}
                    </a>
                  </li>
                ))}
              </ul>
            </Panel>
          ) : null}
        </div>

        <VulnImpactFindingsPanel
          id={id}
          client={client}
          vulnerabilities={vulnerabilities}
          pkgFilter={pkgFilter}
          onClearPkgFilter={() => setPkgState({ id, value: "" })}
        />
      </div>

      <div className="mt vuln-packet-section">
        {effective.packages.length > 1 ? (
          <div className="vuln-packet-picker">
            <label htmlFor="vuln-packet-pkg">
              <span>Evidence packet package scope</span>
              <select
                id="vuln-packet-pkg"
                className="popover-input mono"
                value={packetQuery?.packageId ?? ""}
                onChange={(e) => setPacketPkgState({ id, value: e.target.value })}
              >
                {effective.packages.map((pkg) => {
                  const value = pkg.packageId ?? pkg.name;
                  return (
                    <option key={value} value={value}>
                      {pkg.name}
                    </option>
                  );
                })}
              </select>
            </label>
          </div>
        ) : null}
        {packetResource.data ? (
          <InvestigationEvidencePacketReader packet={packetResource.data.packet} />
        ) : null}
        {!packetResource.data && packetResource.error ? (
          <div className="vuln-banner vuln-banner-warn" role="alert">
            <span>{packetResource.error}</span>
            <button
              type="button"
              className="btn-ghost"
              onClick={() => setPacketRetryNonce((n) => n + 1)}
            >
              Retry
            </button>
          </div>
        ) : null}
      </div>
    </div>
  );
}
