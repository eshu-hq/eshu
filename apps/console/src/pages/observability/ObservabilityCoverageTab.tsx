// pages/observability/ObservabilityCoverageTab.tsx
// Tab 1 (default): Zero-useEffect upgrade of the coverage correlations &
// target × signal matrix view backed by GET /api/v0/observability/coverage/correlations.

import { useState } from "react";

import type { EshuApiClient } from "../../api/client";
import {
  loadObservabilityCoverage,
  type CoverageRow,
  type ObservabilitySnapshot,
} from "../../api/eshuObservability";
import { Badge, Panel } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import { fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ObservabilityCoverageTabProps {
  readonly client?: EshuApiClient;
}

const UNAVAILABLE_SNAPSHOT: ObservabilitySnapshot = {
  rows: [],
  providers: [],
  signals: [],
  source: "unavailable",
};

export function ObservabilityCoverageTab({
  client,
}: ObservabilityCoverageTabProps): React.JSX.Element {
  const [q, setQ] = useState("");
  const [retryNonce, setRetryNonce] = useState(0);

  const res = useAsyncResource(
    () => {
      if (!client) return Promise.resolve(UNAVAILABLE_SNAPSHOT);
      return loadObservabilityCoverage(client);
    },
    [client, retryNonce],
    {
      enabled: Boolean(client),
      fallbackError: "failed",
      initialLoading: Boolean(client),
      resetDataOnReload: true,
    },
  );

  const snap: ObservabilitySnapshot | null = !client
    ? UNAVAILABLE_SNAPSHOT
    : res.loading && !res.data
      ? null
      : (res.data ?? UNAVAILABLE_SNAPSHOT);
  const err = res.error ?? "";

  const rows = (snap?.rows ?? []).filter(
    (r) =>
      q === "" ||
      `${r.provider} ${r.signal} ${r.object} ${r.target} ${r.resourceClass}`
        .toLowerCase()
        .includes(q.toLowerCase()),
  );
  const total = snap?.rows.length ?? 0;
  const covered = (snap?.rows ?? []).filter((r) => r.covered).length;
  const gaps = total - covered;
  const coverageSource = snap === null ? "loading" : snap.source;
  const providers = snap?.providers ?? [];
  const allProvidersUnavailable =
    providers.length > 0
      ? providers.every((p) => p.source === "unavailable")
      : snap?.source === "unavailable";
  const someProvidersUnavailable = providers.some((p) => p.source === "unavailable");
  const providerEmptyMessage = allProvidersUnavailable
    ? "Observability coverage is unavailable for every provider."
    : someProvidersUnavailable
      ? "Some observability providers are unavailable; no coverage rows were returned yet."
      : "No observability coverage from this source - requires the grafana/loki/tempo/mimir collectors.";
  const matrix = buildCoverageMatrix(rows);
  const coverageLoading = snap === null;
  const coverageUnavailable = err !== "" || allProvidersUnavailable;
  const hideCounts = coverageLoading || coverageUnavailable;
  const unavailableSub = err !== "" ? "failed to load" : "API not available";

  return (
    <div className="obs-tab-body" data-testid="observability-coverage-tab">
      {err ? (
        <div className="obs-error-bar" role="alert">
          <span>
            <strong>Coverage load failed:</strong> {err}
          </span>
          <button className="btn ghost" onClick={() => setRetryNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}

      <StudioBentoStrip
        ariaLabel="Observability coverage posture"
        tiles={[
          {
            id: "coverage-correlations",
            kicker: "Coverage correlations",
            sub: coverageLoading
              ? "loading"
              : coverageUnavailable
                ? unavailableSub
                : `${snap.providers.filter((p) => p.total > 0).length} providers reporting`,
            tone: "teal",
            value: hideCounts ? "—" : fmt(total),
          },
          {
            id: "covered",
            kicker: "Covered",
            sub: coverageLoading
              ? "loading"
              : coverageUnavailable
                ? unavailableSub
                : "current signal present",
            tone: "teal",
            value: hideCounts ? "—" : fmt(covered),
          },
          {
            id: "gaps",
            kicker: "Gaps",
            sub: coverageLoading
              ? "loading"
              : coverageUnavailable
                ? unavailableSub
                : "missing or stale",
            tone: "ember",
            value: hideCounts ? "—" : fmt(gaps),
          },
          {
            id: "source",
            kicker: "Source",
            sub: "observability coverage",
            tone: coverageUnavailable ? "warn" : "ember",
            value: err !== "" ? "unavailable" : coverageSource,
          },
        ]}
      />

      {snap !== null ? (
        <Panel
          sub={`${providers.length} observability collectors feeding the graph`}
          title="Signal sources"
        >
          <div className="signal-source-grid">
            {providers.map((p) => (
              <div className="signal-source" key={p.provider}>
                <span className="cglyph" style={{ width: 28, height: 28 }}>
                  {p.provider.slice(0, 1).toUpperCase()}
                </span>
                <span className="cell-stack" style={{ minWidth: 0 }}>
                  <span style={{ fontWeight: 600, fontSize: ".84rem" }}>{p.provider}</span>
                  <small className="mono">{fmt(p.total)} correlations</small>
                </span>
                <span className={`status-pill ${p.source === "unavailable" ? "bad" : ""}`}>
                  <i />
                  {p.source}
                </span>
              </div>
            ))}
          </div>
        </Panel>
      ) : null}

      <div
        className="grid"
        style={{ gridTemplateColumns: "minmax(0,1.25fr) minmax(0,2fr)", gap: "var(--gap)" }}
      >
        <Panel sub="covered / gaps" title="By provider">
          <div
            className="table-scroll"
            role="region"
            aria-label="Coverage by provider table"
            tabIndex={0}
          >
            <table className="tbl">
              <thead>
                <tr>
                  <th>Provider</th>
                  <th>Total</th>
                  <th>Covered</th>
                  <th>Gaps</th>
                  <th>State</th>
                </tr>
              </thead>
              <tbody>
                {providers.map((p) => (
                  <tr key={p.provider}>
                    <td className="t-name">{p.provider}</td>
                    <td className="mono">{fmt(p.total)}</td>
                    <td>
                      <Badge tone="teal">{fmt(p.covered)}</Badge>
                    </td>
                    <td>
                      {p.gaps > 0 ? (
                        <Badge tone="crit">{fmt(p.gaps)}</Badge>
                      ) : (
                        <span className="t-mut">0</span>
                      )}
                    </td>
                    <td>
                      {p.source === "unavailable" ? (
                        <Badge dot tone="crit">
                          {p.source}
                        </Badge>
                      ) : (
                        <span className="t-mut">{p.source}</span>
                      )}
                    </td>
                  </tr>
                ))}
                {snap !== null && snap.providers.every((p) => p.total === 0) ? (
                  <tr>
                    <td className="empty" colSpan={5}>
                      {err ? `Failed to load: ${err}` : providerEmptyMessage}
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
          {snap && snap.signals.length > 0 ? (
            <>
              <div className="section-label" style={{ marginTop: 14 }}>
                By signal
              </div>
              <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                {snap.signals.map((s) => (
                  <Badge key={s.signal} tone="neutral">
                    {s.signal} · {fmt(s.count)}
                  </Badge>
                ))}
              </div>
            </>
          ) : null}
        </Panel>

        <Panel
          className="flush"
          sub="Target × signal — covered · partial/stale · gap"
          title="Coverage matrix"
        >
          {snap === null ? (
            <div className="conn-state" style={{ padding: 40 }}>
              <div aria-hidden className="conn-spinner" />
              <p>Loading observability coverage...</p>
            </div>
          ) : (
            <div
              aria-label="Target by signal coverage matrix"
              className="table-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl wide">
                <thead>
                  <tr>
                    <th>Target</th>
                    {matrix.signals.map((signal) => (
                      <th key={signal}>{signal}</th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {matrix.rows.map((row) => (
                    <tr key={row.target}>
                      <td className="t-name">{row.target}</td>
                      {matrix.signals.map((signal) => {
                        const cell = row.signals.get(signal);
                        return (
                          <td key={signal}>
                            {cell ? (
                              <CoverageBadge row={cell} />
                            ) : (
                              <Badge tone="neutral">gap</Badge>
                            )}
                          </td>
                        );
                      })}
                    </tr>
                  ))}
                  {matrix.rows.length === 0 ? (
                    <tr>
                      <td className="empty" colSpan={Math.max(1, matrix.signals.length + 1)}>
                        No coverage matrix rows from this source.
                      </td>
                    </tr>
                  ) : null}
                </tbody>
              </table>
            </div>
          )}
        </Panel>
      </div>

      <Panel
        action={
          <div className="searchbox" style={{ minWidth: 200, height: 34 }}>
            <input
              aria-label="Filter coverage correlations"
              onChange={(e) => setQ(e.target.value)}
              placeholder="Filter coverage…"
              value={q}
            />
          </div>
        }
        className="flush"
        sub={coverageSource}
        title="Coverage correlations"
      >
        {snap === null ? (
          <div className="conn-state" style={{ padding: 40 }}>
            <div aria-hidden className="conn-spinner" />
            <p>Loading observability coverage...</p>
          </div>
        ) : (
          <div
            aria-label="Observability coverage correlations table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="tbl obs-table">
              <thead>
                <tr>
                  <th>Provider</th>
                  <th>Signal</th>
                  <th>Target</th>
                  <th>Object</th>
                  <th>Resource</th>
                  <th>Source</th>
                  <th>Freshness</th>
                  <th>Status</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => (
                  <tr key={r.id}>
                    <td className="t-name">{r.provider}</td>
                    <td className="t-mut mono obs-wrap-cell" style={{ fontSize: ".78rem" }}>
                      {r.signal}
                    </td>
                    <td className="t-mut obs-wrap-cell" style={{ fontSize: ".78rem" }}>
                      {r.target || "—"}
                    </td>
                    <td className="t-mut obs-wrap-cell" style={{ fontSize: ".78rem" }}>
                      {r.object || "—"}
                    </td>
                    <td className="t-mut obs-wrap-cell" style={{ fontSize: ".76rem" }}>
                      {r.resourceClass || "—"}
                    </td>
                    <td className="t-mut obs-wrap-cell" style={{ fontSize: ".76rem" }}>
                      {r.sourceKind || "—"}
                    </td>
                    <td className="t-mut mono" style={{ fontSize: ".74rem" }}>
                      {r.freshness || "—"}
                    </td>
                    <td>
                      {r.covered ? (
                        <Badge tone="teal">{r.status}</Badge>
                      ) : (
                        <Badge tone="crit">{r.status}</Badge>
                      )}
                    </td>
                  </tr>
                ))}
                {rows.length === 0 ? (
                  <tr>
                    <td className="empty" colSpan={8}>
                      {err
                        ? `Failed to load: ${err}`
                        : "No coverage correlations from this source."}
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </div>
  );
}

function CoverageBadge({ row }: { readonly row: CoverageRow }): React.JSX.Element {
  if (row.covered) return <Badge tone="teal">{row.status}</Badge>;
  if (row.status.toLowerCase() === "stale" || row.freshness.toLowerCase() === "stale")
    return <Badge tone="neutral">{row.status}</Badge>;
  return <Badge tone="crit">{row.status}</Badge>;
}

interface MatrixRow {
  readonly target: string;
  readonly signals: ReadonlyMap<string, CoverageRow>;
}

function buildCoverageMatrix(rows: readonly CoverageRow[]): {
  readonly signals: readonly string[];
  readonly rows: readonly MatrixRow[];
} {
  const signals = [...new Set(rows.map((row) => row.signal).filter(Boolean))].sort((a, b) =>
    a.localeCompare(b),
  );
  const byTarget = new Map<string, Map<string, CoverageRow>>();
  for (const row of rows) {
    const target = row.target || row.object || row.resourceClass || row.provider;
    const current = byTarget.get(target) ?? new Map<string, CoverageRow>();
    current.set(row.signal, row);
    byTarget.set(target, current);
  }
  return {
    signals,
    rows: [...byTarget.entries()]
      .map(([target, targetSignals]) => ({ target, signals: targetSignals }))
      .sort((a, b) => a.target.localeCompare(b.target)),
  };
}
