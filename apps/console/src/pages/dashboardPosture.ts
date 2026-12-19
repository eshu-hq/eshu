// pages/dashboardPosture.ts
// Bento posture tiles and runtime-provenance state for DashboardPage.
import type { StudioBentoTile } from "../components/studio/StudioBentoStrip";
import { fmt } from "../console/types";
import type { ConsoleModel } from "../console/types";

export type DashboardRuntimeBadgeKind = "demo" | "loading" | "unavailable" | "empty" | "live";

export function dashboardRuntimeBadgeKind(model: ConsoleModel): DashboardRuntimeBadgeKind {
  if (model.source === "demo") return "demo";
  const prov = model.provenance.runtime;
  if (prov === "loading" || prov === "unavailable" || prov === "empty") return prov;
  return "live";
}

export function dashboardPostureTiles(
  model: ConsoleModel,
  graphNodeCount: number | null,
  relationshipCount: number | null,
  observedVerbCount: number,
): readonly StudioBentoTile[] {
  const r = model.runtime;
  const runtimeKind = dashboardRuntimeBadgeKind(model);
  const runtimePending = runtimeKind === "loading" || runtimeKind === "unavailable";
  return [
    {
      id: "dash-nodes",
      kicker: "Graph nodes",
      value: graphNodeCount === null ? "—" : fmt(graphNodeCount),
      spark: model.series.graphNodes.length ? model.series.graphNodes : undefined,
      tone: graphNodeCount === null ? "neutral" : "teal",
      sub: graphNodeCount === null ? "node count metric unavailable" : "graph backend node metric",
    },
    {
      id: "dash-rels",
      kicker: "Relationships",
      value: relationshipCount === null ? "—" : fmt(relationshipCount),
      spark: model.series.graphEdges.length ? model.series.graphEdges : undefined,
      tone: relationshipCount === null ? "neutral" : "ember",
      sub:
        relationshipCount === null
          ? "relationship count metric unavailable"
          : `${observedVerbCount} typed verbs observed`,
    },
    {
      id: "dash-repos",
      kicker: "Indexed repos",
      value: runtimePending ? "—" : fmt(r.repositories),
      tone: runtimePending ? "neutral" : "violet",
      sub:
        runtimeKind === "loading"
          ? "loading runtime summary"
          : runtimeKind === "unavailable"
            ? "runtime summary unavailable"
            : `${fmt(r.workloads)} services · ${fmt(r.instances)} workloads`,
    },
    {
      id: "dash-queue",
      kicker: "Queue outstanding",
      value: runtimePending ? "—" : fmt(r.queueOutstanding),
      spark:
        !runtimePending && model.series.queueDepth.length ? model.series.queueDepth : undefined,
      tone: runtimePending ? "neutral" : r.deadLetters > 0 ? "crit" : "violet",
      sub:
        runtimeKind === "loading"
          ? "loading queue summary"
          : runtimeKind === "unavailable"
            ? "queue summary unavailable"
            : `${fmt(r.inFlight)} in-flight · ${fmt(r.deadLetters)} dead-letter`,
    },
  ];
}
