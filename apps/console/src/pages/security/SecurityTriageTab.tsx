// pages/security/SecurityTriageTab.tsx
// View 1: Command & Triage — live GuardDuty, Inspector2, Security Hub, and
// cross-tool merged alert queue with delegated-admin dedup and evidence drawer.

import { useMemo, useRef, useState } from "react";

import { SecuritySourcePostureStrip } from "./SecuritySourcePostureStrip";
import { SecurityTriageDrawer } from "./SecurityTriageDrawer";
import {
  extractCveId,
  formatShortTime,
  handleRowKeyDown,
  severityPillClass,
} from "./securityTriageFormat";
import type { EshuApiClient } from "../../api/client";
import { loadSecurityFindings, loadSecurityFindingsSummary } from "../../api/securityCommand";
import type { SecurityFindingRow } from "../../api/securityCommandTypes";
import { formatAccountDisplay } from "../../console/identityFormat";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export { formatShortTime, handleRowKeyDown, severityPillClass };

export interface SecurityTriageTabProps {
  readonly client: EshuApiClient | undefined;
  readonly initialAccount?: string;
  readonly initialQuery?: string;
  readonly onInspectHost: (hostId: string) => void;
  readonly onInspectRemediation: (accountId?: string) => void;
  readonly onInspectCve: (cveId: string) => void;
  readonly onOpenSupplyChain?: (subTab: "cve" | "dependabot") => void;
}

const WINDOWS = [
  { id: "all", label: "All time", hours: 0 },
  { id: "24h", label: "Last 24h", hours: 24 },
  { id: "72h", label: "Last 72h", hours: 72 },
] as const;

