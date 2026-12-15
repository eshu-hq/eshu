// pages/operations/OperationsLiveBoard.tsx
// Live sections of the Operations page (issue #5137): health banner, stage
// tiles, domain backlogs, collector heartbeat table, and the "now processing"
// live_activity table. Owns its own live-poll via usePolledResource against
// the bounded GET /api/v0/status/operations read.
//
// Extracted into its own module — and lazy-loaded from OperationsPage.tsx —
// so this section's code (plus its two CSS files) ships in a separate chunk
// instead of growing the console's eagerly-loaded main bundle past its
// budget (scripts/console-bundle-budget.mjs).

import { useState } from "react";

import { CollectorHeartbeatTable, DomainBacklogTable, LiveActivityTable } from "./OperationsTables";
import type { EshuApiClient } from "../../api/client";
import {
  loadOperationsBoard,
  type OperationsBoard,
  type OperationsCollectorRow,
  type OperationsHealthState,
  type OperationsStageSummary,
} from "../../api/operationsBoard";
import { Badge, Panel, StatTile } from "../../components/atoms";
import { fmt } from "../../console/types";
import { usePolledResource } from "../../hooks/usePolledResource";
import "../liveInventory.css";
import "./operationsLiveBoard.css";

// defaultPollMs matches StatusPage.tsx's live-refresh cadence (issue #3441).
const defaultPollMs = 12000;

const HEALTH_TONE: Record<OperationsHealthState, "crit" | "warn" | "teal" | "neutral"> = {
  healthy: "teal",
  progressing: "neutral",
  degraded: "warn",
  stalled: "crit",
  unknown: "neutral",
};

const HEALTH_LABEL: Record<OperationsHealthState, string> = {
  healthy: "Healthy",
  progressing: "Progressing",
  degraded: "Degraded",
  stalled: "Stalled",
  unknown: "Unknown",
};

export function OperationsLiveBoard({
  client,
  pollMs = defaultPollMs,
}: {
  readonly client?: EshuApiClient;
  readonly pollMs?: number;
}): React.JSX.Element {
  const [paused, setPaused] = useState(false);
  const [refreshNonce, setRefreshNonce] = useState(0);
  const intervalMs = pollMs > 0 ? pollMs : defaultPollMs;

  const polled = usePolledResource<OperationsBoard>(
    () => loadOperationsBoard(client!),
    [client, refreshNonce],
    {
      enabled: Boolean(client),
      intervalMs,
      shouldPoll: () => !paused,
      fallbackError: "Live operations board is unavailable from this source.",
    },
  );
  const board = client ? polled.data : null;

  function handleTogglePause(): void {
    const nextPaused = !paused;
    setPaused(nextPaused);
    if (!nextPaused) setRefreshNonce((n) => n + 1);
  }

  if (board === null) {
    return (
      <Panel className="mt" title="Live operations board" sub="GET /api/v0/status/operations">
        <p className="empty">Loading live operations board…</p>
      </Panel>
    );
  }

  const showHealthBanner =
    board.provenance === "unavailable" ||
    board.health.state === "degraded" ||
    board.health.state === "stalled";

  return (
    <>
      {board.provenance === "unavailable" ? (
        <Panel
          className="mt"
          title="Live operations board"
          sub="GET /api/v0/status/operations"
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
          <p className="empty">Live operations board is unavailable from this source.</p>
        </Panel>
      ) : (
        <>
          {showHealthBanner ? (
            <HealthBanner state={board.health.state} reasons={board.health.reasons} />
          ) : null}
          <div className="grid ops-stage-tiles mt">
            <StatTile
              label="Actively collecting"
              value={collectingCount(board.collectors)}
              color="var(--teal)"
              sub={`${board.collectors.length} collectors`}
            />
            <StatTile
              label="Reducing"
              value={stageValue(board.stageSummaries, "reduc")}
              color="var(--violet)"
              sub="running + claimed"
            />
            <StatTile
              label="Projecting"
              value={stageValue(board.stageSummaries, "project")}
              color="var(--ember)"
              sub="running + claimed"
            />
            <StatTile
              label="Queue outstanding"
              value={fmt(board.queue.outstanding)}
              color="var(--blue)"
              sub={`${fmt(board.queue.inFlight)} in-flight`}
            />
            <StatTile
              label="Dead letters"
              value={fmt(board.queue.deadLetter)}
              color="var(--crit)"
              sub="needs replay"
            />
          </div>
          <DomainBacklogTable rows={board.domainBacklogs} />
          <CollectorHeartbeatTable rows={board.collectors} />
          <LiveActivityTable board={board} />
          <div className="ops-board-footer t-mut">
            <span>
              Last updated <span className="mono">{board.asOf ?? "—"}</span>
              {board.scoped ? <> · scoped view (worker/repo identity redacted)</> : null}
              {paused ? <> · auto-refresh paused</> : null}
            </span>
            <div className="ops-board-controls">
              <button
                className={`btn-ghost${paused ? " active" : ""}`}
                aria-pressed={paused}
                onClick={handleTogglePause}
                type="button"
              >
                {paused ? "Resume polling" : "Pause polling"}
              </button>
              <button
                className="btn-ghost"
                onClick={() => setRefreshNonce((n) => n + 1)}
                type="button"
              >
                Refresh now
              </button>
            </div>
          </div>
        </>
      )}
    </>
  );
}

function HealthBanner({
  state,
  reasons,
}: {
  readonly state: OperationsHealthState;
  readonly reasons: readonly string[];
}): React.JSX.Element {
  return (
    <Panel
      className="mt"
      title="Pipeline health"
      action={
        <Badge tone={HEALTH_TONE[state]} dot>
          {HEALTH_LABEL[state]}
        </Badge>
      }
    >
      {reasons.length > 0 ? (
        <ul className="ops-health-reasons">
          {reasons.map((reason) => (
            <li key={reason} className="mono">
              {reason}
            </li>
          ))}
        </ul>
      ) : (
        <p className="empty">No reasons reported.</p>
      )}
    </Panel>
  );
}

function collectingCount(rows: readonly OperationsCollectorRow[]): string {
  const active = rows.filter((row) => row.freshness === "fresh").length;
  return `${active}/${rows.length}`;
}

function stageValue(stages: readonly OperationsStageSummary[], stageNameIncludes: string): string {
  const match = stages.find((s) => s.stage.toLowerCase().includes(stageNameIncludes));
  if (!match) return "—";
  return fmt(match.running + match.claimed);
}
