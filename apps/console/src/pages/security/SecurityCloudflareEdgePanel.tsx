// pages/security/SecurityCloudflareEdgePanel.tsx
// View 5b: Cloudflare Edge & Origin Bypass with interactive Zone -> DNS Records
// and DNS Record -> Detail + Zone drilldown backed by /api/v0/cloud/dns-records.

import { useState } from "react";

import { SecurityCloudflareWafRulesetDetail } from "./SecurityCloudflareWafRulesetDetail";
import { handleRowKeyDown } from "./SecurityTriageTab";
import type { EshuApiClient } from "../../api/client";
import {
  loadCloudflareDnsRecordDetails,
  loadCloudflareZoneDnsRecords,
} from "../../api/securityCommand";
import type { CloudflareEdgeRecord, CloudflareEdgeSummary } from "../../api/securityCommandTypes";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface SecurityCloudflareEdgePanelProps {
  readonly client: EshuApiClient | undefined;
  readonly cf: CloudflareEdgeSummary | null;
  readonly cfFallback: boolean;
  readonly onInspectHost: (hostId: string) => void;
}

function inferZoneFromHostname(
  hostname: string,
  knownZones: readonly string[],
): string | undefined {
  const lower = hostname.toLowerCase();
  let best: string | undefined;
  for (const z of knownZones) {
    const zl = z.toLowerCase();
    if (lower === zl || lower.endsWith(`.${zl}`)) {
      if (!best || zl.length > best.length) best = z;
    }
  }
  return best;
}

