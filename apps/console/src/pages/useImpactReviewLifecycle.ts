import { useState } from "react";

import type { EshuApiClient } from "../api/client";
import { loadImpactReview } from "../api/impactReview";
import type { ImpactReview, ImpactReviewInput } from "../api/impactReviewTypes";
import type { GraphNode } from "../console/types";
import { useAsyncResource } from "../hooks/useAsyncResource";

export interface ImpactReviewLifecycle {
  readonly busy: boolean;
  readonly error: string;
  readonly review: ImpactReview | null;
  readonly selectNode: (node: GraphNode | undefined) => void;
  /** The user's pick for the current review, else the review's hero node. */
  readonly selectedNode: GraphNode | undefined;
}

interface KeyedReview {
  readonly error: string;
  readonly key: string;
  readonly review: ImpactReview | null;
}

/**
 * Loads the impact review for the URL-owned input. Only the newest input can
 * update the page: useAsyncResource drops responses from superseded requests,
 * and each result carries the key it was loaded for, so the frame between an
 * input change and the next request never shows the previous review or error.
 * A null input (no target) clears everything and invalidates any pending load.
 */
export function useImpactReviewLifecycle(
  client: EshuApiClient | undefined,
  input: ImpactReviewInput | null,
  reload = 0,
): ImpactReviewLifecycle {
  const key = input === null ? "" : reviewKey(input, reload);
  const enabled = client !== undefined && input !== null && input.target.trim().length > 0;
  const resource = useAsyncResource<KeyedReview>(
    async () => {
      if (client === undefined || input === null) return { error: "", key, review: null };
      try {
        return { error: "", key, review: await loadImpactReview(client, input) };
      } catch (loadError: unknown) {
        const message =
          loadError instanceof Error ? loadError.message : "failed to load impact review";
        return { error: message, key, review: null };
      }
    },
    [client, key],
    { enabled, fallbackError: "failed to load impact review", initialLoading: enabled },
  );
  const [pick, setPick] = useState<{
    readonly node: GraphNode | undefined;
    readonly review: ImpactReview;
  } | null>(null);

  const current = enabled && resource.data?.key === key ? resource.data : null;
  const review = current?.review ?? null;
  const busy = enabled && current === null;
  const error = current?.error ?? "";
  const selectedNode =
    review === null
      ? undefined
      : pick !== null && pick.review === review
        ? pick.node
        : (review.graph.nodes.find((node) => node.hero) ?? review.graph.nodes[0]);

  return {
    busy,
    error,
    review,
    selectNode: (node) => {
      if (review !== null) setPick({ node, review });
    },
    selectedNode,
  };
}

function reviewKey(input: ImpactReviewInput, reload: number): string {
  return JSON.stringify([
    input.targetKind,
    input.target.trim(),
    input.repoId?.trim() ?? "",
    input.environment?.trim() ?? "",
    input.maxDepth ?? null,
    input.limit ?? null,
    reload,
  ]);
}
