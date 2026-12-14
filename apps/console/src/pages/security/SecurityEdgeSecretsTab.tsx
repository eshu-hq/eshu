// pages/security/SecurityEdgeSecretsTab.tsx
// View 5: AWS Security Groups (5a), Cloudflare Edge & Origin Bypass (5b), and
// Hardcoded Secrets with noise filtering (5c), each lazy-loaded independently.

import { useState } from "react";
import { Link } from "react-router";

import { SecurityCloudflareEdgePanel } from "./SecurityCloudflareEdgePanel";
import { handleRowKeyDown, severityPillClass } from "./SecurityTriageTab";
import type { EshuApiClient } from "../../api/client";
import {
  loadCloudflareEdge,
  loadHardcodedSecrets,
  loadSecurityGroups,
} from "../../api/securityCommand";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface SecurityEdgeSecretsTabProps {
  readonly client: EshuApiClient | undefined;
  readonly initialQuery?: string;
  readonly onInspectHost: (hostId: string) => void;
}

type EdgeSubTab = "sg" | "cloudflare" | "secrets";

export function SecurityEdgeSecretsTab({
  client,
  initialQuery,
  onInspectHost,
}: SecurityEdgeSecretsTabProps): React.JSX.Element {
  const [subTab, setSubTab] = useState<EdgeSubTab>("sg");
  const [sgRisk, setSgRisk] = useState<string>("all");
  const [sgSearch, setSgSearch] = useState<string>(initialQuery ?? "");
  const [selectedSgId, setSelectedSgId] = useState<string>("");
  const [hideNoise, setHideNoise] = useState<boolean>(true);

  const {
    data: sgRes,
    loading: sgLoading,
    error: sgError,
  } = useAsyncResource(() => loadSecurityGroups(client!, sgRisk), [client, sgRisk], {
    enabled: Boolean(client),
    initialLoading: true,
    fallbackError: "Failed to load security groups.",
    onSuccess: (res) => {
      setSelectedSgId((cur) => cur || res.groups[0]?.uid || "");
    },
  });
  const groups = sgRes?.groups ?? [];
  const sgFallback = sgRes?.fallback ?? false;

  const {
    data: cfRes,
    loading: cfLoading,
    loaded: cfLoaded,
    error: cfError,
  } = useAsyncResource(() => loadCloudflareEdge(client!), [client], {
    enabled: Boolean(client && subTab === "cloudflare"),
    fallbackError: "Failed to load Cloudflare edge posture.",
  });
  const cf = cfRes?.summary ?? null;
  const cfFallback = cfRes?.fallback ?? false;

  const {
    data: loadedSecrets,
    loading: secretsLoading,
    loaded: secretsLoaded,
    error: secretsError,
  } = useAsyncResource(() => loadHardcodedSecrets(client!), [client], {
    enabled: Boolean(client && subTab === "secrets"),
    fallbackError: "Failed to load hardcoded secret findings.",
  });
  const secrets = loadedSecrets ?? [];
  const error = subTab === "sg" ? sgError : subTab === "cloudflare" ? cfError : secretsError;

  const visibleGroups = groups.filter((sg) => {
    if (!sgSearch.trim()) return true;
    const needle = sgSearch.trim().toLowerCase();
    return [sg.name, sg.group_id, sg.account_id, sg.account_name ?? "", sg.region ?? ""]
      .join(" ")
      .toLowerCase()
      .includes(needle);
  });
  const selectedSg = visibleGroups.find((g) => g.uid === selectedSgId) ?? null;
  const visibleSecrets = hideNoise ? secrets.filter((s) => !s.is_noise_path) : secrets;
  const hiddenNoiseCount = secrets.length - visibleSecrets.length;
  const loading =
    (subTab === "sg" && sgLoading) ||
    (subTab === "cloudflare" && cfLoading) ||
    (subTab === "secrets" && secretsLoading);

  return (
    <div className="sec-page">
      <div className="sec-panel">
        <div className="sec-panel-hd">
          <div className="sec-subtabs" role="tablist" aria-label="Network, edge, and secrets views">
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "sg"}
              className={`sec-chip ${subTab === "sg" ? "active" : ""}`}
              onClick={() => setSubTab("sg")}
            >
              5a · Security Groups ({groups.length})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "cloudflare"}
              className={`sec-chip ${subTab === "cloudflare" ? "active" : ""}`}
              onClick={() => setSubTab("cloudflare")}
            >
              5b · Cloudflare Edge
              {cfLoaded && cf
                ? ` (${(cf.dns_records + cf.zones + cf.waf_rulesets + cf.access_apps).toLocaleString()})`
                : ""}
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={subTab === "secrets"}
              className={`sec-chip ${subTab === "secrets" ? "active" : ""}`}
              onClick={() => setSubTab("secrets")}
            >
              5c · Hardcoded Secrets{secretsLoaded ? ` (${visibleSecrets.length})` : ""}
            </button>
          </div>
        </div>

        {error ? (
          <div className="sec-banner sec-banner-crit" role="alert">
            {error}
          </div>
        ) : null}

        {loading ? (
          <p className="sec-muted" role="status">
            Loading{" "}
            {subTab === "sg"
              ? "security groups"
              : subTab === "cloudflare"
                ? "Cloudflare edge"
                : "hardcoded secrets"}
            …
          </p>
        ) : subTab === "sg" ? (
          <>
            {sgFallback ? (
              <div className="sec-banner sec-banner-warn" role="status">
                <span>
                  <strong>Cloud inventory fallback:</strong> This backend does not yet serve{" "}
                  <span className="mono">GET /api/v0/security/network/security-groups</span>, so
                  rules, risk flags, ENI attachments, and rule-level risk filters will populate once
                  that endpoint is enabled.
                </span>
              </div>
            ) : null}

            <div className="sec-toolbar">
              <input
                type="search"
                className="sec-input"
                aria-label="Filter security groups"
                placeholder="Filter SG name, account, region…"
                value={sgSearch}
                onChange={(e) => setSgSearch(e.target.value)}
              />
              {[
                ["all", "All SGs"],
                ["public_non_web", "0.0.0.0/0 Non-Web"],
                ["public_all_egress", "0.0.0.0/0 All Egress"],
                ["ssh", "SSH / 22"],
                ["db_ports", "DB / Search / EFS"],
                ["unused", "Unused (0 ENIs)"],
              ].map(([val, lbl]) => {
                const disabled = sgFallback && val !== "all";
                return (
                  <button
                    key={val}
                    type="button"
                    disabled={disabled}
                    title={
                      disabled
                        ? "Requires GET /api/v0/security/network/security-groups on the backend"
                        : undefined
                    }
                    className={`sec-chip ${sgRisk === val ? "active" : ""}`}
                    style={disabled ? { opacity: 0.45, cursor: "not-allowed" } : undefined}
                    onClick={() => {
                      if (!disabled) setSgRisk(val);
                    }}
                  >
                    {lbl}
                  </button>
                );
              })}
            </div>

            {selectedSg ? (
              <div className="sec-drawer" aria-label="Security group rule details">
                <div className="sec-panel-hd">
                  <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
                    <strong className="mono">{selectedSg.name}</strong>
                    <span className="sec-muted mono">
                      {selectedSg.account_name
                        ? `${selectedSg.account_name} (${selectedSg.account_id})`
                        : selectedSg.account_id}{" "}
                      · {selectedSg.region ?? "—"} · VPC: {selectedSg.vpc_id ?? "NOT_OBSERVED"}
                    </span>
                  </div>
                  <button type="button" className="sec-chip" onClick={() => setSelectedSgId("")}>
                    Close detail
                  </button>
                </div>
                <div className="sec-grid-2">
                  <div className="sec-box">
                    <h4>Ingress &amp; Egress Rules ({selectedSg.rules.length})</h4>
                    {selectedSg.rules.length === 0 ? (
                      <span className="sec-muted">
                        {sgFallback
                          ? "Rule-level edges require GET /api/v0/security/network/security-groups on the backend."
                          : "No structured rules returned on this backend response."}
                      </span>
                    ) : (
                      selectedSg.rules.slice(0, 12).map((r, idx) => (
                        <div
                          key={`${r.direction}-${r.port_range}-${r.target}-${idx}`}
                          className="mono"
                        >
                          <span className={r.is_internet ? "sec-pill sec-pill-crit" : "sec-pill"}>
                            {r.direction}
                          </span>{" "}
                          {r.protocol}:{r.port_range} → {r.target}
                        </div>
                      ))
                    )}
                  </div>
                  <div className="sec-box">
                    <h4>Attached Resources ({selectedSg.attached_resources.length})</h4>
                    {selectedSg.attached_resources.length === 0 ? (
                      <span className="sec-muted">
                        {sgFallback
                          ? "ENI attachments require GET /api/v0/security/network/security-groups on the backend."
                          : "No attached targets materialized."}
                      </span>
                    ) : (
                      selectedSg.attached_resources.slice(0, 8).map((t) => (
                        <div
                          key={t.uid}
                          style={{ display: "flex", justifyContent: "space-between", gap: 6 }}
                        >
                          <span className="mono">
                            {t.name} ({t.resource_id})
                          </span>
                          <button
                            type="button"
                            className="sec-link"
                            onClick={() => onInspectHost(t.resource_id)}
                          >
                            Blast Radius →
                          </button>
                        </div>
                      ))
                    )}
                  </div>
                </div>
              </div>
            ) : null}

            <div className="sec-tbl-wrap">
              <table className="sec-tbl">
                <thead>
                  <tr>
                    <th>Security Group</th>
                    <th>Account</th>
                    <th>Risk Flags</th>
                    <th className="sec-num">Rules</th>
                    <th className="sec-num">Attached</th>
                  </tr>
                </thead>
                <tbody>
                  {visibleGroups.slice(0, 100).map((sg) => (
                    <tr
                      key={sg.uid}
                      tabIndex={0}
                      aria-selected={selectedSg?.uid === sg.uid}
                      className={selectedSg?.uid === sg.uid ? "selected" : ""}
                      onClick={() => setSelectedSgId((cur) => (cur === sg.uid ? "" : sg.uid))}
                      onKeyDown={(e) =>
                        handleRowKeyDown(e, () =>
                          setSelectedSgId((cur) => (cur === sg.uid ? "" : sg.uid)),
                        )
                      }
                    >
                      <td>
                        <div style={{ fontWeight: 700 }}>{sg.name}</div>
                        <div className="sec-muted mono">{sg.group_id}</div>
                      </td>
                      <td className="mono">
                        {sg.account_name ? `${sg.account_name} (${sg.account_id})` : sg.account_id}
                      </td>
                      <td>
                        <div style={{ display: "flex", flexWrap: "wrap", gap: 4 }}>
                          {sg.risk_flags.length > 0 ? (
                            sg.risk_flags.map((flag) => (
                              <span key={flag} className="sec-pill sec-pill-high">
                                {flag}
                              </span>
                            ))
                          ) : (
                            <span className="sec-muted">—</span>
                          )}
                        </div>
                      </td>
                      <td className="mono sec-num">{sg.rules.length}</td>
                      <td className="mono sec-num">{sg.attached_count}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        ) : subTab === "cloudflare" ? (
          <SecurityCloudflareEdgePanel
            client={client}
            cf={cf}
            cfFallback={cfFallback}
            onInspectHost={onInspectHost}
          />
        ) : (
          <>
            <div className="sec-toolbar">
              <label className="sec-chip" style={{ cursor: "pointer" }}>
                <input
                  type="checkbox"
                  checked={hideNoise}
                  onChange={(e) => setHideNoise(e.target.checked)}
                />
                Hide test/fixture/doc paths ({hiddenNoiseCount} filtered)
              </label>
            </div>

            <div className="sec-tbl-wrap">
              <table className="sec-tbl">
                <thead>
                  <tr>
                    <th>Severity</th>
                    <th>Detector / Rule</th>
                    <th>Repository &amp; File</th>
                    <th>Redacted Evidence</th>
                  </tr>
                </thead>
                <tbody>
                  {visibleSecrets.length === 0 ? (
                    <tr>
                      <td colSpan={4} className="sec-muted">
                        No hardcoded secret candidates match this filter.
                      </td>
                    </tr>
                  ) : (
                    visibleSecrets.slice(0, 100).map((s) => (
                      <tr key={s.id}>
                        <td>
                          <span className={severityPillClass(s.severity)}>{s.severity}</span>
                        </td>
                        <td className="mono">{s.rule_id}</td>
                        <td className="mono">
                          {s.repository_id ? (
                            <Link
                              className="sec-link"
                              to={`/repositories/${encodeURIComponent(s.repository_id)}/source`}
                            >
                              {s.repository_slug}
                            </Link>
                          ) : (
                            s.repository_slug
                          )}
                          <div className="sec-muted">
                            {s.file_path}
                            {s.line_number ? `:L${s.line_number}` : ""}
                          </div>
                        </td>
                        <td>
                          <span className="sec-code">{s.redacted_snippet ?? "[redacted]"}</span>
                        </td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </>
        )}
      </div>
    </div>
  );
}