export function SecurityTriageTab({
  client,
  initialAccount,
  initialQuery,
  onInspectHost,
  onInspectRemediation,
  onInspectCve,
  onOpenSupplyChain,
}: SecurityTriageTabProps): React.JSX.Element {
  const [sourceTool, setSourceTool] = useState<string>("all");
  const [severity, setSeverity] = useState<string>("all");
  const [accountId, setAccountId] = useState<string>(initialAccount || "all");
  const [findingType, setFindingType] = useState<string>("");
  const [windowId, setWindowId] = useState<"all" | "24h" | "72h">("all");
  const [sort, setSort] = useState<"last_seen_desc" | "severity" | "event_count_desc">(
    "last_seen_desc",
  );
  const [dedup, setDedup] = useState<boolean>(true);
  const [query, setQuery] = useState<string>(initialQuery || "");
  const [selectedUid, setSelectedUid] = useState<string>("");
  const queueRef = useRef<HTMLDivElement | null>(null);

  function focusQueue(): void {
    queueRef.current?.scrollIntoView({ behavior: "smooth", block: "nearest" });
  }

  const sinceIso = useMemo(() => {
    const win = WINDOWS.find((w) => w.id === windowId);
    if (!win || win.hours === 0) return undefined;
    return new Date(Date.now() - win.hours * 3600_000).toISOString();
  }, [windowId]);

  const {
    data: loaded,
    loading,
    error,
  } = useAsyncResource(
    async () => {
      const [sumRes, listRes] = await Promise.all([
        loadSecurityFindingsSummary(client!, dedup),
        loadSecurityFindings(client!, {
          sourceTool,
          severity,
          accountId,
          since: sinceIso,
          sort,
          findingType: findingType || undefined,
          query,
          dedupDelegatedAdmin: dedup,
          limit: 200,
        }),
      ]);
      return { summary: sumRes, list: listRes };
    },
    [client, sourceTool, severity, accountId, sinceIso, sort, findingType, query, dedup],
    {
      enabled: Boolean(client),
      initialLoading: true,
      fallbackError: "Failed to load security findings.",
      onSuccess: ({ list: listRes }) => {
        setSelectedUid((prev) =>
          listRes.findings.some((f) => f.uid === prev) ? prev : (listRes.findings[0]?.uid ?? ""),
        );
      },
    },
  );
  const summary = loaded?.summary ?? null;
  const list = loaded?.list ?? null;

  const findings = list?.findings ?? [];
  const selected: SecurityFindingRow | undefined =
    findings.find((f) => f.uid === selectedUid) ?? findings[0];

  const maxAccountTotal = Math.max(1, ...(summary?.by_account.map((a) => a.total) ?? [1]));
  const maxTypeTotal = Math.max(1, ...(summary?.by_finding_type.map((t) => t.count) ?? [1]));
  const dupesHidden = list?.deduplicated_count ?? summary?.delegated_admin_duplicates_hidden ?? 0;

  const guardDutyCount =
    summary?.by_source_tool.guardduty ?? summary?.by_source_tool.aws_guardduty ?? 0;
  const inspectorCount =
    summary?.by_source_tool.inspector2 ?? summary?.by_source_tool.aws_inspector2 ?? 0;
  const securityHubCount =
    summary?.by_source_tool.securityhub ?? summary?.by_source_tool.aws_securityhub ?? 0;
  const resetFilters = (): void => {
    setSeverity("all");
    setSourceTool("all");
    setAccountId("all");
    setFindingType("");
  };

  return (
    <div className="sec-page">
      {onOpenSupplyChain ? (
        <SecuritySourcePostureStrip
          client={client}
          cloudError={error}
          cloudLoading={loading}
          cloudTotal={summary ? summary.total : null}
          onOpenSupplyChain={onOpenSupplyChain}
        />
      ) : null}
      <div className="sec-kpis">
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${severity === "all" && sourceTool === "all" && accountId === "all" ? "active" : ""}`}
          onClick={resetFilters}
        >
          <span className="sec-kpi-lbl">Active Findings</span>
          <span className="sec-kpi-val">
            {(summary?.total ?? findings.length).toLocaleString()}
          </span>
          <span className="sec-kpi-sub">
            {dedup && dupesHidden > 0
              ? `${dupesHidden} delegated-admin dupes collapsed`
              : "Click to reset all filters"}
          </span>
        </button>
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${severity === "CRITICAL" ? "active" : ""}`}
          onClick={() => setSeverity((cur) => (cur === "CRITICAL" ? "all" : "CRITICAL"))}
        >
          <span className="sec-kpi-lbl">Critical</span>
          <span className="sec-kpi-val" style={{ color: "var(--crit)" }}>
            {(summary?.by_severity.CRITICAL ?? 0).toLocaleString()}
          </span>
          <span className="sec-kpi-sub">
            {severity === "CRITICAL"
              ? "Filtered to Critical (click to clear)"
              : "Click to filter Critical"}
          </span>
        </button>
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${severity === "HIGH" ? "active" : ""}`}
          onClick={() => setSeverity((cur) => (cur === "HIGH" ? "all" : "HIGH"))}
        >
          <span className="sec-kpi-lbl">High</span>
          <span className="sec-kpi-val" style={{ color: "var(--high)" }}>
            {(summary?.by_severity.HIGH ?? 0).toLocaleString()}
          </span>
          <span className="sec-kpi-sub">
            GuardDuty {guardDutyCount.toLocaleString()} · Inspector2{" "}
            {inspectorCount.toLocaleString()}
          </span>
        </button>
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${severity === "MEDIUM_LOW" ? "active" : ""}`}
          onClick={() => setSeverity((cur) => (cur === "MEDIUM_LOW" ? "all" : "MEDIUM_LOW"))}
        >
          <span className="sec-kpi-lbl">Medium / Low</span>
          <span className="sec-kpi-val">
            {(
              (summary?.by_severity.MEDIUM ?? 0) + (summary?.by_severity.LOW ?? 0)
            ).toLocaleString()}
          </span>
          <span className="sec-kpi-sub">
            Security Hub {securityHubCount.toLocaleString()} ·{" "}
            {severity === "MEDIUM_LOW" ? "Filtered (click to clear)" : "Click to filter Medium/Low"}
          </span>
        </button>
      </div>

      {summary && (summary.by_account.length > 0 || summary.by_finding_type.length > 0) ? (
        <div className="sec-grid-2">
          <div className="sec-panel">
            <div className="sec-panel-hd">
              <h3>Findings by Account</h3>
              {accountId !== "all" ? (
                <button type="button" className="sec-chip" onClick={() => setAccountId("all")}>
                  Clear account ×
                </button>
              ) : (
                <span className="sec-muted">Click any account to filter</span>
              )}
            </div>
            <div>
              {summary.by_account.slice(0, 7).map((acct) => (
                <button
                  key={acct.account_id}
                  type="button"
                  className={`sec-bar-row ${accountId === acct.account_id ? "active" : ""}`}
                  onClick={() => {
                    setAccountId((cur) => (cur === acct.account_id ? "all" : acct.account_id));
                    focusQueue();
                  }}
                >
                  <span className="mono">
                    {formatAccountDisplay(acct.account_id, acct.account_name).combined}
                  </span>
                  <span className="sec-bar-track">
                    <span
                      className="sec-bar-fill"
                      style={{ width: `${Math.max(3, (acct.total / maxAccountTotal) * 100)}%` }}
                    />
                  </span>
                  <span className="mono sec-num">
                    {acct.total.toLocaleString()}
                    {acct.collector_cap_reached ? "+" : ""}
                  </span>
                </button>
              ))}
            </div>
          </div>

          <div className="sec-panel">
            <div className="sec-panel-hd">
              <h3>Top Threat &amp; Finding Types</h3>
              {findingType ? (
                <button type="button" className="sec-chip" onClick={() => setFindingType("")}>
                  Clear type ×
                </button>
              ) : (
                <span className="sec-muted">Click any type to filter</span>
              )}
            </div>
            <div>
              {summary.by_finding_type.slice(0, 7).map((bucket) => (
                <button
                  key={bucket.key}
                  type="button"
                  className={`sec-bar-row ${findingType === bucket.key ? "active" : ""}`}
                  onClick={() => {
                    setFindingType((cur) => (cur === bucket.key ? "" : bucket.key));
                    focusQueue();
                  }}
                >
                  <span className="mono">{bucket.label ?? bucket.key}</span>
                  <span className="sec-bar-track">
                    <span
                      className="sec-bar-fill"
                      style={{
                        width: `${Math.max(3, (bucket.count / maxTypeTotal) * 100)}%`,
                        background: "var(--ember)",
                      }}
                    />
                  </span>
                  <span className="mono sec-num">{bucket.count.toLocaleString()}</span>
                </button>
              ))}
            </div>
          </div>
        </div>
      ) : null}

      <div className="sec-panel" ref={queueRef}>
        <div className="sec-panel-hd">
          <h3>Live Triage Queue ({findings.length.toLocaleString()} shown)</h3>
          <div className="sec-toolbar">
            {accountId !== "all" || findingType || severity !== "all" || sourceTool !== "all" ? (
              <div className="sec-subtabs" aria-label="Active triage filters">
                {accountId !== "all" ? (
                  <button
                    type="button"
                    className="sec-chip active"
                    onClick={() => setAccountId("all")}
                  >
                    Account: {accountId} ×
                  </button>
                ) : null}
                {findingType ? (
                  <button
                    type="button"
                    className="sec-chip active"
                    onClick={() => setFindingType("")}
                  >
                    Type: {findingType} ×
                  </button>
                ) : null}
                <button
                  type="button"
                  className="sec-chip"
                  onClick={() => {
                    setAccountId("all");
                    setFindingType("");
                    setSeverity("all");
                    setSourceTool("all");
                    setQuery("");
                  }}
                >
                  Reset filters
                </button>
              </div>
            ) : null}
            <input
              type="search"
              className="sec-input"
              aria-label="Search findings"
              placeholder="Filter title, resource, CVE, account…"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
            <select
              className="sec-select"
              aria-label="Sort findings"
              value={sort}
              onChange={(e) =>
                setSort(e.target.value as "last_seen_desc" | "severity" | "event_count_desc")
              }
            >
              <option value="last_seen_desc">Sort: Most Recent (Last Seen)</option>
              <option value="severity">Sort: Highest Severity</option>
              <option value="event_count_desc">Sort: Event Count</option>
            </select>
            <label className="sec-chip" style={{ cursor: "pointer" }}>
              <input type="checkbox" checked={dedup} onChange={(e) => setDedup(e.target.checked)} />
              Hide delegated-admin dupes
            </label>
          </div>
        </div>

        <div className="sec-toolbar">
          <div className="sec-subtabs" role="group" aria-label="Source tool filter">
            {[
              ["all", "All Tools"],
              ["guardduty", "GuardDuty"],
              ["inspector2", "Inspector2"],
              ["securityhub", "Security Hub"],
            ].map(([val, lbl]) => (
              <button
                key={val}
                type="button"
                className={`sec-chip ${sourceTool === val ? "active" : ""}`}
                onClick={() => setSourceTool(val)}
              >
                {lbl}
              </button>
            ))}
          </div>
          <div className="sec-subtabs" role="group" aria-label="Severity filter">
            {["all", "CRITICAL", "HIGH", "MEDIUM", "LOW"].map((sev) => (
              <button
                key={sev}
                type="button"
                className={`sec-chip ${severity === sev ? "active" : ""}`}
                onClick={() => setSeverity(sev)}
              >
                {sev === "all" ? "All Sev" : sev}
              </button>
            ))}
          </div>
          <div className="sec-subtabs" role="group" aria-label="Time window filter">
            {WINDOWS.map((w) => (
              <button
                key={w.id}
                type="button"
                className={`sec-chip ${windowId === w.id ? "active" : ""}`}
                onClick={() => setWindowId(w.id)}
              >
                {w.label}
              </button>
            ))}
          </div>
        </div>

        {error ? (
          <div className="sec-banner sec-banner-crit" role="alert">
            {error}
          </div>
        ) : null}

        {selected && !loading ? (
          <SecurityTriageDrawer
            cveId={extractCveId(selected)}
            finding={selected}
            onInspectCve={onInspectCve}
            onInspectHost={onInspectHost}
            onInspectRemediation={onInspectRemediation}
          />
        ) : null}

        {loading ? (
          <p className="sec-muted" role="status">
            Loading live security findings…
          </p>
        ) : (
          <div className="sec-tbl-wrap">
            <table className="sec-tbl">
              <thead>
                <tr>
                  <th>Severity</th>
                  <th>Source</th>
                  <th>Finding / Threat Type</th>
                  <th>Account &amp; Target</th>
                  <th>Last Seen</th>
                  <th className="sec-num">Events</th>
                </tr>
              </thead>
              <tbody>
                {findings.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="sec-muted">
                      No findings match the current filter combination.
                    </td>
                  </tr>
                ) : (
                  findings.slice(0, 120).map((f) => {
                    const rowCve = extractCveId(f);
                    return (
                      <tr
                        key={f.uid}
                        tabIndex={0}
                        aria-selected={selected?.uid === f.uid}
                        className={selected?.uid === f.uid ? "selected" : ""}
                        onClick={() => setSelectedUid(f.uid)}
                        onKeyDown={(e) => handleRowKeyDown(e, () => setSelectedUid(f.uid))}
                      >
                        <td>
                          <span className={severityPillClass(f.severity)}>{f.severity}</span>
                        </td>
                        <td className="mono">{f.source_tool}</td>
                        <td>
                          <div style={{ fontWeight: 600 }}>{f.title}</div>
                          <div
                            className="sec-muted mono"
                            style={{ display: "flex", gap: 8, flexWrap: "wrap" }}
                          >
                            <span>{f.finding_type}</span>
                            {rowCve ? (
                              <button
                                type="button"
                                className="sec-link"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  onInspectCve(rowCve);
                                }}
                              >
                                Trace {rowCve} →
                              </button>
                            ) : null}
                          </div>
                        </td>
                        <td>
                          <div className="mono">
                            {f.account_name ? `${f.account_name} (${f.account_id})` : f.account_id}
                          </div>
                          {f.affected_resources[0] ? (
                            <div className="sec-muted mono">
                              {f.affected_resources[0].name ?? f.affected_resources[0].resource_id}
                            </div>
                          ) : null}
                        </td>
                        <td className="mono sec-muted">{formatShortTime(f.last_seen)}</td>
                        <td className="mono sec-num">
                          {f.event_count !== undefined ? f.event_count.toLocaleString() : "—"}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  );
}
