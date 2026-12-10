// pages/VulnDetailPage.tsx
// Full-page CVE detail wired to GET /api/v0/supply-chain/vulnerabilities/{id}
// (#1435) with a centered affected-services graph. Affected services come from
// the live impact-findings rows in the console model. No fabricated fields:
// anything the advisory omits renders as "—".
import { useEffect, useMemo, useState } from "react";
import { Link, useParams } from "react-router";

import type { EshuApiClient } from "../api/client";
import {
  loadSupplyChainImpactPacket,
  type InvestigationPacketResult,
  type SupplyChainImpactPacketQuery,
} from "../api/investigationPacket";
import {
  affectedFromModel,
  affectedServicesGraph,
  detailFromModelRow,
  loadVulnerabilityDetail,
  loadVulnerabilityImpactFindings,
  sanitizeExternalHttpUrl,
} from "../api/vulnerability";
import type { VulnDetail, VulnImpactFindingRow } from "../api/vulnerability";
import { Panel, StatTile, Badge } from "../components/atoms";
import { GraphCanvas } from "../components/GraphCanvas";
import { InvestigationEvidencePacketReader } from "../components/InvestigationEvidencePacketReader";
import { SEVERITY_COLOR } from "../console/types";
import type { ConsoleModel, Severity } from "../console/types";

const sevColor = (s: string): string =>
  SEVERITY_COLOR[(s as Severity) in SEVERITY_COLOR ? (s as Severity) : "medium"];

function formatOrdinal(n: number): string {
  const mod100 = n % 100;
  if (mod100 >= 11 && mod100 <= 13) return `${n}th`;
  switch (n % 10) {
    case 1:
      return `${n}st`;
    case 2:
      return `${n}nd`;
    case 3:
      return `${n}rd`;
    default:
      return `${n}th`;
  }
}

function cweHref(cwe: string): string | null {
  const match = cwe.match(/CWE-(\d+)/i);
  return match ? `https://cwe.mitre.org/data/definitions/${match[1]}.html` : null;
}

