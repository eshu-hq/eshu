// pages/impact/useImpactGraphWorkbench.ts
// Graph-mode and selection state for the /impact workbench (#12722). All of it
// is derived from the loaded review: a mode choice or node pick is tagged with
// the review it was made for, so a new review resets both without an effect.
import { useMemo, useState } from "react";

import { availableImpactGraphs, type ImpactGraphOption } from "../../api/impactGraph";
import type {
  ImpactGraphMode,
  ImpactGraphPresentation,
  ImpactReview,
} from "../../api/impactReviewTypes";
import type { GraphModel, GraphNode } from "../../console/types";

export interface ImpactGraphWorkbench {
  readonly activeMode: ImpactGraphMode;
  readonly canInspectEntity: (entityId: string) => boolean;
  readonly graph: GraphModel;
  readonly inspectEntity: (entityId: string) => void;
  readonly options: readonly ImpactGraphOption[];
  readonly presentation: ImpactGraphPresentation | null;
  readonly selectMode: (mode: ImpactGraphMode) => void;
  readonly selectNode: (node: GraphNode | undefined) => void;
  readonly selectNodeById: (entityId: string) => void;
  readonly selectedNode: GraphNode | undefined;
}

const emptyGraph: GraphModel = { edges: [], nodes: [] };

export function useImpactGraphWorkbench(
  review: ImpactReview | null,
  pickedNode: GraphNode | undefined,
  pickNode: (node: GraphNode | undefined) => void,
): ImpactGraphWorkbench {
  const options = useMemo(
    () =>
      review === null
        ? []
        : availableImpactGraphs(
            review.input.target,
            review.input.targetKind,
            review.blast,
            review.changeSurface,
            review.deploymentTrace,
            { graph: review.graph, presentation: review.graphPresentation },
          ),
    [review],
  );
  const [choice, setChoice] = useState<{
    readonly mode: ImpactGraphMode;
    readonly review: ImpactReview;
  } | null>(null);

  const chosenMode =
    review !== null && choice !== null && choice.review === review
      ? choice.mode
      : review?.graphPresentation.mode;
  const active =
    options.find((option) => option.mode === chosenMode) ??
    options.find((option) => option.mode === review?.graphPresentation.mode);
  const graph = active?.graph ?? review?.graph ?? emptyGraph;
  const presentation = active?.presentation ?? review?.graphPresentation ?? null;
  const activeMode = presentation?.mode ?? "empty";
  const selectedNode =
    (pickedNode === undefined
      ? undefined
      : graph.nodes.find((node) => node.id === pickedNode.id)) ??
    graph.nodes.find((node) => node.hero) ??
    graph.nodes[0];

  const graphsContaining = (entityId: string): readonly GraphModel[] => [
    ...(graph.nodes.some((node) => node.id === entityId) ? [graph] : []),
    ...options
      .filter((option) => option.graph.nodes.some((node) => node.id === entityId))
      .map((option) => option.graph),
  ];

  const selectMode = (mode: ImpactGraphMode): void => {
    if (review !== null) setChoice({ mode, review });
  };
  const selectNodeById = (entityId: string): void => {
    const node = graph.nodes.find((candidate) => candidate.id === entityId);
    if (node !== undefined) pickNode(node);
  };
  const inspectEntity = (entityId: string): void => {
    const inActive = graph.nodes.find((candidate) => candidate.id === entityId);
    if (inActive !== undefined) {
      pickNode(inActive);
      revealGraph();
      return;
    }
    const option = options.find((candidate) =>
      candidate.graph.nodes.some((node) => node.id === entityId),
    );
    const node = option?.graph.nodes.find((candidate) => candidate.id === entityId);
    if (option === undefined || node === undefined) return;
    selectMode(option.mode);
    pickNode(node);
    revealGraph();
  };

  return {
    activeMode,
    canInspectEntity: (entityId) => graphsContaining(entityId).length > 0,
    graph,
    inspectEntity,
    options,
    presentation,
    selectMode,
    selectNode: pickNode,
    selectNodeById,
    selectedNode,
  };
}

/** Brings the graph panel into view after an evidence-row pivot. */
function revealGraph(): void {
  const panel = document.getElementById("impact-graph-panel");
  if (panel !== null && typeof panel.scrollIntoView === "function") {
    panel.scrollIntoView({ behavior: "smooth", block: "nearest" });
  }
}
