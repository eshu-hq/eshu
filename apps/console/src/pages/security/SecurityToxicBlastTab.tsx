// pages/security/SecurityToxicBlastTab.tsx
// View 2: Toxic Hosts (1 row per unique host) + 7-Section Host Blast Radius
// including full Code-to-Cloud chain (Resource -> State -> Repo -> HCL -> CODEOWNERS).

import { useState } from "react";
import { Link } from "react-router";

import { handleRowKeyDown, severityPillClass } from "./SecurityTriageTab";
import type { EshuApiClient } from "../../api/client";
import { loadHostBlastRadius, loadToxicHosts } from "../../api/securityCommand";
import { formatAccountDisplay, formatResourceIdentity } from "../../console/identityFormat";
import { useAsyncResource } from "../../hooks/useAsyncResource";

function extractCveFromText(text: string): string | null {
  const m = text.match(/CVE-\d{4}-\d{4,7}/i);
  return m ? m[0].toUpperCase() : null;
}

export interface SecurityToxicBlastTabProps {
  readonly client: EshuApiClient | undefined;
  readonly initialHostId?: string;
}

export function SecurityToxicBlastTab({
  client,
  initialHostId,
}: SecurityToxicBlastTabProps): React.JSX.Element {
  const [search, setSearch] = useState<string>("");
  const [criticalOnly, setCriticalOnly] = useState<boolean>(false);
  const [selectedHostId, setSelectedHostId] = useState<string>(initialHostId ?? "");

  const {
    data: loadedHosts,
    loading: loadingHosts,
    error,
  } = useAsyncResource(() => loadToxicHosts(client!), [client, initialHostId], {
    enabled: Boolean(client),
    initialLoading: true,
    fallbackError: "Failed to load toxic combinations.",
    onSuccess: (rows) => {
      setSelectedHostId((cur) => {
        if (cur && rows.some((r) => r.resource_id === cur || r.host_uid === cur)) return cur;
        return initialHostId || rows[0]?.resource_id || "";
      });
    },
  });
  const hosts = loadedHosts ?? [];

  const {
    data: blast,
    loading: loadingBlast,
    error: blastError,
  } = useAsyncResource(
    () => loadHostBlastRadius(client!, selectedHostId),
    [client, selectedHostId],
    {
      enabled: Boolean(client && selectedHostId),
      resetDataOnReload: true,
      fallbackError: "Failed to load host blast radius.",
    },
  );

  const filtered = hosts.filter((h) => {
    if (criticalOnly && h.severity !== "CRITICAL" && h.risk_score < 80) return false;
    if (!search.trim()) return true;
    const needle = search.trim().toLowerCase();
    return [
      h.name,
      h.resource_id,
      h.instance_profile ?? "",
      h.account_id,
      h.account_name ?? "",
      ...h.risk_factors,
      ...h.rule_titles,
    ]
      .join(" ")
      .toLowerCase()
      .includes(needle);
  });

  const totalRuleHits = hosts.reduce((acc, h) => acc + h.hit_count, 0);
  const critHosts = hosts.filter((h) => h.severity === "CRITICAL" || h.risk_score >= 80).length;

  return (
    <div className="sec-page">
      <div className="sec-kpis">
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${!criticalOnly ? "active" : ""}`}
          onClick={() => setCriticalOnly(false)}
        >
          <span className="sec-kpi-lbl">Unique Toxic Hosts</span>
          <span className="sec-kpi-val" style={{ color: "var(--crit)" }}>
            {hosts.length.toLocaleString()}
          </span>
          <span className="sec-kpi-sub">
            Grouped from {totalRuleHits.toLocaleString()} rule hits (1 row/host)
          </span>
        </button>
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${criticalOnly ? "active" : ""}`}
          onClick={() => setCriticalOnly((cur) => !cur)}
        >
          <span className="sec-kpi-lbl">Critical / Score ≥ 80</span>
          <span className="sec-kpi-val" style={{ color: "var(--high)" }}>
            {critHosts.toLocaleString()}
          </span>
          <span className="sec-kpi-sub">
            {criticalOnly ? "Filtered to Critical (click to clear)" : "Click to isolate score ≥ 80"}
          </span>
        </button>
        <div className="sec-kpi">
          <span className="sec-kpi-lbl">Selected Host</span>
          <span className="sec-kpi-val mono" style={{ fontSize: "1.05rem" }}>
            {blast
              ? formatResourceIdentity({
                  id: blast.host.resource_id,
                  instanceProfile: blast.host.instance_profile,
                  name: blast.host.name,
                }).primary
              : selectedHostId || "—"}
          </span>
          <span className="sec-kpi-sub">
            {blast
              ? [
                  formatResourceIdentity({
                    id: blast.host.resource_id,
                    instanceProfile: blast.host.instance_profile,
                    name: blast.host.name,
                  }).secondary,
                  formatAccountDisplay(blast.host.account_id, blast.host.account_name).combined,
                ]
                  .filter(Boolean)
                  .join(" · ")
              : "Click any host row to trace blast radius"}
          </span>
        </div>
        <div className="sec-kpi">
          <span className="sec-kpi-lbl">Code-to-Cloud Link</span>
          <span className="sec-kpi-val" style={{ fontSize: "1.05rem" }}>
            {blast?.code_and_iac.owning_repo_slug ?? (blast ? "NOT_OBSERVED" : "Select host")}
          </span>
          <span className="sec-kpi-sub">
            {blast?.code_and_iac.effective_owner
              ? `Owner: ${blast.code_and_iac.effective_owner}`
              : "Repo → HCL → CODEOWNERS"}
          </span>
        </div>
      </div>

      <div className="sec-panel">
        <div className="sec-panel-hd">
          <h3>Toxic Hosts Queue ({filtered.length.toLocaleString()} hosts)</h3>
          <input
            type="search"
            className="sec-input"
            aria-label="Filter toxic hosts"
            placeholder="Filter host, account, risk factor…"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
        </div>

        {error ? (
          <div className="sec-banner sec-banner-crit" role="alert">
            {error}
          </div>
        ) : null}

        {loadingHosts ? (
          <p className="sec-muted" role="status">
            Loading toxic combinations…
          </p>
        ) : (
          <div className="sec-tbl-wrap">
            <table className="sec-tbl">
              <thead>
                <tr>
                  <th>Host / Instance Profile</th>
                  <th>Account</th>
                  <th className="sec-num">Score</th>
                  <th className="sec-num">Hits</th>
                  <th>Risk Factor Signals</th>
                </tr>
              </thead>
              <tbody>
                {filtered.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="sec-muted">
                      No toxic hosts match your filter.
                    </td>
                  </tr>
                ) : (
                  filtered.slice(0, 80).map((h) => {
                    const hostId = formatResourceIdentity({
                      id: h.resource_id,
                      instanceProfile: h.instance_profile,
                      name: h.name,
                    });
                    const acct = formatAccountDisplay(h.account_id, h.account_name);
                    return (
                      <tr
                        key={h.resource_id}
                        tabIndex={0}
                        aria-selected={selectedHostId === h.resource_id}
                        className={selectedHostId === h.resource_id ? "selected" : ""}
                        onClick={() => setSelectedHostId(h.resource_id)}
                        onKeyDown={(e) =>
                          handleRowKeyDown(e, () => setSelectedHostId(h.resource_id))
                        }
                      >
                        <td>
                          <div style={{ fontWeight: 700 }}>{hostId.primary}</div>
                          {hostId.secondary ? (
                            <div className="sec-muted mono">{hostId.secondary}</div>
                          ) : null}
                        </td>
                        <td className="mono">{acct.combined}</td>
                        <td className="sec-num">
                          <span className={severityPillClass(h.severity)}>{h.risk_score}</span>
                        </td>
                        <td className="mono sec-num">{h.hit_count}×</td>
                        <td>
                          <div style={{ display: "flex", flexWrap: "wrap", gap: 4 }}>
                            {(h.risk_factors.length > 0 ? h.risk_factors : h.rule_titles)
                              .slice(0, 4)
                              .map((sig) => (
                                <span key={sig} className="sec-pill sec-pill-wrap">
                                  {sig}
                                </span>
                              ))}
                          </div>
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

      {/* 7-Section Host Blast Radius Panel */}
      <div className="sec-panel" aria-label="Seven-section host blast radius">
        <div className="sec-panel-hd">
          <h3>
            7-Section Host Blast Radius{" "}
            {selectedHostId ? <span className="mono">· {selectedHostId}</span> : null}
          </h3>
          {loadingBlast ? (
            <span className="sec-muted">Running live blast-radius query…</span>
          ) : null}
        </div>

        {blastError ? (
          <div className="sec-banner sec-banner-crit" role="alert">
            <span>{blastError}</span>
          </div>
        ) : !blast && !loadingBlast ? (
          <p className="sec-muted">
            Select a toxic host row above to inspect its 7-section blast radius.
          </p>
        ) : blast ? (
          <>
            <div className="sec-grid-2">
              <div
                className={`sec-box ${blast.iam_blast_radius.observed ? "" : "sec-box-not-observed"}`}
              >
                <h4>1 · IAM &amp; Privilege Escalation</h4>
                {!blast.iam_blast_radius.observed ? (
                  <span>
                    NOT_OBSERVED — no IAM role or escalation path materialized for this host.
                  </span>
                ) : (
                  <>
                    <div>Roles: {blast.iam_blast_radius.roles.join(", ") || "None"}</div>
                    {blast.iam_blast_radius.escalations.length > 0 ? (
                      <div style={{ color: "var(--crit)" }}>
                        Escalations: {blast.iam_blast_radius.escalations.join("; ")}
                      </div>
                    ) : null}
                  </>
                )}
              </div>

              <div
                className={`sec-box ${blast.network_exposure.observed ? "" : "sec-box-not-observed"}`}
              >
                <h4>2 · Network &amp; Internet Exposure</h4>
                {!blast.network_exposure.observed ? (
                  <span>NOT_OBSERVED — no security group or ingress graph recorded.</span>
                ) : (
                  <>
                    <div>
                      Public Exposure:{" "}
                      <span
                        className={
                          blast.network_exposure.public_exposure
                            ? "sec-pill sec-pill-crit"
                            : "sec-pill sec-pill-ok"
                        }
                      >
                        {blast.network_exposure.public_exposure ? "INTERNET-FACING" : "PRIVATE"}
                      </span>
                      {blast.host.public_ip ? (
                        <span className="mono"> · {blast.host.public_ip}</span>
                      ) : null}
                    </div>
                    {blast.network_exposure.security_groups.map((sg) => (
                      <div key={sg.uid} className="mono">
                        <Link
                          className="sec-link"
                          to={`/security?tab=edge&q=${encodeURIComponent(sg.name)}`}
                        >
                          {sg.name} ↗
                        </Link>{" "}
                        {sg.risky_rules.length > 0 ? `(${sg.risky_rules.join(", ")})` : ""}
                      </div>
                    ))}
                  </>
                )}
              </div>

              <div
                className={`sec-box ${blast.lateral_movement.observed ? "" : "sec-box-not-observed"}`}
              >
                <h4>
                  3 · Lateral Movement Targets ({blast.lateral_movement.reachable_targets.length})
                </h4>
                {!blast.lateral_movement.observed ? (
                  <span>NOT_OBSERVED — no lateral peer reachability edges materialized.</span>
                ) : (
                  blast.lateral_movement.reachable_targets.slice(0, 6).map((t) => (
                    <div key={t.uid} className="mono">
                      {t.resource_type}: {t.name} {t.path_reason ? `via ${t.path_reason}` : ""}
                    </div>
                  ))
                )}
              </div>

              <div
                className={`sec-box ${blast.data_and_secrets.observed ? "" : "sec-box-not-observed"}`}
              >
                <h4>4 · Data Stores &amp; Secrets Reachable</h4>
                {!blast.data_and_secrets.observed ? (
                  <span>
                    NOT_OBSERVED — no reachable secrets or data buckets observed from host IAM.
                  </span>
                ) : (
                  <>
                    {blast.data_and_secrets.secrets.length > 0 ? (
                      <div className="mono">
                        Secrets: {blast.data_and_secrets.secrets.join(", ")}
                      </div>
                    ) : null}
                    {blast.data_and_secrets.datastores.length > 0 ? (
                      <div className="mono">
                        Datastores: {blast.data_and_secrets.datastores.join(", ")}
                      </div>
                    ) : null}
                  </>
                )}
              </div>
            </div>

            {/* Section 5: Full 5-Hop Code-to-Cloud Ownership Chain */}
            <div className={`sec-box ${blast.code_and_iac.observed ? "" : "sec-box-not-observed"}`}>
              <h4>5 · Code-to-Cloud Provenance (Resource → State → Repo → HCL → CODEOWNERS)</h4>
              <div className="sec-chain">
                <div className="sec-hop">
                  <strong>1. Cloud Resource</strong>
                  <Link
                    className="sec-link mono"
                    to={`/cloud?q=${encodeURIComponent(blast.host.resource_id)}`}
                  >
                    {
                      formatResourceIdentity({
                        id: blast.host.resource_id,
                        instanceProfile: blast.host.instance_profile,
                        name: blast.host.name,
                      }).combined
                    }{" "}
                    ↗
                  </Link>
                </div>
                <div
                  className={`sec-hop ${blast.code_and_iac.terraform_state_address ? "" : "sec-hop-missing"}`}
                >
                  <strong>2. Terraform State</strong>
                  <div className="mono">
                    {blast.code_and_iac.terraform_state_address ?? "NOT_OBSERVED"}
                  </div>
                </div>
                <div
                  className={`sec-hop ${blast.code_and_iac.owning_repo_slug ? "" : "sec-hop-missing"}`}
                >
                  <strong>3. GitHub Repo</strong>
                  {blast.code_and_iac.owning_repo_id ? (
                    <Link
                      className="sec-link mono"
                      to={`/repositories/${encodeURIComponent(blast.code_and_iac.owning_repo_id)}/source`}
                    >
                      {blast.code_and_iac.owning_repo_slug ?? blast.code_and_iac.owning_repo_id} ↗
                    </Link>
                  ) : (
                    <div className="mono">
                      {blast.code_and_iac.owning_repo_slug ?? "NOT_OBSERVED"}
                    </div>
                  )}
                </div>
                <div
                  className={`sec-hop ${blast.code_and_iac.terraform_hcl_handles.length > 0 ? "" : "sec-hop-missing"}`}
                >
                  <strong>4. Terraform HCL</strong>
                  <div className="mono">
                    {blast.code_and_iac.terraform_hcl_handles[0]
                      ? `${blast.code_and_iac.terraform_hcl_handles[0].file_path}${
                          blast.code_and_iac.terraform_hcl_handles[0].line_start
                            ? `:L${blast.code_and_iac.terraform_hcl_handles[0].line_start}`
                            : ""
                        }`
                      : "NOT_OBSERVED"}
                  </div>
                </div>
                <div
                  className={`sec-hop ${blast.code_and_iac.effective_owner ? "" : "sec-hop-missing"}`}
                >
                  <strong>5. CODEOWNERS &amp; Deploy</strong>
                  <div className="mono">{blast.code_and_iac.effective_owner ?? "NOT_OBSERVED"}</div>
                  {blast.code_and_iac.deployment_pipelines.length > 0 ? (
                    <div className="sec-muted mono">
                      {blast.code_and_iac.deployment_pipelines[0]}
                    </div>
                  ) : null}
                </div>
              </div>
            </div>

            <div className="sec-grid-2">
              <div
                className={`sec-box ${blast.forensic_logs.observed ? "" : "sec-box-not-observed"}`}
              >
                <h4>6 · Forensic Log Sinks (Deduplicated: {blast.forensic_logs.sinks.length})</h4>
                {!blast.forensic_logs.observed ? (
                  <span>NOT_OBSERVED — no CloudTrail / VPC Flow Log / S3 audit sinks linked.</span>
                ) : (
                  blast.forensic_logs.sinks.map((sink) => (
                    <div key={sink} className="mono">
                      <Link className="sec-link" to={`/explorer?q=${encodeURIComponent(sink)}`}>
                        {sink} ↗
                      </Link>
                    </div>
                  ))
                )}
              </div>

              <div
                className={`sec-box ${blast.active_findings.observed ? "" : "sec-box-not-observed"}`}
              >
                <h4>7 · Active Security Findings ({blast.active_findings.count})</h4>
                {!blast.active_findings.observed ? (
                  <span>
                    NOT_OBSERVED — no active cloud findings attached directly to this host.
                  </span>
                ) : (
                  blast.active_findings.items.slice(0, 6).map((item) => {
                    const cveId = extractCveFromText(item.title);
                    return (
                      <div
                        key={item.finding_id}
                        style={{ display: "flex", gap: 6, alignItems: "center", flexWrap: "wrap" }}
                      >
                        <span className={severityPillClass(item.severity)}>{item.severity}</span>
                        {cveId ? (
                          <Link
                            className="sec-link"
                            to={`/vulnerabilities/${encodeURIComponent(cveId)}`}
                          >
                            {item.title} ↗
                          </Link>
                        ) : (
                          <Link
                            className="sec-link"
                            to={`/security?tab=triage&q=${encodeURIComponent(item.title)}`}
                          >
                            {item.title} ↗
                          </Link>
                        )}
                      </div>
                    );
                  })
                )}
              </div>
            </div>
          </>
        ) : null}
      </div>
    </div>
  );
}
