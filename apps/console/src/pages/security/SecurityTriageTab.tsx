// pages/security/SecurityTriageTab.tsx
// View 1: Command & Triage — live GuardDuty, Inspector2, Security Hub, and
// cross-tool merged alert queue with delegated-admin dedup and evidence drawer.

import { useMemo, useState } from "react";

import type { EshuApiClient } from "../../api/client";
import { loadSecurityFindings, loadSecurityFindingsSummary } from "../../api/securityCommand";
import type { SecurityFindingRow } from "../../api/securityCommandTypes";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface SecurityTriageTabProps {
  readonly client: EshuApiClient | undefined;
  readonly initialAccount?: string;
  readonly initialQuery?: string;
  readonly onInspectHost: (hostId: string) => void;
  readonly onInspectRemediation: (accountId?: string) => void;
  readonly onInspectCve: (cveId: string) => void;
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

  return (
    <div className="sec-page">
      <div className="sec-kpis">
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${severity === "all" && sourceTool === "all" && accountId === "all" ? "active" : ""}`}
          onClick={() => {
            setSeverity("all");
            setSourceTool("all");
            setAccountId("all");
            setFindingType("");
          }}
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
            GuardDuty{" "}
            {(
              summary?.by_source_tool.guardduty ??
              summary?.by_source_tool.aws_guardduty ??
              0
            ).toLocaleString()}{" "}
            · Inspector2{" "}
            {(
              summary?.by_source_tool.inspector2 ??
              summary?.by_source_tool.aws_inspector2 ??
              0
            ).toLocaleString()}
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
            Security Hub{" "}
            {(
              summary?.by_source_tool.securityhub ??
              summary?.by_source_tool.aws_securityhub ??
              0
            ).toLocaleString()}{" "}
            ·{" "}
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
                  onClick={() =>
                    setAccountId((cur) => (cur === acct.account_id ? "all" : acct.account_id))
                  }
                >
                  <span className="mono">
                    {acct.account_name
                      ? `${acct.account_name} (${acct.account_id})`
                      : acct.account_id}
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
                  onClick={() => setFindingType((cur) => (cur === bucket.key ? "" : bucket.key))}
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

      <div className="sec-panel">
        <div className="sec-panel-hd">
          <h3>Live Triage Queue ({findings.length.toLocaleString()} shown)</h3>
          <div className="sec-toolbar">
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
          <div className="sec-drawer" aria-label="Finding evidence drawer">
            <div className="sec-panel-hd">
              <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
                <span className={severityPillClass(selected.severity)}>{selected.severity}</span>
                <strong>{selected.title}</strong>
                {selected.delegated_admin_duplicates ? (
                  <span className="sec-pill sec-pill-info">
                    +{selected.delegated_admin_duplicates} delegated-admin copy merged
                  </span>
                ) : null}
              </div>
              <div className="sec-toolbar">
                {selected.affected_resources[0] ? (
                  <button
                    type="button"
                    className="sec-btn sec-btn-primary"
                    onClick={() => onInspectHost(selected.affected_resources[0].resource_id)}
                  >
                    Open 7-Section Blast Radius →
                  </button>
                ) : null}
                {extractCveId(selected) ? (
                  <button
                    type="button"
                    className="sec-btn sec-btn-primary"
                    onClick={() => onInspectCve(extractCveId(selected)!)}
                  >
                    Trace {extractCveId(selected)} →
                  </button>
                ) : null}
                <button
                  type="button"
                  className="sec-btn"
                  onClick={() => onInspectRemediation(selected.account_id)}
                >
                  Open Remediation Tracker →
                </button>
              </div>
            </div>
            <div className="sec-grid-2">
              <div className="sec-box">
                <h4>Finding Evidence</h4>
                <div className="mono">ID: {selected.finding_id}</div>
                <div className="mono">Dedup key: {selected.dedup_key}</div>
                <div>
                  Account:{" "}
                  <span className="mono">
                    {selected.account_name
                      ? `${selected.account_name} (${selected.account_id})`
                      : selected.account_id}
                  </span>{" "}
                  {selected.region ? `· ${selected.region}` : ""}
                </div>
                {selected.description ? (
                  <p style={{ margin: "4px 0 0" }}>{selected.description}</p>
                ) : null}
              </div>
              <div className="sec-box">
                <h4>Affected Resources ({selected.affected_resources.length})</h4>
                {selected.affected_resources.length === 0 ? (
                  <span className="sec-muted">
                    NOT_OBSERVED — no linked cloud resource on this finding copy.
                  </span>
                ) : (
                  selected.affected_resources.map((res) => (
                    <div key={res.uid || res.resource_id} className="mono">
                      {res.resource_type}:{" "}
                      {res.name ? `${res.name} (${res.resource_id})` : res.resource_id}
                    </div>
                  ))
                )}
                <div className="sec-muted">
                  Exploit available:{" "}
                  <span className="mono">
                    {selected.exploit_available === null || selected.exploit_available === undefined
                      ? "NOT_OBSERVED"
                      : String(selected.exploit_available)}
                  </span>{" "}
                  · Fix available:{" "}
                  <span className="mono">
                    {selected.fix_available === null || selected.fix_available === undefined
                      ? "NOT_OBSERVED"
                      : String(selected.fix_available)}
                  </span>
                </div>
              </div>
            </div>
          </div>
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

function extractCveId(f: SecurityFindingRow): string | null {
  if (f.cve_id) return f.cve_id;
  const match = `${f.title} ${f.finding_type}`.match(/CVE-\d{4}-\d{4,7}/i);
  return match ? match[0].toUpperCase() : null;
}

export function handleRowKeyDown(
  event: React.KeyboardEvent<HTMLTableRowElement>,
  onSelect: () => void,
): void {
  if (event.target !== event.currentTarget) return;
  if (event.key === "Enter" || event.key === " ") {
    event.preventDefault();
    onSelect();
  }
}

export function severityPillClass(sev: string): string {
  switch (sev.toUpperCase()) {
    case "CRITICAL":
      return "sec-pill sec-pill-crit";
    case "HIGH":
      return "sec-pill sec-pill-high";
    case "MEDIUM":
      return "sec-pill sec-pill-med";
    case "LOW":
      return "sec-pill sec-pill-ok";
    default:
      return "sec-pill";
  }
}

export function formatShortTime(ts?: string): string {
  if (!ts) return "—";
  const parsed = Date.parse(ts);
  if (Number.isNaN(parsed)) return ts;
  return new Date(parsed).toISOString().replace("T", " ").slice(0, 16) + "Z";
}