export function SecurityCloudflareEdgePanel({
  client,
  cf,
  cfFallback,
  onInspectHost,
}: SecurityCloudflareEdgePanelProps): React.JSX.Element {
  const [cfTypeFilter, setCfTypeFilter] = useState<string>("cloudflare_dns_record");
  const [cfSearch, setCfSearch] = useState<string>("");

  // Zone drilldown state
  const [selectedZone, setSelectedZone] = useState<string>("");
  const [zoneSearch, setZoneSearch] = useState<string>("");

  // DNS Record drilldown state
  const [selectedRecord, setSelectedRecord] = useState<CloudflareEdgeRecord | null>(null);

  // WAF ruleset drilldown state (#12491): store uid so data refreshes stay fresh.
  const [selectedRulesetUid, setSelectedRulesetUid] = useState<string | null>(null);
  const selectedRuleset =
    selectedRulesetUid !== null
      ? ((cf?.records ?? []).find(
          (r) => r.resource_type === "cloudflare_waf_ruleset" && r.uid === selectedRulesetUid,
        ) ?? null)
      : null;

  const knownZones = (cf?.records ?? [])
    .filter((r) => r.resource_type === "cloudflare_zone")
    .map((r) => r.name);

  const {
    data: zoneRes,
    loading: zoneLoading,
    error: zoneError,
  } = useAsyncResource(
    () => loadCloudflareZoneDnsRecords(client!, selectedZone),
    [client, selectedZone],
    {
      enabled: Boolean(client && selectedZone),
      resetDataOnReload: true,
      fallbackError: "Failed to load zone DNS records.",
      onSuccess: () => setZoneSearch(""),
    },
  );
  const zoneRecords = zoneRes?.records ?? [];
  const zoneTruncated = zoneRes?.truncated ?? false;

  const {
    data: loadedRecordDetails,
    loading: recordLoading,
    error: recordError,
  } = useAsyncResource(
    () => loadCloudflareDnsRecordDetails(client!, selectedRecord!.name),
    [client, selectedRecord],
    {
      enabled: Boolean(client && selectedRecord),
      resetDataOnReload: true,
      fallbackError: "Failed to load DNS record details.",
    },
  );
  const recordDetails = loadedRecordDetails ?? [];

  function openZone(zoneName: string): void {
    setSelectedRecord(null);
    setCfTypeFilter("cloudflare_zone");
    setSelectedZone(zoneName);
  }

  return (
    <>
      <div className="sec-kpis">
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${cfTypeFilter === "cloudflare_dns_record" ? "active" : ""}`}
          onClick={() => setCfTypeFilter("cloudflare_dns_record")}
        >
          <span className="sec-kpi-lbl">DNS Records</span>
          <span className="sec-kpi-val">{(cf?.dns_records ?? 0).toLocaleString()}</span>
          <span className="sec-kpi-sub">Click any record to inspect targets &amp; zone</span>
        </button>
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${cfTypeFilter === "cloudflare_zone" ? "active" : ""}`}
          onClick={() => setCfTypeFilter("cloudflare_zone")}
        >
          <span className="sec-kpi-lbl">Zones</span>
          <span className="sec-kpi-val">{(cf?.zones ?? 0).toLocaleString()}</span>
          <span className="sec-kpi-sub">Click any zone to list its DNS records</span>
        </button>
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${cfTypeFilter === "cloudflare_waf_ruleset" ? "active" : ""}`}
          onClick={() => setCfTypeFilter("cloudflare_waf_ruleset")}
        >
          <span className="sec-kpi-lbl">WAF Rulesets</span>
          <span className="sec-kpi-val" style={{ color: "var(--low)" }}>
            {(cf?.waf_rulesets ?? 0).toLocaleString()}
          </span>
          <span className="sec-kpi-sub">Click to filter WAF rulesets</span>
        </button>
        <button
          type="button"
          className={`sec-kpi sec-kpi-btn ${cfTypeFilter === "cloudflare_access_app" ? "active" : ""}`}
          onClick={() => setCfTypeFilter("cloudflare_access_app")}
        >
          <span className="sec-kpi-lbl">Zero Trust Access / Bypass Risk</span>
          <span
            className="sec-kpi-val"
            style={{ color: (cf?.bypass_risk_count ?? 0) > 0 ? "var(--crit)" : "var(--blue)" }}
          >
            {(cf?.access_apps ?? 0).toLocaleString()} /{" "}
            {(cf?.bypass_risk_count ?? 0).toLocaleString()}
          </span>
          <span className="sec-kpi-sub">Click to filter Access apps</span>
        </button>
      </div>

      {cfFallback ? (
        <div className="sec-banner sec-banner-warn">
          <span>
            <strong>Cloud inventory fallback:</strong> Exact totals come from{" "}
            <span className="mono">/api/v0/cloud/resources/summary</span> and record details from{" "}
            <span className="mono">/api/v0/cloud/dns-records</span>.{" "}
            <span className="mono">GET /api/v0/security/edge/cloudflare</span> adds origin-bypass
            scoring and downstream toxic-host links when enabled.
          </span>
        </div>
      ) : null}

      <div className="sec-toolbar">
        <input
          type="search"
          className="sec-input"
          aria-label="Filter Cloudflare edge resources"
          placeholder="Filter hostname, zone, ruleset, access app…"
          value={cfSearch}
          onChange={(e) => setCfSearch(e.target.value)}
        />
        {(
          [
            ["cloudflare_dns_record", `DNS Records (${(cf?.dns_records ?? 0).toLocaleString()})`],
            ["cloudflare_zone", `Zones (${(cf?.zones ?? 0).toLocaleString()})`],
            [
              "cloudflare_waf_ruleset",
              `WAF Rulesets (${(cf?.waf_rulesets ?? 0).toLocaleString()})`,
            ],
            ["cloudflare_access_app", `Access Apps (${(cf?.access_apps ?? 0).toLocaleString()})`],
            ["all", "All"],
          ] as const
        ).map(([val, lbl]) => (
          <button
            key={val}
            type="button"
            className={`sec-chip ${cfTypeFilter === val ? "active" : ""}`}
            onClick={() => setCfTypeFilter(val)}
          >
            {lbl}
          </button>
        ))}
      </div>

      {cfTypeFilter === "cloudflare_dns_record" || cfTypeFilter === "all" ? (
        <>
          {selectedRecord ? (
            <div className="sec-drawer" aria-label="DNS record details">
              <div className="sec-panel-hd">
                <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
                  <strong className="mono">{selectedRecord.name}</strong>
                  {selectedRecord.proxied === true ? (
                    <span className="sec-pill sec-pill-ok">Proxied</span>
                  ) : selectedRecord.proxied === false ? (
                    <span className="sec-pill sec-pill-high">DNS-Only</span>
                  ) : null}
                  {recordDetails[0]?.hosted_zone_name || selectedRecord.zone_name ? (
                    <button
                      type="button"
                      className="sec-chip"
                      onClick={() =>
                        openZone(
                          recordDetails[0]?.hosted_zone_name ?? selectedRecord.zone_name ?? "",
                        )
                      }
                    >
                      Zone: {recordDetails[0]?.hosted_zone_name ?? selectedRecord.zone_name} →
                    </button>
                  ) : null}
                </div>
                <button type="button" className="sec-chip" onClick={() => setSelectedRecord(null)}>
                  Close record
                </button>
              </div>
              {recordLoading ? (
                <p className="sec-muted" role="status">
                  Loading DNS record details from /api/v0/cloud/dns-records…
                </p>
              ) : recordError ? (
                <div className="sec-banner sec-banner-crit" role="alert">
                  <span>{recordError}</span>
                </div>
              ) : recordDetails.length === 0 ? (
                <p className="sec-muted">
                  No matching rows returned in <span className="mono">dns_records_current</span> for{" "}
                  <span className="mono">{selectedRecord.name}</span>.
                </p>
              ) : (
                <div className="sec-tbl-wrap">
                  <table className="sec-tbl">
                    <thead>
                      <tr>
                        <th>Zone</th>
                        <th>Type</th>
                        <th>Targets</th>
                        <th className="sec-num">TTL</th>
                        <th>Resolved Origin</th>
                      </tr>
                    </thead>
                    <tbody>
                      {recordDetails.map((d) => (
                        <tr key={d.record_uid}>
                          <td className="mono">
                            <button
                              type="button"
                              className="sec-link"
                              onClick={() => openZone(d.hosted_zone_name)}
                            >
                              {d.hosted_zone_name} →
                            </button>
                          </td>
                          <td>
                            <span className="sec-pill">{d.record_type}</span>
                          </td>
                          <td className="mono">
                            {d.targets.length > 0 ? d.targets.join(", ") : "—"}
                          </td>
                          <td className="mono sec-num">
                            {d.ttl !== undefined ? (d.ttl === 1 ? "Auto" : d.ttl) : "—"}
                          </td>
                          <td className="mono">
                            {d.target_cloud_resource_uid ? (
                              <button
                                type="button"
                                className="sec-link"
                                onClick={() => onInspectHost(d.target_cloud_resource_uid!)}
                              >
                                Inspect origin →
                              </button>
                            ) : (
                              <span className="sec-muted">—</span>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          ) : null}

          <div className="sec-tbl-wrap">
            <table className="sec-tbl">
              <thead>
                <tr>
                  <th>Hostname (Click row for targets &amp; zone)</th>
                  <th>Zone</th>
                  <th>Proxy / State</th>
                  <th>Origin Bypass State</th>
                  <th>Matched Origin</th>
                </tr>
              </thead>
              <tbody>
                {(cf?.records ?? [])
                  .filter((r) => cfTypeFilter === "all" || r.resource_type === cfTypeFilter)
                  .filter((r) => {
                    if (!cfSearch.trim()) return true;
                    const needle = cfSearch.trim().toLowerCase();
                    return [
                      r.name,
                      r.resource_type,
                      r.zone_name ?? "",
                      r.status ?? "",
                      r.matched_origin_name ?? "",
                    ]
                      .join(" ")
                      .toLowerCase()
                      .includes(needle);
                  })
                  .slice(0, 100)
                  .map((rec) => {
                    const zoneLabel =
                      rec.zone_name ??
                      (rec.resource_type === "cloudflare_dns_record"
                        ? inferZoneFromHostname(rec.name, knownZones)
                        : undefined);
                    const isDns = rec.resource_type === "cloudflare_dns_record";
                    return (
                      <tr
                        key={rec.uid}
                        tabIndex={isDns ? 0 : undefined}
                        aria-selected={isDns ? selectedRecord?.uid === rec.uid : undefined}
                        className={selectedRecord?.uid === rec.uid ? "selected" : ""}
                        onClick={
                          isDns
                            ? () => setSelectedRecord((cur) => (cur?.uid === rec.uid ? null : rec))
                            : undefined
                        }
                        onKeyDown={
                          isDns
                            ? (e) =>
                                handleRowKeyDown(e, () =>
                                  setSelectedRecord((cur) => (cur?.uid === rec.uid ? null : rec)),
                                )
                            : undefined
                        }
                      >
                        <td className="mono" style={{ fontWeight: 700 }}>
                          {rec.name}
                          {rec.dns_record_type ? (
                            <span className="sec-pill" style={{ marginLeft: 8 }}>
                              {rec.dns_record_type}
                            </span>
                          ) : null}
                        </td>
                        <td className="mono">
                          {zoneLabel ? (
                            <button
                              type="button"
                              className="sec-link"
                              onClick={(e) => {
                                e.stopPropagation();
                                openZone(zoneLabel);
                              }}
                            >
                              {zoneLabel}
                            </button>
                          ) : (
                            <span className="sec-muted">Click row to resolve</span>
                          )}
                        </td>
                        <td>
                          {isDns ? (
                            rec.proxied === true ? (
                              <span className="sec-pill sec-pill-ok">Proxied</span>
                            ) : rec.proxied === false ? (
                              <span className="sec-pill sec-pill-high">DNS-Only</span>
                            ) : (
                              <span className="sec-muted">{rec.status ?? "—"}</span>
                            )
                          ) : (
                            <span className="sec-pill">{rec.status ?? "—"}</span>
                          )}
                        </td>
                        <td>
                          {isDns ? (
                            <span
                              className={`sec-pill ${
                                rec.origin_bypass_state === "bypass_risk"
                                  ? "sec-pill-crit"
                                  : rec.origin_bypass_state === "protected"
                                    ? "sec-pill-ok"
                                    : ""
                              }`}
                            >
                              {rec.origin_bypass_state}
                            </span>
                          ) : (
                            <span className="sec-muted">N/A</span>
                          )}
                        </td>
                        <td className="mono">
                          {rec.matched_origin_uid ? (
                            <button
                              type="button"
                              className="sec-link"
                              onClick={(e) => {
                                e.stopPropagation();
                                onInspectHost(rec.matched_origin_uid!);
                              }}
                            >
                              {rec.matched_origin_name ?? rec.matched_origin_uid} →
                            </button>
                          ) : isDns ? (
                            <span className="sec-muted">NOT_OBSERVED</span>
                          ) : (
                            <span className="sec-muted">—</span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
              </tbody>
            </table>
          </div>
        </>
      ) : (
        <>
          {cfTypeFilter === "cloudflare_zone" && selectedZone ? (
            <div className="sec-drawer" aria-label="Zone DNS records">
              <div className="sec-panel-hd">
                <div style={{ display: "flex", alignItems: "center", gap: 8, flexWrap: "wrap" }}>
                  <strong className="mono">DNS Records · {selectedZone}</strong>
                  <span className="sec-muted mono">
                    {zoneLoading
                      ? "Loading…"
                      : `${zoneRecords.length}${zoneTruncated ? "+" : ""} records`}
                  </span>
                </div>
                <button type="button" className="sec-chip" onClick={() => setSelectedZone("")}>
                  Close zone
                </button>
              </div>
              {zoneError ? (
                <div className="sec-banner sec-banner-crit" role="alert">
                  {zoneError}
                </div>
              ) : zoneLoading ? (
                <p className="sec-muted" role="status">
                  Loading DNS records for {selectedZone}…
                </p>
              ) : (
                <>
                  <div className="sec-toolbar">
                    <input
                      type="search"
                      className="sec-input"
                      aria-label="Filter zone DNS records"
                      placeholder="Filter record name, type (A/CNAME/TXT), target…"
                      value={zoneSearch}
                      onChange={(e) => setZoneSearch(e.target.value)}
                    />
                  </div>
                  <div className="sec-tbl-wrap">
                    <table className="sec-tbl">
                      <thead>
                        <tr>
                          <th>Record Name</th>
                          <th>Type</th>
                          <th>Targets</th>
                          <th className="sec-num">TTL</th>
                          <th>Resolved Origin</th>
                        </tr>
                      </thead>
                      <tbody>
                        {zoneRecords
                          .filter((r) => {
                            if (!zoneSearch.trim()) return true;
                            const needle = zoneSearch.trim().toLowerCase();
                            return [r.record_name, r.record_type, ...r.targets]
                              .join(" ")
                              .toLowerCase()
                              .includes(needle);
                          })
                          .map((rec) => (
                            <tr key={rec.record_uid}>
                              <td className="mono" style={{ fontWeight: 700 }}>
                                {rec.record_name}
                              </td>
                              <td>
                                <span className="sec-pill">{rec.record_type}</span>
                              </td>
                              <td className="mono">
                                {rec.targets.length > 0 ? rec.targets.join(", ") : "—"}
                              </td>
                              <td className="mono sec-num">
                                {rec.ttl !== undefined ? (rec.ttl === 1 ? "Auto" : rec.ttl) : "—"}
                              </td>
                              <td className="mono">
                                {rec.target_cloud_resource_uid ? (
                                  <button
                                    type="button"
                                    className="sec-link"
                                    onClick={() => onInspectHost(rec.target_cloud_resource_uid!)}
                                  >
                                    Inspect origin →
                                  </button>
                                ) : (
                                  <span className="sec-muted">—</span>
                                )}
                              </td>
                            </tr>
                          ))}
                      </tbody>
                    </table>
                  </div>
                </>
              )}
            </div>
          ) : null}

          {cfTypeFilter === "cloudflare_waf_ruleset" && selectedRuleset ? (
            <SecurityCloudflareWafRulesetDetail
              record={selectedRuleset}
              onClose={() => setSelectedRulesetUid(null)}
            />
          ) : null}

          <div className="sec-tbl-wrap">
            <table className="sec-tbl">
              <thead>
                <tr>
                  <th>
                    {cfTypeFilter === "cloudflare_zone"
                      ? "Zone (Click row to inspect DNS records)"
                      : cfTypeFilter === "cloudflare_waf_ruleset"
                        ? "Ruleset (Click row to inspect rules)"
                        : "Resource Name"}
                  </th>
                  <th>Type</th>
                  <th>State</th>
                  <th>Zone / Scope</th>
                  {cfTypeFilter === "cloudflare_waf_ruleset" ? (
                    <>
                      <th>Phase</th>
                      <th className="sec-num">Rules enabled / total</th>
                    </>
                  ) : null}
                </tr>
              </thead>
              <tbody>
                {(cf?.records ?? [])
                  .filter((r) => r.resource_type === cfTypeFilter)
                  .filter((r) => {
                    if (!cfSearch.trim()) return true;
                    const needle = cfSearch.trim().toLowerCase();
                    return [r.name, r.zone_name ?? "", r.status ?? "", r.phase ?? "", r.kind ?? ""]
                      .join(" ")
                      .toLowerCase()
                      .includes(needle);
                  })
                  .slice(0, 100)
                  .map((rec) => {
                    const isZone = cfTypeFilter === "cloudflare_zone";
                    const isWaf = cfTypeFilter === "cloudflare_waf_ruleset";
                    const toggleRow = isZone
                      ? (): void => setSelectedZone((cur) => (cur === rec.name ? "" : rec.name))
                      : isWaf
                        ? (): void =>
                            setSelectedRulesetUid((cur) => (cur === rec.uid ? null : rec.uid))
                        : undefined;
                    return (
                      <tr
                        key={rec.uid}
                        tabIndex={toggleRow ? 0 : undefined}
                        aria-selected={
                          isZone
                            ? selectedZone === rec.name
                            : isWaf
                              ? selectedRuleset?.uid === rec.uid
                              : undefined
                        }
                        aria-expanded={isWaf ? selectedRuleset?.uid === rec.uid : undefined}
                        className={
                          (isZone && selectedZone === rec.name) ||
                          (isWaf && selectedRuleset?.uid === rec.uid)
                            ? "selected"
                            : ""
                        }
                        onClick={toggleRow}
                        onKeyDown={toggleRow ? (e) => handleRowKeyDown(e, toggleRow) : undefined}
                      >
                        <td className="mono" style={{ fontWeight: 700 }}>
                          {rec.name}
                        </td>
                        <td className="mono sec-muted">{rec.resource_type}</td>
                        <td>
                          <span
                            className={
                              rec.status === "active" || rec.status === "enabled"
                                ? "sec-pill sec-pill-ok"
                                : "sec-pill"
                            }
                          >
                            {rec.status ?? "—"}
                          </span>
                        </td>
                        <td className="mono sec-muted">
                          {isZone ? "Click to load DNS records →" : (rec.zone_name ?? "—")}
                        </td>
                        {isWaf ? (
                          <>
                            <td className="mono">{rec.phase ?? "—"}</td>
                            <td className="mono sec-num">
                              {rec.rule_count !== undefined
                                ? `${rec.enabled_rule_count ?? "—"} / ${rec.rule_count}`
                                : "—"}
                            </td>
                          </>
                        ) : null}
                      </tr>
                    );
                  })}
              </tbody>
            </table>
          </div>
        </>
      )}
    </>
  );
}
