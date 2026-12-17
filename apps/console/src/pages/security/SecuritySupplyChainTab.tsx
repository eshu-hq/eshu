// pages/security/SecuritySupplyChainTab.tsx
// View 4: CVE & Supply-Chain Intelligence (4a), GitHub Dependabot Alerts (4b),
// and EOL Runtimes (4c) with live 6-stage CVE correlation drilldown.

import { useState } from "react";
import { Link, useNavigate } from "react-router";

import { SecurityEolRuntimesPanel } from "./SecurityEolRuntimesPanel";
import { handleRowKeyDown, severityPillClass } from "./SecurityTriageTab";
import type { EshuApiClient } from "../../api/client";
import {
  loadCveCorrelation,
  loadDependabotReconciliations,
  loadEolRuntimes,
  loadSupplyChainWorkspace,
} from "../../api/securityCommand";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface SecuritySupplyChainTabProps {
  readonly client: EshuApiClient | undefined;
  readonly initialCveId?: string;
  readonly initialSubTab?: "cve" | "dependabot" | "eol";
  readonly onInspectTriageCve?: (cveId: string) => void;
  readonly onInspectHost?: (hostId: string) => void;
}

type SupplySubTab = "cve" | "dependabot" | "eol";

export function SecuritySupplyChainTab({
  client,
  initialCveId,
  initialSubTab = "cve",
  onInspectTriageCve,
  onInspectHost,
}: SecuritySupplyChainTabProps): React.JSX.Element {
  const navigate = useNavigate();
  const [subTab, setSubTab] = useState<SupplySubTab>(initialSubTab);
  const [mode, setMode] = useState<"precise" | "comprehensive">("precise");
  const [ecosystemFilter, setEcosystemFilter] = useState<string>("");
  const [cveSearch, setCveSearch] = useState<string>(initialCveId ?? "");
  const [selectedCve, setSelectedCve] = useState<string>(initialCveId ?? "");
  const [depFilter, setDepFilter] = useState<"all" | "matched" | "unmatched">("all");
  const [depPkgFilter, setDepPkgFilter] = useState<string>("");

  // Load 4a CVE & Supply-Chain independently (never blocked on Dependabot or EOL).
  const {
    data: supply,
    loading: cveLoading,
    error: cveError,
  } = useAsyncResource(
    () => loadSupplyChainWorkspace(client!, mode, ecosystemFilter || undefined),
    [client, mode, ecosystemFilter, initialCveId],
    {
      enabled: Boolean(client),
      initialLoading: true,
      fallbackError: "Failed to load supply-chain posture.",
      onSuccess: (scRes) => {
        setSelectedCve(
          (cur) =>
            cur || initialCveId || scRes.kevFindings[0]?.cve_id || scRes.cves[0]?.cve_id || "",
        );
      },
    },
  );

  // Lazy-load 4b GitHub Dependabot Alerts when selected (cached via securityCommandCache).
  const {
    data: dependabot,
    loading: depLoading,
    loaded: depLoaded,
    error: depError,
  } = useAsyncResource(() => loadDependabotReconciliations(client!), [client], {
    enabled: Boolean(client && subTab === "dependabot"),
    fallbackError: "Failed to load Dependabot alerts.",
  });

  // Lazy-load 4c EOL Runtimes when selected (cached via securityCommandCache).
  const {
    data: loadedEol,
    loading: eolLoading,
    loaded: eolLoaded,
    error: eolError,
  } = useAsyncResource(() => loadEolRuntimes(client!), [client], {
    enabled: Boolean(client && subTab === "eol"),
    fallbackError: "Failed to load EOL runtimes.",
  });
  const eol = loadedEol ?? [];

  const loading =
    (subTab === "cve" && cveLoading) ||
    (subTab === "dependabot" && depLoading) ||
    (subTab === "eol" && eolLoading);
  const error = subTab === "cve" ? cveError : subTab === "dependabot" ? depError : eolError;

  const {
    data: correlation,
    loading: loadingCorr,
    error: corrError,
  } = useAsyncResource(() => loadCveCorrelation(client!, selectedCve), [client, selectedCve], {
    enabled: Boolean(client && selectedCve),
    resetDataOnReload: true,
    fallbackError: "Failed to load CVE correlation.",
  });

  const cves = (supply?.cves ?? []).filter((c) => {
    if (!cveSearch.trim()) return true;
    const needle = cveSearch.trim().toLowerCase();
    return [c.cve_id, c.package_name ?? "", c.ecosystem ?? ""]
      .join(" ")
      .toLowerCase()
      .includes(needle);
  });
  const maxEco = Math.max(1, ...(supply?.ecosystems.map((e) => e.count) ?? [1]));

  const depRows = (dependabot?.rows ?? []).filter((row) => {
    if (depFilter === "matched" && row.reconciliation_status !== "matched") return false;
    if (depFilter === "unmatched" && row.reconciliation_status === "matched") return false;
    if (
      depPkgFilter &&
      row.package_name.toLowerCase() !== depPkgFilter.toLowerCase() &&
      !row.cve_ids.some((c) => c.toLowerCase() === depPkgFilter.toLowerCase())
    ) {
      return false;
    }
    return true;
  });

  return (
    <div className="sec-page">
      {supply && supply.kevFindings.length > 0 ? (
        <div className="sec-banner sec-banner-crit" role="status">
          <div>
            <strong>CISA KEV Urgent Exposure ({supply.kevFindings.length} active):</strong>{" "}
            {supply.kevFindings.slice(0, 5).map((k) => (
              <button
                key={k.cve_id}
                type="button"
                className="sec-chip"
                style={{ marginLeft: 6 }}
                onClick={() => {
                  setSubTab("cve");
                  setSelectedCve(k.cve_id);
                }}
              >
                {k.cve_id} {k.package_name ? `(${k.package_name})` : ""}
              </button>
            ))}
          </div>
        </div>
      ) : null}

      <div className="sec-panel">
        <div className="sec-panel-hd">
          <div className="sec-subtabs" role="tablist" aria-label="Supply-chain views">
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "cve"}
              className={`sec-chip ${subTab === "cve" ? "active" : ""}`}
              onClick={() => setSubTab("cve")}
            >
              4a · CVE &amp; Supply-Chain ({supply?.cves.length ?? 0})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "dependabot"}
              className={`sec-chip ${subTab === "dependabot" ? "active" : ""}`}
              onClick={() => setSubTab("dependabot")}
            >
              4b · GitHub Dependabot Alerts{depLoaded && dependabot ? ` (${dependabot.open})` : ""}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "eol"}
              className={`sec-chip ${subTab === "eol" ? "active" : ""}`}
              onClick={() => setSubTab("eol")}
            >
              4c · EOL Runtimes
              {eolLoaded ? ` (${eol.filter((r) => r.eol_status === "eol").length} EOL)` : ""}
            </button>
          </div>

          {subTab === "cve" ? (
            <div className="sec-toolbar">
              <button
                type="button"
                className={`sec-chip ${mode === "precise" ? "active" : ""}`}
                onClick={() => setMode("precise")}
              >
                Precise (Verified)
              </button>
              <button
                type="button"
                className={`sec-chip ${mode === "comprehensive" ? "active" : ""}`}
                onClick={() => setMode("comprehensive")}
              >
                Comprehensive
              </button>
            </div>
          ) : null}
        </div>

        {error ? (
          <div className="sec-banner sec-banner-crit" role="alert">
            {error}
          </div>
        ) : null}

        {loading ? (
          <p className="sec-muted" role="status">
            Loading CVE, Dependabot, and EOL runtime posture…
          </p>
        ) : subTab === "cve" ? (
          <>
            {supply && supply.ecosystems.length > 0 ? (
              <div className="sec-box">
                <div className="sec-panel-hd">
                  <h4>Vulnerable Findings by Package Ecosystem (Click any ecosystem to filter)</h4>
                  {ecosystemFilter ? (
                    <button
                      type="button"
                      className="sec-chip"
                      onClick={() => setEcosystemFilter("")}
                    >
                      Ecosystem: {ecosystemFilter} ×
                    </button>
                  ) : null}
                </div>
                {supply.ecosystems.slice(0, 6).map((eco) => (
                  <button
                    key={eco.key}
                    type="button"
                    className={`sec-bar-row ${ecosystemFilter === eco.key ? "active" : ""}`}
                    onClick={() => setEcosystemFilter((cur) => (cur === eco.key ? "" : eco.key))}
                  >
                    <span className="mono" style={{ fontWeight: 600 }}>
                      {eco.label ?? eco.key}
                    </span>
                    <span className="sec-bar-track">
                      <span
                        className="sec-bar-fill"
                        style={{ width: `${Math.max(3, (eco.count / maxEco) * 100)}%` }}
                      />
                    </span>
                    <span className="mono sec-num">{eco.count.toLocaleString()}</span>
                  </button>
                ))}
              </div>
            ) : null}

            <div className="sec-toolbar">
              <input
                type="search"
                className="sec-input"
                aria-label="Filter CVEs"
                placeholder="Filter CVE ID, package, ecosystem…"
                value={cveSearch}
                onChange={(e) => setCveSearch(e.target.value)}
              />
            </div>

            <div className="sec-tbl-wrap">
              <table className="sec-tbl">
                <thead>
                  <tr>
                    <th>CVE</th>
                    <th>Severity</th>
                    <th>KEV</th>
                    <th>Package / Ecosystem</th>
                    <th className="sec-num">Findings</th>
                    <th>Detail</th>
                  </tr>
                </thead>
                <tbody>
                  {cves.slice(0, 60).map((c) => (
                    <tr
                      key={c.cve_id}
                      tabIndex={0}
                      aria-selected={selectedCve === c.cve_id}
                      className={selectedCve === c.cve_id ? "selected" : ""}
                      onClick={() => setSelectedCve(c.cve_id)}
                      onKeyDown={(e) => handleRowKeyDown(e, () => setSelectedCve(c.cve_id))}
                    >
                      <td className="mono" style={{ fontWeight: 700 }}>
                        {c.cve_id}
                      </td>
                      <td>
                        <span className={severityPillClass(c.severity)}>{c.severity}</span>
                      </td>
                      <td>
                        {c.kev ? (
                          <span className="sec-pill sec-pill-crit">CISA KEV</span>
                        ) : (
                          <span className="sec-muted">—</span>
                        )}
                      </td>
                      <td className="mono">
                        {c.package_name ?? "—"} {c.ecosystem ? `· ${c.ecosystem}` : ""}
                      </td>
                      <td className="mono sec-num">{c.count.toLocaleString()}</td>
                      <td>
                        <Link
                          className="sec-link"
                          to={`/vulnerabilities/${encodeURIComponent(c.cve_id)}`}
                          onClick={(e) => e.stopPropagation()}
                        >
                          Advisory page ↗
                        </Link>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>

            {/* 6-Stage CVE Correlation Panel */}
            {selectedCve ? (
              <div className="sec-drawer" aria-label="Six-stage CVE correlation">
                <div className="sec-panel-hd">
                  <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
                    <strong className="mono">6-Stage CVE Correlation · {selectedCve}</strong>
                    {correlation?.kev ? (
                      <span className="sec-pill sec-pill-crit">CISA KEV</span>
                    ) : null}
                  </div>
                  {loadingCorr ? (
                    <span className="sec-muted">Tracing correlation stages…</span>
                  ) : null}
                </div>
                {corrError ? (
                  <div className="sec-banner sec-banner-crit" role="alert">
                    <span>{corrError}</span>
                  </div>
                ) : correlation ? (
                  <>
                    <div className="sec-grid-3">
                      {correlation.stages.map((st, idx) => {
                        const handleStageClick = (): void => {
                          if (idx === 0) {
                            void navigate(
                              `/vulnerabilities/${encodeURIComponent(correlation.cve_id)}`,
                            );
                          } else if (idx === 1) {
                            void navigate(`/repositories`);
                          } else if (idx === 2) {
                            setDepPkgFilter(correlation.cve_id);
                            setSubTab("dependabot");
                          } else if (idx === 3) {
                            void navigate(`/images`);
                          } else if (idx === 4 && onInspectTriageCve) {
                            onInspectTriageCve(correlation.cve_id);
                          } else if (idx === 5 && onInspectHost && st.items[0]) {
                            onInspectHost(st.items[0]);
                          }
                        };
                        return (
                          <button
                            key={st.stage}
                            type="button"
                            className={`sec-box sec-box-btn ${st.status === "missing" ? "sec-box-not-observed" : ""}`}
                            onClick={handleStageClick}
                          >
                            <h4>
                              {st.stage} ({st.count}) →
                            </h4>
                            <div>{st.detail}</div>
                            {st.items.length > 0 ? (
                              <div className="mono sec-muted">{st.items.join(", ")}</div>
                            ) : null}
                          </button>
                        );
                      })}
                    </div>
                    {correlation.missing_bridges.length > 0 ? (
                      <div className="sec-banner sec-banner-warn">
                        <span>
                          <strong>Missing bridges:</strong>{" "}
                          <span className="mono">{correlation.missing_bridges.join(", ")}</span>
                        </span>
                      </div>
                    ) : null}
                  </>
                ) : null}
              </div>
            ) : null}
          </>
        ) : subTab === "dependabot" ? (
          <>
            <div className="sec-kpis">
              <button
                type="button"
                className={`sec-kpi sec-kpi-btn ${depFilter === "all" ? "active" : ""}`}
                onClick={() => setDepFilter("all")}
              >
                <span className="sec-kpi-lbl">Open Dependabot Alerts</span>
                <span className="sec-kpi-val">{(dependabot?.open ?? 0).toLocaleString()}</span>
                <span className="sec-kpi-sub">
                  Total tracked: {(dependabot?.total ?? 0).toLocaleString()}
                </span>
              </button>
              <button
                type="button"
                className={`sec-kpi sec-kpi-btn ${depFilter === "matched" ? "active" : ""}`}
                onClick={() => setDepFilter((cur) => (cur === "matched" ? "all" : "matched"))}
              >
                <span className="sec-kpi-lbl">Reconciled (Matched)</span>
                <span className="sec-kpi-val" style={{ color: "var(--low)" }}>
                  {(dependabot?.matched ?? 0).toLocaleString()}
                </span>
                <span className="sec-kpi-sub">Click to filter matched alerts</span>
              </button>
              <button
                type="button"
                className={`sec-kpi sec-kpi-btn ${depFilter === "unmatched" ? "active" : ""}`}
                onClick={() => setDepFilter((cur) => (cur === "unmatched" ? "all" : "unmatched"))}
              >
                <span className="sec-kpi-lbl">Unmatched / Provider-Only</span>
                <span className="sec-kpi-val" style={{ color: "var(--high)" }}>
                  {(dependabot?.unmatched ?? 0).toLocaleString()}
                </span>
                <span className="sec-kpi-sub">Click to isolate unmatched gaps</span>
              </button>
              <div className="sec-kpi">
                <span className="sec-kpi-lbl">Admitted Repositories</span>
                <span className="sec-kpi-val">
                  {(dependabot?.by_repo.length ?? 0).toLocaleString()}
                </span>
                <span className="sec-kpi-sub">Check View 6 for org-wide readback queue</span>
              </div>
            </div>

            {dependabot && dependabot.by_package.length > 0 ? (
              <div className="sec-box">
                <div className="sec-panel-hd">
                  <h4>Top Dependabot Packages (Click to filter)</h4>
                  {depPkgFilter ? (
                    <button type="button" className="sec-chip" onClick={() => setDepPkgFilter("")}>
                      Filter: {depPkgFilter} ×
                    </button>
                  ) : null}
                </div>
                <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
                  {dependabot.by_package.slice(0, 12).map((pkg) => {
                    const lbl = pkg.label ?? pkg.key;
                    return (
                      <button
                        key={pkg.key}
                        type="button"
                        className={`sec-chip mono ${depPkgFilter === lbl ? "active" : ""}`}
                        onClick={() => setDepPkgFilter((cur) => (cur === lbl ? "" : lbl))}
                      >
                        {lbl}: {pkg.count}
                      </button>
                    );
                  })}
                </div>
              </div>
            ) : null}

            <div className="sec-subtabs">
              {(["all", "matched", "unmatched"] as const).map((f) => (
                <button
                  key={f}
                  type="button"
                  className={`sec-chip ${depFilter === f ? "active" : ""}`}
                  onClick={() => setDepFilter(f)}
                >
                  {f === "all" ? `All (${dependabot?.rows.length ?? 0})` : f}
                </button>
              ))}
            </div>

            <div className="sec-tbl-wrap">
              <table className="sec-tbl">
                <thead>
                  <tr>
                    <th>Package</th>
                    <th>Repository</th>
                    <th>Severity</th>
                    <th>Status</th>
                    <th>CVEs / GHSAs</th>
                    <th>Manifest</th>
                  </tr>
                </thead>
                <tbody>
                  {depRows.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="sec-muted">
                        No Dependabot reconciliations match this filter.
                      </td>
                    </tr>
                  ) : (
                    depRows.slice(0, 100).map((row) => (
                      <tr key={row.reconciliation_id}>
                        <td className="mono" style={{ fontWeight: 700 }}>
                          {row.package_name}
                        </td>
                        <td className="mono">
                          {row.repository_id ? (
                            <Link
                              className="sec-link"
                              to={`/repositories/${encodeURIComponent(row.repository_id)}/source`}
                            >
                              {row.repository_slug}
                            </Link>
                          ) : (
                            row.repository_slug
                          )}
                        </td>
                        <td>
                          <span className={severityPillClass(row.severity)}>{row.severity}</span>
                        </td>
                        <td>
                          <span
                            className={`sec-pill ${
                              row.reconciliation_status === "matched"
                                ? "sec-pill-ok"
                                : "sec-pill-high"
                            }`}
                          >
                            {row.reconciliation_status}
                          </span>
                        </td>
                        <td className="mono">
                          {row.cve_ids.length > 0 ? (
                            <button
                              type="button"
                              className="sec-link"
                              onClick={() => {
                                setSubTab("cve");
                                setSelectedCve(row.cve_ids[0]);
                              }}
                            >
                              {row.cve_ids.join(", ")}
                            </button>
                          ) : (
                            row.ghsa_ids.join(", ") || "—"
                          )}
                        </td>
                        <td className="mono sec-muted">{row.manifest_path ?? "—"}</td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </>
        ) : (
          <SecurityEolRuntimesPanel rows={eol} />
        )}
      </div>
    </div>
  );
}