export function VulnDetailPage({
  model,
  client,
}: {
  readonly model: ConsoleModel;
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const { id = "" } = useParams<{ id: string }>();
  const [detail, setDetail] = useState<VulnDetail | null>(null);
  const [impactFindings, setImpactFindings] = useState<readonly VulnImpactFindingRow[]>([]);
  const [impactFilter, setImpactFilter] = useState<"vulnerable" | "all">("vulnerable");
  const [pkgFilter, setPkgFilter] = useState<string>("");
  const [packet, setPacket] = useState<InvestigationPacketResult | null>(null);
  const [packetError, setPacketError] = useState("");
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setDetail(null);
    setImpactFindings([]);
    setImpactFilter("vulnerable");
    setPkgFilter("");
    setPacket(null);
    setPacketError("");
    if (!client) {
      setLoading(false);
      return;
    }
    void Promise.all([
      loadVulnerabilityDetail(client, id),
      loadVulnerabilityImpactFindings(client, id),
    ]).then(([d, findings]) => {
      if (!cancelled) {
        setDetail(d);
        setImpactFindings(findings);
        setLoading(false);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [client, id]);

  // Fall back to the list row when extended advisory evidence is unavailable.
  // The list row is source-backed by impact findings, not a fabricated advisory.
  const fallback = useMemo(
    () =>
      detail?.provenance === "unavailable" || detail?.provenance === "empty"
        ? detailFromModelRow(id, model.vulnerabilities)
        : null,
    [detail, id, model.vulnerabilities],
  );
  const effective = useMemo(
    () => (detail?.provenance === "live" ? detail : (fallback ?? detail)),
    [detail, fallback],
  );
  const packetQuery = useMemo(
    () => supplyChainPacketQueryFromDetail(id, effective),
    [effective, id],
  );

  useEffect(() => {
    let cancelled = false;
    setPacket(null);
    setPacketError("");
    if (!client || !packetQuery)
      return () => {
        cancelled = true;
      };
    void loadSupplyChainImpactPacket(client, packetQuery)
      .then((result) => {
        if (!cancelled) setPacket(result);
      })
      .catch((err: unknown) => {
        if (!cancelled)
          setPacketError(err instanceof Error ? err.message : "failed to load impact packet");
      });
    return () => {
      cancelled = true;
    };
  }, [client, packetQuery]);

  const liveServices = useMemo(
    () => [
      ...new Set(
        impactFindings
          .filter((f) => f.impactStatus !== "not_affected_known_fixed")
          .map((f) => f.serviceName)
          .filter((s): s is string => Boolean(s)),
      ),
    ],
    [impactFindings],
  );
  const services = useMemo(
    () => [...new Set([...affectedFromModel(id, model.vulnerabilities), ...liveServices])],
    [id, liveServices, model.vulnerabilities],
  );
  const vulnerableFindings = useMemo(
    () => impactFindings.filter((f) => f.impactStatus !== "not_affected_known_fixed"),
    [impactFindings],
  );
  const patchedFindings = useMemo(
    () => impactFindings.filter((f) => f.impactStatus === "not_affected_known_fixed"),
    [impactFindings],
  );
  const visibleImpactFindings = (
    impactFilter === "vulnerable" ? vulnerableFindings : impactFindings
  ).filter((f) => {
    if (!pkgFilter) return true;
    const needle = pkgFilter.toLowerCase();
    return (
      f.packageName.toLowerCase().includes(needle) || needle.includes(f.packageName.toLowerCase())
    );
  });
  const graph = affectedServicesGraph(id, services);

  return (
    <div className="page">
      <div className="page-intro">
        <div className="row" style={{ gap: 12, flexWrap: "wrap" }}>
          <Link to="/vulnerabilities" className="link-btn">
            ← Vulnerabilities
          </Link>
          <Link
            to={`/security?tab=supply-chain&cve=${encodeURIComponent(id)}`}
            className="link-btn"
          >
            Trace 6-stage correlation in Security Command →
          </Link>
        </div>
        <h2 style={{ marginTop: 8 }}>{id}</h2>
        <p>
          Advisory detail from{" "}
          <span className="mono">GET /api/v0/supply-chain/vulnerabilities/{"{id}"}</span>, with
          affected services joined from impact findings.
        </p>
      </div>

      {loading ? (
        <div className="conn-state">
          <div className="conn-spinner" aria-hidden />
          <p>Loading advisory…</p>
        </div>
      ) : !effective ||
        effective.provenance === "unavailable" ||
        effective.provenance === "empty" ? (
        <div className="conn-state">
          <h2>Advisory unavailable</h2>
          <p>
            The vulnerability detail API did not return this advisory. It requires the
            vulnerability-intelligence collector and a live connection.
          </p>
        </div>
      ) : (
        <>
          {effective.provenance === "derived" ? (
            <p className="t-mut" style={{ marginBottom: 12, fontSize: ".82rem" }}>
              Extended advisory evidence (EPSS, CVSS vector, CWEs, references) is unavailable from{" "}
              <span className="mono">GET /api/v0/supply-chain/vulnerabilities/{"{id}"}</span>.
              Showing reachable impact facts from{" "}
              <span className="mono">GET /api/v0/supply-chain/impact/findings</span> until issue
              #2217 proves the vulnerability-intelligence collector runtime path.
            </p>
          ) : null}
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
              sub={
                effective.epssPercentile !== null
                  ? `${formatOrdinal(Math.round(effective.epssPercentile * 100))} percentile · exploit probability`
                  : "exploit probability"
              }
            />
            <StatTile
              label="Fix"
              value={effective.fixedVersion ?? "—"}
              color={effective.fixedVersion ? "var(--teal)" : "var(--crit)"}
              sub={effective.fixedVersion ? "patch available" : "no fixed version"}
            />
          </div>

          <div
            className="grid mt"
            style={{ gridTemplateColumns: "minmax(0,1fr) minmax(0,2fr)", gap: "var(--gap)" }}
          >
            <div className="grid" style={{ gap: "var(--gap)", alignContent: "start" }}>
              <Panel title="Identity">
                <div className="kv">
                  <div>
                    <span className="t-mut">Canonical</span>
                    <span className="mono">{effective.canonicalId}</span>
                  </div>
                  <div>
                    <span className="t-mut">CVE</span>
                    <span
                      className="mono"
                      style={{
                        display: "flex",
                        gap: 6,
                        flexWrap: "wrap",
                        justifyContent: "flex-end",
                      }}
                    >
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
                    <span
                      className="mono"
                      style={{
                        display: "flex",
                        gap: 6,
                        flexWrap: "wrap",
                        justifyContent: "flex-end",
                      }}
                    >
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
                    <span className="t-mut">CWE</span>
                    <span
                      className="mono"
                      style={{
                        display: "flex",
                        gap: 6,
                        flexWrap: "wrap",
                        justifyContent: "flex-end",
                      }}
                    >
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
                </div>
              </Panel>
              <Panel title={`Affected packages (${effective.packages.length})`}>
                {effective.packages.length === 0 ? (
                  <p className="empty">No affected packages reported.</p>
                ) : (
                  <ul className="plain-list">
                    {effective.packages.map((p, i) => {
                      const activePkg = pkgFilter === p.name;
                      return (
                        <li
                          key={`${p.name}-${i}`}
                          className="row"
                          style={{
                            justifyContent: "space-between",
                            alignItems: "flex-start",
                            gap: 8,
                            flexWrap: "wrap",
                          }}
                        >
                          <button
                            type="button"
                            className="link-btn mono"
                            style={{
                              fontSize: ".78rem",
                              overflowWrap: "anywhere",
                              textAlign: "left",
                              fontWeight: activePkg ? 700 : 500,
                            }}
                            title="Click to filter affected repositories by this package"
                            onClick={() => setPkgFilter((cur) => (cur === p.name ? "" : p.name))}
                          >
                            {p.name}
                          </button>
                          {p.fixedVersions && p.fixedVersions.length > 0 ? (
                            <div
                              style={{
                                display: "flex",
                                flexWrap: "wrap",
                                gap: 4,
                                justifyContent: "flex-end",
                              }}
                            >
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
                        </li>
                      );
                    })}
                  </ul>
                )}
              </Panel>
              {effective.references.length > 0 ? (
                <Panel title="References">
                  <ul className="plain-list">
                    {effective.references
                      .map((r) => sanitizeExternalHttpUrl(r))
                      .filter((r): r is string => r !== null)
                      .slice(0, 8)
                      .map((r) => (
                        <li key={r}>
                          <a
                            className="link-btn mono"
                            style={{ fontSize: ".74rem" }}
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

            <Panel
              className="flush"
              title="Affected repositories & services"
              sub={`${vulnerableFindings.length} vulnerable · ${patchedFindings.length} patched · ${services.length} services`}
            >
              {services.length > 0 ? (
                <GraphCanvas graph={graph} layout="radial" height={320} />
              ) : null}
              {impactFindings.length === 0 && services.length === 0 ? (
                <p className="empty" style={{ padding: 20 }}>
                  No affected repositories or services joined from impact findings for this
                  advisory.
                </p>
              ) : impactFindings.length > 0 ? (
                <div style={{ padding: 14 }}>
                  <div
                    className="row"
                    style={{
                      gap: 8,
                      marginBottom: 12,
                      flexWrap: "wrap",
                      justifyContent: "space-between",
                    }}
                  >
                    <div className="row" style={{ gap: 6 }}>
                      <button
                        type="button"
                        className={`link-btn ${impactFilter === "vulnerable" ? "active" : ""}`}
                        onClick={() => setImpactFilter("vulnerable")}
                      >
                        Vulnerable ({vulnerableFindings.length})
                      </button>
                      <button
                        type="button"
                        className={`link-btn ${impactFilter === "all" ? "active" : ""}`}
                        onClick={() => setImpactFilter("all")}
                      >
                        All findings ({impactFindings.length})
                      </button>
                      {pkgFilter ? (
                        <button type="button" className="link-btn" onClick={() => setPkgFilter("")}>
                          Package: {pkgFilter} ×
                        </button>
                      ) : null}
                    </div>
                  </div>
                  {visibleImpactFindings.length === 0 ? (
                    <p className="t-mut" style={{ fontSize: ".82rem" }}>
                      {pkgFilter
                        ? `No ${impactFilter === "vulnerable" ? "vulnerable " : ""}repository instances match package "${pkgFilter}". Clear the package filter or switch to "All findings" to inspect other rows.`
                        : impactFilter === "vulnerable" && patchedFindings.length > 0
                          ? `All ${patchedFindings.length} scanned repository instances in this page are already on a fixed version. Switch to "All findings" to inspect patched repos.`
                          : "No repository instances match the active filters."}
                    </p>
                  ) : (
                    <div style={{ overflowX: "auto" }}>
                      <table className="tbl" style={{ width: "100%" }}>
                        <thead>
                          <tr>
                            <th>Repository</th>
                            <th>Installed</th>
                            <th>Status</th>
                            <th>Priority</th>
                          </tr>
                        </thead>
                        <tbody>
                          {visibleImpactFindings.slice(0, 40).map((f) => (
                            <tr key={f.findingId}>
                              <td className="mono" style={{ fontSize: ".78rem" }}>
                                {f.repositoryId ? (
                                  <Link
                                    className="link-btn"
                                    to={`/repositories/${encodeURIComponent(f.repositoryId)}/source`}
                                  >
                                    {f.repositoryName} ↗
                                  </Link>
                                ) : (
                                  f.repositoryName
                                )}
                              </td>
                              <td className="mono" style={{ fontSize: ".78rem" }}>
                                {f.observedVersion ?? "—"}
                              </td>
                              <td>
                                <Badge
                                  tone={
                                    f.impactStatus === "not_affected_known_fixed"
                                      ? "teal"
                                      : f.impactStatus === "affected_exact"
                                        ? "crit"
                                        : "warn"
                                  }
                                >
                                  {f.impactStatus}
                                </Badge>
                              </td>
                              <td className="mono" style={{ fontSize: ".78rem" }}>
                                {f.priorityBucket ?? "—"}
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  )}
                </div>
              ) : null}
            </Panel>
          </div>
          <div className="mt">
            {packet ? <InvestigationEvidencePacketReader packet={packet.packet} /> : null}
            {!packet && packetError ? <p className="src-err">{packetError}</p> : null}
          </div>
        </>
      )}
    </div>
  );
}

function supplyChainPacketQueryFromDetail(
  id: string,
  detail: VulnDetail | null,
): SupplyChainImpactPacketQuery | null {
  if (!detail || detail.provenance === "unavailable" || detail.provenance === "empty") return null;
  const packageId = detail.packages.find((pkg) => pkg.name.trim().length > 0)?.name.trim();
  if (!packageId) return null;
  const base = /^CVE-/i.test(id) ? { cveId: id } : { advisoryId: id };
  return { ...base, maxSourceFacts: 50, packageId };
}
