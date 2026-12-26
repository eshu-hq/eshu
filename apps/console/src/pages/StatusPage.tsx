import type React from "react";
import { useMemo, useState } from "react";

import {
  PipelineSection,
  STATUS_PIPELINE_LABEL,
  STATUS_STATE_COLOR,
  StatusHero,
} from "./StatusOverviewPanels";
import type { EshuApiClient } from "../api/client";
import {
  loadStatusOverview,
  type StatusCollectorRow,
  type StatusCollectorState,
  type StatusOverview,
} from "../api/statusOverview";
import { Badge, CollectorGlyph, Panel } from "../components/atoms";
import { StudioBentoStrip, type StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { StudioHeader } from "../components/studio/StudioHeader";
import { fmt } from "../console/types";
import { usePolledResource } from "../hooks/usePolledResource";
import "./liveInventory.css";
import "./statusPage.css";

// StatusPage is the operator overview answering "is Eshu busy / done / stuck,
// and where" (issue #3400). It is the first OVERVIEW nav item. The hero shows
// overall indexing %, the core table shows per-collector live state
// (Stalled / Catching Up / Up To Date) with a catch-up progress bar, work-item
// count, source volume, and last-run age, and the pipeline section shows the
// ingest -> reduce -> project -> query generation lifecycle. All data comes from
// bounded status reads and the view live-refreshes on a short poll so progress
// visibly moves during indexing.

const STATE_LABEL: Record<StatusCollectorState, string> = {
  stalled: "Stalled",
  catching_up: "Catching Up",
  up_to_date: "Up To Date",
};

const STATE_TONE: Record<StatusCollectorState, "crit" | "warn" | "teal"> = {
  stalled: "crit",
  catching_up: "warn",
  up_to_date: "teal",
};

// defaultPollMs keeps progress visibly moving during indexing. The four backing
// reads are now issued in parallel (fix for issue #3441), so each poll cycle
// takes ~2s at peak. 12s gives the cycle room to complete and the operator time
// to read the result before the next refresh fires.
const defaultPollMs = 12000;

export function StatusPage({
  client,
  pollMs = defaultPollMs,
}: {
  readonly client?: EshuApiClient;
  readonly pollMs?: number;
}): React.JSX.Element {
  const [paused, setPaused] = useState(false);
  const [refreshNonce, setRefreshNonce] = useState(0);
  const [stateFilter, setStateFilter] = useState<"all" | StatusCollectorState>("all");
  const [query, setQuery] = useState("");
  const intervalMs = pollMs > 0 ? pollMs : defaultPollMs;

  const polled = usePolledResource<StatusOverview>(
    () => loadStatusOverview(client!),
    [client, refreshNonce],
    {
      enabled: Boolean(client),
      intervalMs,
      shouldPoll: () => !paused,
      fallbackError: "Status is unavailable from this source.",
    },
  );
  const overview = client ? polled.data : null;

  function handleTogglePause(): void {
    const nextPaused = !paused;
    setPaused(nextPaused);
    if (!nextPaused) setRefreshNonce((n) => n + 1);
  }

  if (overview === null) {
    return (
      <div className="page status-page" data-page-loading="">
        <div className="conn-state compact">
          <div className="conn-spinner" aria-hidden />
          <p>Loading status…</p>
        </div>
      </div>
    );
  }

  const unavailable = overview.provenance === "unavailable";
  const stalledCount = overview.collectors.filter((row) => row.state === "stalled").length;
  const inFlightTotal = overview.queue.outstanding + overview.queue.inFlight;
  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "status-indexing",
      kicker: "Indexing progress",
      value: unavailable ? "—" : `${overview.indexingPercent}%`,
      sub: unavailable ? "source offline" : `${fmt(overview.repositories)} repositories tracked`,
      tone: unavailable
        ? "neutral"
        : overview.indexingPercent >= 99
          ? "teal"
          : overview.indexingPercent >= 60
            ? "warn"
            : "crit",
    },
    {
      id: "status-collectors",
      kicker: "Collectors",
      value: unavailable ? "—" : overview.collectors.length,
      sub: unavailable
        ? "source offline"
        : stalledCount > 0
          ? `${stalledCount} stalled`
          : "none stalled",
      tone: unavailable ? "neutral" : stalledCount > 0 ? "crit" : "teal",
    },
    {
      id: "status-queue",
      kicker: "Queue in flight",
      value: unavailable ? "—" : fmt(inFlightTotal),
      sub: unavailable ? "source offline" : `${fmt(overview.queue.deadLetter)} dead-lettered`,
      tone: unavailable ? "neutral" : overview.queue.deadLetter > 0 ? "crit" : "violet",
    },
    {
      id: "status-pipeline",
      kicker: "Delivery state",
      value: unavailable ? "—" : STATUS_PIPELINE_LABEL[overview.pipeline.state],
      sub: unavailable ? "source offline" : paused ? "auto-refresh paused" : "live-refreshing",
      tone: unavailable
        ? "neutral"
        : overview.pipeline.state === "fresh"
          ? "teal"
          : overview.pipeline.state === "stale"
            ? "crit"
            : "warn",
    },
  ];

  const headerBadge = unavailable ? (
    <Badge tone="crit">Offline</Badge>
  ) : paused ? (
    <Badge tone="neutral">Paused</Badge>
  ) : (
    <Badge tone="teal">Live</Badge>
  );

  return (
    <div className="page status-page">
      <StudioHeader
        eyebrow="PLATFORM · STATUS"
        title="Status"
        badge={headerBadge}
        description={`Live indexing progress, per-collector catch-up state, and ingest-to-query service health. ${paused ? "Auto-refresh paused." : "Live-refreshing."}`}
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Platform status posture" tiles={postureTiles} />
      </div>

      {unavailable ? (
        <Panel
          className="mt"
          action={
            <button
              className="btn-ghost"
              onClick={() => setRefreshNonce((n) => n + 1)}
              type="button"
            >
              Retry
            </button>
          }
        >
          <p className="empty">Status is unavailable from this source.</p>
        </Panel>
      ) : (
        <>
          <StatusHero
            overview={overview}
            paused={paused}
            onTogglePause={handleTogglePause}
            onRefresh={() => setRefreshNonce((n) => n + 1)}
          />
          <CollectorTable
            rows={overview.collectors}
            stateFilter={stateFilter}
            onStateFilter={setStateFilter}
            query={query}
            onQuery={setQuery}
          />
          <PipelineSection overview={overview} />
        </>
      )}
    </div>
  );
}

