// pages/impact/impactStats.ts
// Bento posture tiles for the /impact workbench header.
import type { ImpactReview } from "../../api/impactReviewTypes";
import type { StudioBentoTile } from "../../components/studio";
import type { GraphModel } from "../../console/types";
import { fmt } from "../../console/types";

/** Tiles for the loaded review; `graph` is the active graph mode's model. */
export function impactStats(
  review: ImpactReview | null,
  graph: GraphModel,
): readonly StudioBentoTile[] {
  if (review === null) {
    return [
      {
        id: "graph-nodes",
        kicker: "Graph nodes",
        sub: "awaiting review",
        tone: "teal",
        value: "—",
      },
      {
        id: "change-surface",
        kicker: "Change surface",
        sub: "awaiting review",
        tone: "teal",
        value: "—",
      },
      {
        id: "blast-radius",
        kicker: "Blast radius",
        sub: "awaiting review",
        tone: "ember",
        value: "—",
      },
      {
        id: "deployment-chain",
        kicker: "Deployment chain",
        sub: "awaiting review",
        tone: "violet",
        value: "—",
      },
    ];
  }
  const change = review.changeSurface.status === "ready" ? review.changeSurface.data : null;
  const blast = review.blast.status === "ready" ? review.blast.data : null;
  const trace = review.deploymentTrace.status === "ready" ? review.deploymentTrace.data : null;
  return [
    {
      id: "graph-nodes",
      kicker: "Graph nodes",
      sub: `${graph.edges.length} edges`,
      tone: "teal",
      value: fmt(graph.nodes.length),
    },
    {
      id: "change-surface",
      kicker: "Change surface",
      sub: change?.truncated ? "truncated" : "bounded",
      tone: "teal",
      value: change?.impact.totalCount ?? "—",
    },
    {
      id: "blast-radius",
      kicker: "Blast radius",
      sub: review.blast.status,
      tone: "ember",
      value: blast?.affectedCount ?? "—",
    },
    {
      id: "deployment-chain",
      kicker: "Deployment chain",
      sub: review.deploymentTrace.status,
      tone: "violet",
      value:
        trace === null
          ? "—"
          : trace.deploymentSources.length +
            trace.cloudResources.length +
            trace.k8sResources.length,
    },
  ];
}
