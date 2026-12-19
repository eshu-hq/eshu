// pages/StatusOverviewPanels.tsx
// Hero indexing ring and pipeline stage summary panels for StatusPage.
import React from "react";

import type {
  StatusCollectorState,
  StatusOverview,
  StatusPipelineState,
} from "../api/statusOverview";
import { Badge, Panel } from "../components/atoms";
import { fmt } from "../console/types";

export const STATUS_STATE_COLOR: Record<StatusCollectorState, string> = {
  stalled: "var(--crit)",
  catching_up: "var(--med)",
  up_to_date: "var(--teal)",
};

export const STATUS_PIPELINE_TONE: Record<
  StatusPipelineState,
  "crit" | "warn" | "teal" | "neutral"
> = {
  fresh: "teal",
  building: "warn",
  stale: "crit",
  unknown: "neutral",
};

export const STATUS_PIPELINE_LABEL: Record<StatusPipelineState, string> = {
  fresh: "Up to date",
  building: "Catching up",
  stale: "Stalled",
  unknown: "Unknown",
};

export function StatusHero({
  overview,
  paused,
  onTogglePause,
  onRefresh,
}: {
  readonly overview: StatusOverview;
  readonly paused: boolean;
  readonly onTogglePause: () => void;
  readonly onRefresh: () => void;
}): React.JSX.Element {
  const pct = overview.indexingPercent;
  const tone: StatusCollectorState =
    pct >= 99 ? "up_to_date" : pct >= 60 ? "catching_up" : "stalled";
  return (
    <section className="status-hero mt" aria-label="Overall indexing">
      <div className="status-hero-main">
        <div
          className="status-hero-ring"
          role="progressbar"
          aria-valuenow={pct}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-label="Overall indexing percent"
          style={{ "--pct": `${pct}`, "--ring": STATUS_STATE_COLOR[tone] } as React.CSSProperties}
        >
          <strong>{pct}%</strong>
          <span>indexed</span>
        </div>
        <div className="status-hero-meta">
          <p className="status-hero-headline">
            {heroHeadline(pct)} · {pct}% indexed
          </p>
          <div className="status-hero-stats">
            <span>
              <strong>{fmt(overview.repositories)}</strong> repositories
            </span>
            <span>
              <strong>{fmt(overview.queue.outstanding + overview.queue.inFlight)}</strong> work
              items in flight
            </span>
            <span>
              <strong>{fmt(overview.queue.deadLetter)}</strong> dead-lettered
            </span>
            <span>
              status <span className="mono">{overview.indexStatusLabel}</span>
            </span>
          </div>
        </div>
        <div className="status-hero-actions">
          <button
            className={`btn-ghost${paused ? " active" : ""}`}
            aria-pressed={paused}
            onClick={onTogglePause}
            type="button"
          >
            {paused ? "Resume polling" : "Pause polling"}
          </button>
          <button className="btn-ghost" onClick={onRefresh} type="button">
            Refresh now
          </button>
        </div>
      </div>
    </section>
  );
}

function heroHeadline(pct: number): string {
  if (pct >= 99) return "Up to date";
  if (pct >= 60) return "Catching up";
  return "Indexing";
}

export function PipelineSection({
  overview,
}: {
  readonly overview: StatusOverview;
}): React.JSX.Element {
  const p = overview.pipeline;
  const stages: readonly { readonly label: string; readonly value: string }[] = [
    { label: "ingest", value: `${fmt(overview.queue.outstanding)} queued` },
    { label: "reduce", value: `${fmt(p.pendingGenerations)} pending gen` },
    { label: "project", value: `${fmt(p.pendingProjection)} pending` },
    { label: "query", value: `${fmt(p.activeGenerations)} active gen` },
  ];
  return (
    <Panel
      className="flush mt"
      title="Pipeline & services"
      sub="ingest → reduce → project → query"
      action={
        <Badge tone={STATUS_PIPELINE_TONE[p.state]} dot>
          {STATUS_PIPELINE_LABEL[p.state]}
        </Badge>
      }
    >
      <div className="status-pipeline">
        {stages.map((stage, idx) => (
          <React.Fragment key={stage.label}>
            <div className="status-stage">
              <span className="status-stage-label">{stage.label}</span>
              <span className="status-stage-value mono">{stage.value}</span>
            </div>
            {idx < stages.length - 1 ? (
              <span className="status-stage-arrow" aria-hidden>
                →
              </span>
            ) : null}
          </React.Fragment>
        ))}
      </div>
      {p.deadLetters > 0 ? (
        <p className="status-pipeline-warn">
          <Badge tone="crit" dot>
            {fmt(p.deadLetters)} dead-lettered
          </Badge>{" "}
          projection work needs attention.
        </p>
      ) : null}
    </Panel>
  );
}