function CollectorTable({
  rows,
  stateFilter,
  onStateFilter,
  query,
  onQuery,
}: {
  readonly rows: readonly StatusCollectorRow[];
  readonly stateFilter: "all" | StatusCollectorState;
  readonly onStateFilter: (next: "all" | StatusCollectorState) => void;
  readonly query: string;
  readonly onQuery: (next: string) => void;
}): React.JSX.Element {
  const counts = useMemo(() => {
    let stalled = 0;
    let catchingUp = 0;
    let upToDate = 0;
    for (const row of rows) {
      if (row.state === "stalled") stalled += 1;
      else if (row.state === "catching_up") catchingUp += 1;
      else upToDate += 1;
    }
    return { stalled, catchingUp, upToDate };
  }, [rows]);

  const trimmed = query.trim().toLowerCase();
  const visible = useMemo(
    () =>
      rows.filter((row) => {
        if (stateFilter !== "all" && row.state !== stateFilter) return false;
        if (trimmed === "") return true;
        return `${row.displayName} ${row.instanceId} ${row.kind} ${row.schedule}`
          .toLowerCase()
          .includes(trimmed);
      }),
    [rows, stateFilter, trimmed],
  );

  const pills: readonly { readonly id: "all" | StatusCollectorState; readonly label: string }[] = [
    { id: "all", label: `All (${rows.length})` },
    { id: "stalled", label: `Stalled (${counts.stalled})` },
    { id: "catching_up", label: `Catching Up (${counts.catchingUp})` },
    { id: "up_to_date", label: `Up To Date (${counts.upToDate})` },
  ];

  return (
    <Panel
      className="flush mt"
      title="Collectors"
      sub={`${visible.length} of ${rows.length} configured · live state`}
    >
      {rows.length === 0 ? (
        <p className="empty">No collectors reported by this source.</p>
      ) : (
        <>
          <div className="status-toolbar">
            <div
              className="status-filter-pills"
              role="group"
              aria-label="Filter collectors by state"
            >
              {pills.map((pill) => (
                <button
                  key={pill.id}
                  type="button"
                  aria-pressed={stateFilter === pill.id}
                  className={`status-filter-pill${stateFilter === pill.id ? " active" : ""}`}
                  onClick={() => onStateFilter(pill.id)}
                >
                  {pill.label}
                </button>
              ))}
            </div>
            <div className="searchbox compact">
              <input
                aria-label="Filter collectors"
                placeholder="Filter by collector or instance…"
                value={query}
                onChange={(e) => onQuery(e.target.value)}
              />
            </div>
          </div>
          <div
            aria-label="Collectors status table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="tbl wide status-collector-table">
              <thead>
                <tr>
                  <th>Collector &amp; Instance</th>
                  <th>State</th>
                  <th className="num">Work items</th>
                  <th className="num">Volume</th>
                  <th>Last run</th>
                </tr>
              </thead>
              <tbody>
                {visible.map((row) => {
                  const showInstance =
                    row.instanceId !== "" &&
                    row.instanceId.toLowerCase() !== row.displayName.toLowerCase() &&
                    row.instanceId.toLowerCase() !== row.kind.toLowerCase();
                  return (
                    <tr key={`${row.kind}:${row.instanceId}`}>
                      <td>
                        <span className="status-collector">
                          <CollectorGlyph kind={row.kind} />
                          <span>
                            <strong>{row.displayName}</strong>
                            {showInstance ? (
                              <small className="status-instance-id mono">{row.instanceId}</small>
                            ) : null}
                            <small className="status-schedule">{row.schedule}</small>
                          </span>
                        </span>
                      </td>
                      <td>
                        <div className="status-state-cell">
                          <Badge tone={STATE_TONE[row.state]} dot>
                            {STATE_LABEL[row.state]}
                          </Badge>
                          <ProgressBar
                            value={row.progress}
                            color={STATUS_STATE_COLOR[row.state]}
                            label={`${row.displayName} catch-up`}
                          />
                        </div>
                      </td>
                      <td className="num mono">{row.workItems > 0 ? fmt(row.workItems) : "—"}</td>
                      <td className="num mono">{row.volume === null ? "—" : fmt(row.volume)}</td>
                      <td className="mono">{row.lastRunLabel}</td>
                    </tr>
                  );
                })}
                {visible.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="empty">
                      No collectors match the active filter.
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
        </>
      )}
    </Panel>
  );
}

function ProgressBar({
  value,
  color,
  label,
}: {
  readonly value: number;
  readonly color: string;
  readonly label: string;
}): React.JSX.Element {
  const pct = Math.round(Math.max(0, Math.min(1, value)) * 100);
  return (
    <span
      className="status-progress"
      role="progressbar"
      aria-valuenow={pct}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-label={label}
    >
      <span className="status-progress-fill" style={{ width: `${pct}%`, background: color }} />
    </span>
  );
}
