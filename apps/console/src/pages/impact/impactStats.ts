// pages/impact/impactStats.ts
// Stat tiles for the /impact workbench header.
import type { ImpactReview } from "../../api/impactReviewTypes";
import type { GraphModel } from "../../console/types";
import { fmt } from "../../console/types";

export interface ImpactStat {
  readonly color: string;
  readonly label: string;
  readonly sub: string;
  readonly value: string | number;
}

/** Tiles for the loaded review; `graph` is the active graph mode's model. */
export function impactStats(review: ImpactReview | null, graph: GraphModel): readonly ImpactStat[] {
  if (review === null) {
    return [
      { color: "var(--teal)", label: "Graph nodes", sub: "awaiting review", value: "—" },
      { color: "var(--blue)", label: "Change surface", sub: "awaiting review", value: "—" },
      { color: "var(--ember)", label: "Blast radius", sub: "awaiting review", value: "—" },
      { color: "var(--violet)", label: "Deployment chain", sub: "awaiting review", value: "—" },
    ];
  }
  const change = review.changeSurface.status === "ready" ? review.changeSurface.data : null;
  const blast = review.blast.status === "ready" ? review.blast.data : null;
  const trace = review.deploymentTrace.status === "ready" ? review.deploymentTrace.data : null;
  return [
    {
      color: "var(--teal)",
      label: "Graph nodes",
      sub: `${graph.edges.length} edges`,
      value: fmt(graph.nodes.length),
    },
    {
      color: "var(--blue)",
      label: "Change surface",
      sub: change?.truncated ? "truncated" : "bounded",
      value: change?.impact.totalCount ?? "—",
    },
    {
      color: "var(--ember)",
      label: "Blast radius",
      sub: review.blast.status,
      value: blast?.affectedCount ?? "—",
    },
    {
      color: "var(--violet)",
      label: "Deployment chain",
      sub: review.deploymentTrace.status,
      value:
        trace === null
          ? "—"
          : trace.deploymentSources.length +
            trace.cloudResources.length +
            trace.k8sResources.length,
    },
  ];
}
