// pages/security/SecurityRemediationTab.tsx
// View 3: Remediation Tracker & Workbook Companion — By Resource, Summary by
// Account, Top Ranked Actions, 5-hop Code-to-Cloud drilldown, and .xlsx/.csv export.

import { useState } from "react";
import { Link } from "react-router";

import { handleRowKeyDown, severityPillClass } from "./SecurityTriageTab";
import type { EshuApiClient } from "../../api/client";
import { loadRemediationWorkspace } from "../../api/securityCommand";
import {
  buildRemediationWorkbookSheets,
  buildXlsxBytes,
  formatCsv,
  triggerBlobDownload,
} from "../../api/securityWorkbookExport";
import { formatAccountDisplay, formatResourceIdentity } from "../../console/identityFormat";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface SecurityRemediationTabProps {
  readonly client: EshuApiClient | undefined;
  readonly initialAccount?: string;
  readonly onInspectHost: (hostId: string) => void;
}

type WorkbookSubTab = "by-resource" | "by-account" | "actions";

export function SecurityRemediationTab({
  client,
  initialAccount,
  onInspectHost,
}: SecurityRemediationTabProps): React.JSX.Element {
  const [subTab, setSubTab] = useState<WorkbookSubTab>("by-resource");
  const [accountFilter, setAccountFilter] = useState<string>(initialAccount ?? "all");
  const [search, setSearch] = useState<string>("");
  const [selectedResourceId, setSelectedResourceId] = useState<string>("");
  const [exportNotice, setExportNotice] = useState<string>("");

  const { data, loading, error } = useAsyncResource(
    () => loadRemediationWorkspace(client!),
    [client],
    {
      enabled: Boolean(client),
      initialLoading: true,
      fallbackError: "Failed to load remediation tracker.",
      onSuccess: (res) => {
        setSelectedResourceId((cur) => cur || res.resources[0]?.resource_id || "");
      },
    },
  );

  const resources = (data?.resources ?? []).filter((r) => {
    if (accountFilter !== "all" && r.account_id !== accountFilter) return false;
    if (!search.trim()) return true;
    const needle = search.trim().toLowerCase();
    return [
      r.resource_name,
      r.resource_id,
      r.resource_type,
      r.account_id,
      r.account_name ?? "",
      r.owning_repo_slug ?? "",
      r.effective_owner ?? "",
    ]
      .join(" ")
      .toLowerCase()
      .includes(needle);
  });

  const accounts = data?.summary.by_account ?? [];
  const actions = data?.actions ?? [];
  const cappedAccounts = accounts.filter((a) => a.collector_cap_reached).length;
  const selectedResource =
    resources.find((r) => r.resource_id === selectedResourceId) ?? resources[0];

  function handleExportXlsx(): void {
    const sheets = buildRemediationWorkbookSheets(accounts, resources, actions);
    const bytes = buildXlsxBytes(sheets);
    const stamp = new Date().toISOString().slice(0, 10).replace(/-/g, "");
    triggerBlobDownload(
      bytes,
      "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
      `eshu-security-remediation-${stamp}.xlsx`,
    );
    setExportNotice(
      `Exported 3-sheet workbook (${resources.length} resources, ${actions.length} actions).`,
    );
  }

  function handleExportCsv(): void {
    const sheets = buildRemediationWorkbookSheets(accounts, resources, actions);
    const activeSheet =
      subTab === "by-account" ? sheets[0] : subTab === "actions" ? sheets[2] : sheets[1];
    const csv = formatCsv(activeSheet.headers, activeSheet.rows);
    const stamp = new Date().toISOString().slice(0, 10).replace(/-/g, "");
    triggerBlobDownload(csv, "text/csv;charset=utf-8", `eshu-security-${subTab}-${stamp}.csv`);
    setExportNotice(`Exported ${activeSheet.name} CSV (${activeSheet.rows.length} rows).`);
  }

  return (
    <div className="sec-page">
      {cappedAccounts > 0 ? (
        <div className="sec-banner sec-banner-warn" role="status">
          <span>
            <strong>Inspector2 500-finding/account collector cap active:</strong> {cappedAccounts}{" "}
            account{cappedAccounts === 1 ? "" : "s"} reached the 500-finding cap (marked{" "}
            <span className="mono">500+</span>). Treat capped counts as lower bounds until
            pagination widens.
          </span>
        </div>
      ) : null}

      <div className="sec-panel">
        <div className="sec-panel-hd">
          <div className="sec-subtabs" role="tablist" aria-label="Remediation workbook sheets">
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "by-resource"}
              className={`sec-chip ${subTab === "by-resource" ? "active" : ""}`}
              onClick={() => setSubTab("by-resource")}
            >
              By Resource ({resources.length})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "by-account"}
              className={`sec-chip ${subTab === "by-account" ? "active" : ""}`}
              onClick={() => setSubTab("by-account")}
            >
              Summary by Account ({accounts.length})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "actions"}
              className={`sec-chip ${subTab === "actions" ? "active" : ""}`}
              onClick={() => setSubTab("actions")}
            >
              Top Ranked Actions ({actions.length})
            </button>
          </div>

          <div className="sec-toolbar">
            <button type="button" className="sec-btn sec-btn-primary" onClick={handleExportXlsx}>
              Export .xlsx (3 Sheets)
            </button>
            <button type="button" className="sec-btn" onClick={handleExportCsv}>
              Export .csv
            </button>
          </div>
        </div>

        {exportNotice ? (
          <div className="sec-muted" role="status">
            {exportNotice}
          </div>
        ) : null}

        {error ? (
          <div className="sec-banner sec-banner-crit" role="alert">
            {error}
          </div>
        ) : null}

        {loading ? (
          <p className="sec-muted" role="status">
            Loading remediation tracker…
          </p>
        ) : subTab === "by-resource" ? (
          <>
            <div className="sec-toolbar">
              <input
                type="search"
                className="sec-input"
                aria-label="Filter remediation resources"
                placeholder="Filter resource, repo, owner, account…"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
              {accountFilter !== "all" ? (
                <button type="button" className="sec-chip" onClick={() => setAccountFilter("all")}>
                  Account: {accountFilter} ×
                </button>
              ) : null}
              {data?.synthesizedFallback ? (
                <span className="sec-pill sec-pill-info">
                  Live findings rollup (server-side remediation API adds full IaC hydration)
                </span>
              ) : null}
            </div>

            {selectedResource ? (
              <div className="sec-drawer" aria-label="Resource code-to-cloud provenance">
                <div className="sec-panel-hd">
                  <div>
                    <strong>
                      {
                        formatResourceIdentity({
                          id: selectedResource.resource_id,
                          name: selectedResource.resource_name,
                        }).primary
                      }
                    </strong>{" "}
                    {formatResourceIdentity({
                      id: selectedResource.resource_id,
                      name: selectedResource.resource_name,
                    }).secondary ? (
                      <span className="sec-muted mono">({selectedResource.resource_id})</span>
                    ) : null}
                  </div>
                  <button
                    type="button"
                    className="sec-btn sec-btn-primary"
                    onClick={() => onInspectHost(selectedResource.resource_id)}
                  >
                    Inspect 7-Section Blast Radius →
                  </button>
                </div>
                <div className="sec-chain">
                  <div className="sec-hop">
                    <strong>1. Cloud Resource</strong>
                    <div className="mono">{selectedResource.resource_id}</div>
                  </div>
                  <div
                    className={`sec-hop ${selectedResource.terraform_state_address ? "" : "sec-hop-missing"}`}
                  >
                    <strong>2. Terraform State</strong>
                    <div className="mono">
                      {selectedResource.terraform_state_address ?? "NOT_OBSERVED"}
                    </div>
                  </div>
                  <div
                    className={`sec-hop ${selectedResource.owning_repo_slug ? "" : "sec-hop-missing"}`}
                  >
                    <strong>3. GitHub Repo</strong>
                    {selectedResource.owning_repo_id ? (
                      <Link
                        className="sec-link mono"
                        to={`/repositories/${encodeURIComponent(selectedResource.owning_repo_id)}/source`}
                      >
                        {selectedResource.owning_repo_slug ?? selectedResource.owning_repo_id} ↗
                      </Link>
                    ) : (
                      <div className="mono">
                        {selectedResource.owning_repo_slug ?? "NOT_OBSERVED"}
                      </div>
                    )}
                  </div>
                  <div
                    className={`sec-hop ${selectedResource.terraform_hcl_path ? "" : "sec-hop-missing"}`}
                  >
                    <strong>4. Terraform HCL</strong>
                    <div className="mono">
                      {selectedResource.terraform_hcl_path ?? "NOT_OBSERVED"}
                    </div>
                  </div>
                  <div
                    className={`sec-hop ${selectedResource.effective_owner ? "" : "sec-hop-missing"}`}
                  >
                    <strong>5. CODEOWNERS</strong>
                    <div className="mono">{selectedResource.effective_owner ?? "NOT_OBSERVED"}</div>
                  </div>
                </div>
              </div>
            ) : null}

            <div className="sec-tbl-wrap">
              <table className="sec-tbl">
                <thead>
                  <tr>
                    <th>Resource</th>
                    <th>Account</th>
                    <th className="sec-num">Crit</th>
                    <th className="sec-num">High</th>
                    <th className="sec-num">Total</th>
                    <th className="sec-num">Toxic</th>
                    <th>Owning Repo / CODEOWNERS</th>
                  </tr>
                </thead>
                <tbody>
                  {resources.slice(0, 100).map((r) => {
                    const resId = formatResourceIdentity({
                      id: r.resource_id,
                      name: r.resource_name,
                    });
                    const acct = formatAccountDisplay(r.account_id, r.account_name);
                    return (
                      <tr
                        key={r.resource_id}
                        tabIndex={0}
                        aria-selected={selectedResource?.resource_id === r.resource_id}
                        className={
                          selectedResource?.resource_id === r.resource_id ? "selected" : ""
                        }
                        onClick={() => setSelectedResourceId(r.resource_id)}
                        onKeyDown={(e) =>
                          handleRowKeyDown(e, () => setSelectedResourceId(r.resource_id))
                        }
                      >
                        <td>
                          <div style={{ fontWeight: 700 }}>{resId.primary}</div>
                          <div className="sec-muted mono">
                            {resId.secondary
                              ? `${r.resource_type} · ${resId.secondary}`
                              : r.resource_type}
                          </div>
                        </td>
                        <td className="mono">{acct.combined}</td>
                        <td
                          className="mono sec-num"
                          style={{ color: r.critical > 0 ? "var(--crit)" : undefined }}
                        >
                          {r.critical}
                        </td>
                        <td
                          className="mono sec-num"
                          style={{ color: r.high > 0 ? "var(--high)" : undefined }}
                        >
                          {r.high}
                        </td>
                        <td className="mono sec-num">{r.total_findings}</td>
                        <td className="mono sec-num">{r.toxic_risk_score ?? "—"}</td>
                        <td>
                          <div className="mono">{r.owning_repo_slug ?? "NOT_OBSERVED"}</div>
                          <div style={{ display: "flex", gap: 8, flexWrap: "wrap", marginTop: 2 }}>
                            {r.effective_owner ? (
                              <span className="sec-muted mono">{r.effective_owner}</span>
                            ) : null}
                            <button
                              type="button"
                              className="sec-link"
                              onClick={(e) => {
                                e.stopPropagation();
                                onInspectHost(r.resource_id);
                              }}
                            >
                              Blast radius →
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </>
        ) : subTab === "by-account" ? (
          <div className="sec-tbl-wrap">
            <table className="sec-tbl">
              <thead>
                <tr>
                  <th>Account</th>
                  <th className="sec-num">Total</th>
                  <th className="sec-num">Critical</th>
                  <th className="sec-num">High</th>
                  <th className="sec-num">Medium</th>
                  <th className="sec-num">Low</th>
                  <th>Cap Status</th>
                </tr>
              </thead>
              <tbody>
                {accounts.map((a) => (
                  <tr
                    key={a.account_id}
                    tabIndex={0}
                    onClick={() => {
                      setAccountFilter(a.account_id);
                      setSubTab("by-resource");
                    }}
                    onKeyDown={(e) =>
                      handleRowKeyDown(e, () => {
                        setAccountFilter(a.account_id);
                        setSubTab("by-resource");
                      })
                    }
                  >
                    <td className="mono">
                      {a.account_name ? `${a.account_name} (${a.account_id})` : a.account_id}
                    </td>
                    <td className="mono sec-num">
                      {a.total.toLocaleString()}
                      {a.collector_cap_reached ? "+" : ""}
                    </td>
                    <td
                      className="mono sec-num"
                      style={{ color: a.critical > 0 ? "var(--crit)" : undefined }}
                    >
                      {a.critical.toLocaleString()}
                    </td>
                    <td
                      className="mono sec-num"
                      style={{ color: a.high > 0 ? "var(--high)" : undefined }}
                    >
                      {a.high.toLocaleString()}
                    </td>
                    <td className="mono sec-num">{a.medium.toLocaleString()}</td>
                    <td className="mono sec-num">{a.low.toLocaleString()}</td>
                    <td>
                      {a.collector_cap_reached ? (
                        <span className="sec-pill sec-pill-high">500+ CAP</span>
                      ) : (
                        <span className="sec-pill sec-pill-ok">Complete</span>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="sec-tbl-wrap">
            <table className="sec-tbl">
              <thead>
                <tr>
                  <th className="sec-num">#</th>
                  <th>Severity</th>
                  <th>Ranked Remediation Action</th>
                  <th className="sec-num">Resources</th>
                  <th className="sec-num">Findings</th>
                  <th>Owner / Repo</th>
                </tr>
              </thead>
              <tbody>
                {actions.map((act) => (
                  <tr key={act.action_id}>
                    <td className="mono sec-num">{act.rank}</td>
                    <td>
                      <span className={severityPillClass(act.severity)}>{act.severity}</span>
                    </td>
                    <td>
                      <div style={{ fontWeight: 700 }}>{act.title}</div>
                      {act.rationale ? <div className="sec-muted">{act.rationale}</div> : null}
                    </td>
                    <td className="mono sec-num">{act.affected_resources.toLocaleString()}</td>
                    <td className="mono sec-num">{act.finding_count.toLocaleString()}</td>
                    <td className="mono">
                      {act.repo_slug ?? act.repo_id ?? act.account_name ?? act.account_id ?? "—"}
                      {act.effective_owner ? ` · ${act.effective_owner}` : ""}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  );
}
