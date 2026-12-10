// pages/security/SecurityCoverageTab.tsx
// View 6: Coverage, Collector Health & Reducer Backlogs — clickable 5-stage
// correlation bridge scorecard, collector readiness explorer, reducer backlog
// diagnostics from /status/operator-control-plane, and honest disclosure.

import { useState } from "react";
import { Link } from "react-router";

import { handleRowKeyDown } from "./SecurityTriageTab";
import type { EshuApiClient } from "../../api/client";
import { loadSecurityCoverage } from "../../api/securityCommand";
import type { CollectorFleetRow } from "../../api/securityCommandTypes";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface SecurityCoverageTabProps {
  readonly client: EshuApiClient | undefined;
}

type FleetFilter = "attention" | "degraded" | "registered" | "pending" | "disabled" | "healthy";

export function SecurityCoverageTab({ client }: SecurityCoverageTabProps): React.JSX.Element {
  const [bridgeKey, setBridgeKey] = useState<string | null>(null);
  const [filter, setFilter] = useState<FleetFilter>("attention");
  const [search, setSearch] = useState<string>("");
  const [selectedId, setSelectedId] = useState<string>("");

  const { data, loading, error } = useAsyncResource(() => loadSecurityCoverage(client!), [client], {
    enabled: Boolean(client),
    initialLoading: true,
    fallbackError: "Failed to load coverage and collector health.",
    onSuccess: (res) => {
      setSelectedId((cur) => cur || res.collectors[0]?.instance_id || "");
    },
  });

  const activeBridge = data?.bridges.find((b) => b.key === bridgeKey) ?? null;

  const filteredCollectors = (data?.collectors ?? []).filter((c) => {
    if (activeBridge) {
      if (!activeBridge.collector_kinds.includes(c.collector_kind)) return false;
    } else {
      if (filter === "attention") {
        const needsAttention =
          c.health === "degraded" ||
          c.health === "registered" ||
          c.reducer_readback === "pending" ||
          c.promotion_state === "stale" ||
          c.promotion_state === "failed";
        if (!needsAttention) return false;
      } else if (filter === "degraded" && c.health !== "degraded") {
        return false;
      } else if (filter === "registered" && c.health !== "registered") {
        return false;
      } else if (
        filter === "pending" &&
        c.reducer_readback !== "pending" &&
        c.promotion_state !== "stale"
      ) {
        return false;
      } else if (filter === "disabled" && c.health !== "disabled") {
        return false;
      } else if (filter === "healthy" && c.promotion_state !== "implemented") {
        return false;
      }
    }
    if (search.trim()) {
      const needle = search.trim().toLowerCase();
      return [c.instance_id, c.collector_kind, c.detail ?? "", ...c.blockers]
        .join(" ")
        .toLowerCase()
        .includes(needle);
    }
    return true;
  });

  const selected: CollectorFleetRow | undefined =
    filteredCollectors.find((c) => c.instance_id === selectedId) ?? filteredCollectors[0];

  return (
    <div className="sec-page">
      {error ? (
        <div className="sec-banner sec-banner-crit" role="alert">
          {error}
        </div>
      ) : null}

      {loading ? (
        <p className="sec-muted" role="status">
          Loading correlation coverage, collector readiness, and reducer queues…
        </p>
      ) : data ? (
        <>
          {/* 1. Clickable 5-Stage Correlation Bridge Scorecard */}
          <div className="sec-panel-hd">
            <span className="sec-muted">
              <strong>Correlation Bridge Coverage</strong> — click any card to filter the collector
              fleet to its upstream lanes
            </span>
            {bridgeKey ? (
              <button type="button" className="sec-chip" onClick={() => setBridgeKey(null)}>
                Clear bridge filter ×
              </button>
            ) : null}
          </div>
          <div className="sec-kpis-5">
            {data.bridges.map((b) => {
              const isGap = b.percent < 50;
              return (
                <button
                  key={b.key}
                  type="button"
                  className={`sec-kpi sec-kpi-btn ${isGap ? "sec-kpi-gap" : ""} ${
                    bridgeKey === b.key ? "active" : ""
                  }`}
                  onClick={() => setBridgeKey((cur) => (cur === b.key ? null : b.key))}
                >
                  <span className="sec-kpi-lbl">{b.label}</span>
                  <span
                    className="sec-kpi-val"
                    style={{
                      color:
                        b.percent >= 90
                          ? "var(--low)"
                          : b.percent >= 25
                            ? "var(--high)"
                            : "var(--crit)",
                    }}
                  >
                    {b.percent.toFixed(1)}%
                  </span>
                  <span className="sec-kpi-sub mono">
                    {b.matched.toLocaleString()} / {b.total.toLocaleString()}
                  </span>
                  <span className="sec-kpi-sub">{b.hint}</span>
                </button>
              );
            })}
          </div>

          {/* 2. Fleet & Promotion Readiness KPIs */}
          <div className="sec-kpis">
            <button
              type="button"
              className={`sec-kpi sec-kpi-btn ${!bridgeKey && filter === "attention" ? "active" : ""}`}
              onClick={() => {
                setBridgeKey(null);
                setFilter("attention");
              }}
            >
              <span className="sec-kpi-lbl">Fleet Health (/status/collectors)</span>
              <span className="sec-kpi-val" style={{ color: "var(--low)" }}>
                {data.health_counts.observed} / {data.health_counts.total}
              </span>
              <span className="sec-kpi-sub">
                {data.health_counts.degraded} degraded · {data.health_counts.registered} reg ·{" "}
                {data.health_counts.disabled} disabled
              </span>
            </button>
            <button
              type="button"
              className={`sec-kpi sec-kpi-btn ${!bridgeKey && filter === "healthy" ? "active" : ""}`}
              onClick={() => {
                setBridgeKey(null);
                setFilter("healthy");
              }}
            >
              <span className="sec-kpi-lbl">Promotion Implemented</span>
              <span className="sec-kpi-val" style={{ color: "var(--low)" }}>
                {data.promotion_counts.implemented} / {data.promotion_counts.total}
              </span>
              <span className="sec-kpi-sub">Click to list implemented lanes</span>
            </button>
            <button
              type="button"
              className={`sec-kpi sec-kpi-btn ${!bridgeKey && filter === "pending" ? "active" : ""}`}
              onClick={() => {
                setBridgeKey(null);
                setFilter("pending");
              }}
            >
              <span className="sec-kpi-lbl">Partial / Pending Readback</span>
              <span className="sec-kpi-val" style={{ color: "var(--high)" }}>
                {data.promotion_counts.partial}
              </span>
              <span className="sec-kpi-sub">
                {data.promotion_counts.failed} failed · {data.promotion_counts.stale} stale · Click
                to filter
              </span>
            </button>
            <button
              type="button"
              className={`sec-kpi sec-kpi-btn ${!bridgeKey && filter === "degraded" ? "active" : ""}`}
              onClick={() => {
                setBridgeKey(null);
                setFilter("degraded");
              }}
            >
              <span className="sec-kpi-lbl">Reducer Queue Backlog</span>
              <span
                className="sec-kpi-val"
                style={{ color: data.queue_dead_letter > 0 ? "var(--crit)" : "var(--high)" }}
              >
                {data.queue_outstanding.toLocaleString()}
              </span>
              <span className="sec-kpi-sub">
                {data.queue_retrying.toLocaleString()} retrying ·{" "}
                {data.queue_dead_letter.toLocaleString()} dead-letter
              </span>
            </button>
          </div>

          {data.posture_collector_mismatch ? (
            <div className="sec-banner">
              <span>
                <strong>API Consistency Note:</strong> {data.posture_collector_mismatch}
              </span>
            </div>
          ) : null}

          {/* 3. Interactive Collector Fleet Explorer */}
          <div className="sec-panel">
            <div className="sec-panel-hd">
              <h3>Collector Fleet &amp; Promotion Readiness ({filteredCollectors.length} shown)</h3>
              <input
                type="search"
                className="sec-input"
                aria-label="Filter collectors"
                placeholder="Filter instance, kind, blocker…"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
            </div>

            <div className="sec-subtabs">
              {(
                [
                  ["attention", "Attention Needed"],
                  ["degraded", `Degraded (${data.health_counts.degraded})`],
                  ["registered", `Registered (${data.health_counts.registered})`],
                  ["pending", "Readback Pending / Stale"],
                  ["disabled", `Disabled (${data.health_counts.disabled})`],
                  ["healthy", `Implemented (${data.promotion_counts.implemented})`],
                ] as const
              ).map(([id, label]) => (
                <button
                  key={id}
                  type="button"
                  className={`sec-chip ${!bridgeKey && filter === id ? "active" : ""}`}
                  onClick={() => {
                    setBridgeKey(null);
                    setFilter(id);
                  }}
                >
                  {label}
                </button>
              ))}
            </div>

            {selected ? (
              <div className="sec-drawer" aria-label="Collector diagnostic drawer">
                <div className="sec-panel-hd">
                  <strong className="mono">{selected.instance_id}</strong>
                  <div className="sec-toolbar">
                    <Link className="sec-btn sec-btn-primary" to="/collector-readiness">
                      Open /collector-readiness ↗
                    </Link>
                    <Link className="sec-btn" to="/operations">
                      Open /operations ↗
                    </Link>
                  </div>
                </div>
                <div className="sec-grid-2">
                  <div className="sec-box">
                    <h4>Readiness &amp; Telemetry Contract</h4>
                    <div className="mono">
                      Kind: {selected.collector_kind} · Claim: {selected.claim_state}
                    </div>
                    <div className="mono">
                      Obs: {selected.observation_count.toLocaleString()} · Readback:{" "}
                      {selected.reducer_readback}
                    </div>
                    {selected.last_observed_at ? (
                      <div className="mono">Last proof: {selected.last_observed_at}</div>
                    ) : null}
                    {selected.telemetry_handles.length > 0 ? (
                      <div className="mono sec-muted">
                        Telemetry: {selected.telemetry_handles.join(", ")}
                      </div>
                    ) : null}
                  </div>
                  <div className="sec-box">
                    <h4>Root Cause &amp; Recommended Action</h4>
                    {selected.blockers.length > 0 ? (
                      <div className="sec-code">{selected.blockers.join(" · ")}</div>
                    ) : (
                      <span className="sec-muted">No active blockers.</span>
                    )}
                    {selected.recommended_next_action ? (
                      <div>
                        <strong>Next action:</strong> {selected.recommended_next_action}
                      </div>
                    ) : null}
                  </div>
                </div>
              </div>
            ) : null}

            <div className="sec-tbl-wrap">
              <table className="sec-tbl">
                <thead>
                  <tr>
                    <th>Collector Instance</th>
                    <th>Kind</th>
                    <th>Health / Promo</th>
                    <th>Readback</th>
                    <th className="sec-num">Obs</th>
                    <th>Blocker / Diagnosis</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredCollectors.slice(0, 80).map((c) => (
                    <tr
                      key={c.instance_id}
                      tabIndex={0}
                      aria-selected={selected?.instance_id === c.instance_id}
                      className={selected?.instance_id === c.instance_id ? "selected" : ""}
                      onClick={() => setSelectedId(c.instance_id)}
                      onKeyDown={(e) => handleRowKeyDown(e, () => setSelectedId(c.instance_id))}
                    >
                      <td className="mono" style={{ fontWeight: 700 }}>
                        {c.instance_id}
                      </td>
                      <td className="mono sec-muted">{c.collector_kind}</td>
                      <td>
                        <span className={healthPillClass(c.health)}>{c.health}</span>{" "}
                        {c.promotion_state !== c.health ? (
                          <span className={healthPillClass(c.promotion_state)}>
                            {c.promotion_state}
                          </span>
                        ) : null}
                      </td>
                      <td>
                        <span className={healthPillClass(c.reducer_readback)}>
                          {c.reducer_readback}
                        </span>
                      </td>
                      <td className="mono sec-num">{c.observation_count.toLocaleString()}</td>
                      <td>{c.blockers[0] ?? c.detail ?? "Healthy"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>

          {/* 4. Live Reducer Domain Backlogs & Deferrals */}
          <div className="sec-panel">
            <div className="sec-panel-hd">
              <h3>Reducer Domain Backlogs &amp; Deferrals (/status/operator-control-plane)</h3>
              {data.latest_failure ? (
                <span className="sec-pill sec-pill-high mono">
                  Latest defer/fail: {data.latest_failure.domain} (
                  {data.latest_failure.failure_class})
                </span>
              ) : null}
            </div>
            <div className="sec-tbl-wrap">
              <table className="sec-tbl">
                <thead>
                  <tr>
                    <th>Reducer Domain</th>
                    <th className="sec-num">Outstanding</th>
                    <th className="sec-num">Retrying</th>
                    <th className="sec-num">In Flight</th>
                    <th className="sec-num">Dead Letter</th>
                    <th className="sec-num">Oldest Age</th>
                  </tr>
                </thead>
                <tbody>
                  {data.reducer_domains.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="sec-muted">
                        All reducer domains are drained.
                      </td>
                    </tr>
                  ) : (
                    data.reducer_domains.slice(0, 15).map((d) => (
                      <tr key={d.domain}>
                        <td className="mono" style={{ fontWeight: 700 }}>
                          {d.domain}
                        </td>
                        <td className="mono sec-num">{d.outstanding.toLocaleString()}</td>
                        <td
                          className="mono sec-num"
                          style={{ color: d.retrying > 0 ? "var(--high)" : undefined }}
                        >
                          {d.retrying.toLocaleString()}
                        </td>
                        <td className="mono sec-num">{d.in_flight}</td>
                        <td
                          className="mono sec-num"
                          style={{ color: d.dead_letter > 0 ? "var(--crit)" : undefined }}
                        >
                          {d.dead_letter.toLocaleString()}
                        </td>
                        <td className="mono sec-num">{formatAge(d.oldest_age_seconds)}</td>
                      </tr>
                    ))
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </>
      ) : null}
    </div>
  );
}

function healthPillClass(state: string): string {
  switch (state) {
    case "observed":
    case "implemented":
    case "available":
      return "sec-pill sec-pill-ok";
    case "degraded":
    case "failed":
      return "sec-pill sec-pill-crit";
    case "registered":
    case "partial":
    case "pending":
    case "stale":
      return "sec-pill sec-pill-high";
    default:
      return "sec-pill";
  }
}

function formatAge(seconds: number): string {
  if (seconds <= 0) return "0s";
  if (seconds < 60) return `${Math.round(seconds)}s`;
  if (seconds < 3600) return `${Math.round(seconds / 60)}m`;
  return `${(seconds / 3600).toFixed(1)}h`;
}
