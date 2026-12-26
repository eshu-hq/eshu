import type React from "react";
import { useState } from "react";

import type { EshuApiClient } from "../api/client";
import {
  loadFreshnessCausality,
  type FreshnessCausalityPage as FreshnessModel,
  type FreshnessOverallState,
} from "../api/freshnessCausality";
import { Badge, FreshDot, Panel } from "../components/atoms";
import { StudioBentoStrip, type StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { StudioHeader } from "../components/studio/StudioHeader";
import { fmt, uiFresh } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";
import "./liveInventory.css";

// stateToFresh maps the overall causality state to the console freshness dot.
function stateToFresh(state: FreshnessOverallState | "unknown"): "fresh" | "lagging" | "stale" {
  if (state === "building") return uiFresh("building");
  if (state === "stale" || state === "unknown") return uiFresh("stale");
  return uiFresh("fresh");
}

const initialModel: FreshnessModel = {
  state: "unknown",
  scoped: false,
  causes: [],
  generations: { active: 0, pending: 0, completed: 0, superseded: 0, failed: 0 },
  pending: { outstanding: 0, dead_letter: 0, domains: 0 },
  transitions: [],
  truth: null,
  provenance: "unavailable",
};

export function FreshnessCausalityPage({
  client,
}: {
  readonly client?: EshuApiClient;
}): React.JSX.Element {
  const [refreshNonce, setRefreshNonce] = useState(0);
  const resource = useAsyncResource<FreshnessModel>(
    () => loadFreshnessCausality(client!),
    [client, refreshNonce],
    {
      enabled: Boolean(client),
      fallbackError: "Freshness causality unavailable from this source.",
    },
  );
  const model: FreshnessModel | null = !client
    ? initialModel
    : resource.error
      ? initialModel
      : resource.data;

  const unavailable = model !== null && model.provenance === "unavailable";
  const hasValues = model !== null && !unavailable;
  const observedCauses = (model?.causes ?? []).filter((c) => c.observed);

  const sub =
    model === null
      ? "loading…"
      : unavailable
        ? "unavailable"
        : `state: ${model.state}${model.scoped ? " · tenant-scoped view" : ""}`;

  const headerBadge =
    model === null ? (
      <Badge tone="neutral">Loading</Badge>
    ) : unavailable ? (
      <Badge tone="crit">Offline</Badge>
    ) : model.state === "fresh" ? (
      <Badge tone="teal">Fresh</Badge>
    ) : model.state === "building" ? (
      <Badge tone="warn">Building</Badge>
    ) : (
      <Badge tone="crit">Stale</Badge>
    );

  const postureTiles: readonly StudioBentoTile[] = [
    {
      id: "fresh-active",
      kicker: "Active generations",
      value: hasValues ? fmt(model.generations.active) : "—",
      sub: hasValues ? "current truth" : unavailable ? "source offline" : "loading",
      tone: hasValues ? "teal" : "neutral",
    },
    {
      id: "fresh-pending",
      kicker: "Pending generations",
      value: hasValues ? fmt(model.generations.pending) : "—",
      sub: hasValues ? "catch-up in flight" : unavailable ? "source offline" : "loading",
      tone: hasValues && model.generations.pending > 0 ? "warn" : "neutral",
    },
    {
      id: "fresh-retired",
      kicker: "Retired (superseded)",
      value: hasValues ? fmt(model.generations.superseded) : "—",
      sub: hasValues ? "evidence retracting" : unavailable ? "source offline" : "loading",
      tone: hasValues && model.generations.superseded > 0 ? "violet" : "neutral",
    },
    {
      id: "fresh-projection",
      kicker: "Pending projection",
      value: hasValues ? fmt(model.pending.outstanding) : "—",
      sub: hasValues
        ? `${fmt(model.pending.dead_letter)} dead-lettered`
        : unavailable
          ? "source offline"
          : "loading",
      tone: hasValues ? (model.pending.dead_letter > 0 ? "crit" : "ember") : "neutral",
    },
  ];

  return (
    <div className="page">
      <StudioHeader
        eyebrow="PLATFORM · FRESHNESS"
        title="Freshness Causality"
        badge={headerBadge}
        description="Why answers are stale and what graph evidence is retracting: closed freshness causes, generation lifecycle including retired generations, and pending projection work."
      />

      <div className="mt">
        <StudioBentoStrip ariaLabel="Freshness causality posture" tiles={postureTiles} />
      </div>

      <Panel
        className="flush mt"
        title="Freshness causes"
        sub={sub}
        action={
          <div className="panel-action-stack">
            {model && !unavailable ? <FreshDot state={stateToFresh(model.state)} /> : null}
            {model && !unavailable && model.scoped ? (
              <Badge tone="violet">scoped view</Badge>
            ) : null}
            {client ? (
              <button
                className="btn-ghost"
                disabled={resource.loading}
                onClick={() => setRefreshNonce((n) => n + 1)}
                type="button"
              >
                Refresh
              </button>
            ) : null}
          </div>
        }
      >
        {model === null ? (
          <div className="conn-state compact">
            <div className="conn-spinner" aria-hidden />
            <p>Loading freshness causality…</p>
          </div>
        ) : unavailable ? (
          <p className="empty">Freshness causality unavailable from this source.</p>
        ) : (
          <>
            <p className="muted" style={{ margin: 0, padding: "12px 18px 8px" }}>
              {observedCauses.length === 0
                ? "No freshness causes are currently observed in the runtime."
                : `${observedCauses.length} cause${observedCauses.length === 1 ? "" : "s"} currently observed.`}
            </p>
            <div
              aria-label="Freshness causes table"
              className="table-scroll"
              role="region"
              tabIndex={0}
            >
              <table className="tbl wide">
                <thead>
                  <tr>
                    <th>Cause</th>
                    <th>State</th>
                    <th>Observability</th>
                    <th>Next check</th>
                  </tr>
                </thead>
                <tbody>
                  {model.causes.map((c) => (
                    <tr key={c.cause}>
                      <td className="mono">{c.cause}</td>
                      <td>
                        {c.observed ? (
                          <Badge tone="ember" dot>
                            observed
                          </Badge>
                        ) : (
                          <Badge tone="neutral">clear</Badge>
                        )}
                      </td>
                      <td>
                        <Badge tone={c.observability === "runtime" ? "teal" : "neutral"}>
                          {c.observability}
                        </Badge>
                      </td>
                      <td>{c.nextCheckReason || c.detail}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        )}
      </Panel>

      <Panel
        className="flush mt"
        title="Recent generation transitions"
        sub="retractions and activations"
      >
        {model === null || unavailable ? (
          <p className="empty">No transition evidence available.</p>
        ) : model.transitions.length === 0 ? (
          <p className="empty">No recent generation transitions.</p>
        ) : (
          <div
            aria-label="Recent generation transitions table"
            className="table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="tbl wide">
              <thead>
                <tr>
                  <th>Status</th>
                  <th>Trigger</th>
                  <th>Freshness hint</th>
                  {model.scoped ? null : <th>Scope</th>}
                  {model.scoped ? null : <th>Generation</th>}
                </tr>
              </thead>
              <tbody>
                {model.transitions.map((t, idx) => (
                  <tr key={`${t.status}-${t.scopeId ?? ""}-${t.generationId ?? ""}-${idx}`}>
                    <td>
                      <Badge tone={t.status === "superseded" ? "violet" : "teal"}>{t.status}</Badge>
                    </td>
                    <td>{t.triggerKind || "—"}</td>
                    <td>{t.freshnessHint || "—"}</td>
                    {model.scoped ? null : <td className="mono">{t.scopeId ?? "—"}</td>}
                    {model.scoped ? null : <td className="mono">{t.generationId ?? "—"}</td>}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </div>
  );
}
