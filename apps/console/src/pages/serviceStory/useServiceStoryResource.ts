// pages/serviceStory/useServiceStoryResource.ts
// Shared story + derive loader for the Graph and Lanes tabs (#12802). Each tab
// owns its own resource, so an inactive tab never issues a request.

import type { EshuApiClient } from "../../api/client";
import { loadServiceEvidenceGraph } from "../../api/serviceEvidenceGraph";
import type { ServiceEvidenceGraphResult } from "../../api/serviceEvidenceGraph";
import { useAsyncResource, type AsyncResourceState } from "../../hooks/useAsyncResource";

export function useServiceStoryResource(
  client: EshuApiClient | undefined,
  serviceName: string,
  reloadNonce: number,
): AsyncResourceState<ServiceEvidenceGraphResult> {
  return useAsyncResource(
    (signal) =>
      client === undefined
        ? Promise.reject(new Error("Eshu API client unavailable"))
        : loadServiceEvidenceGraph(client, serviceName, { signal }),
    [client, serviceName, reloadNonce],
    {
      enabled: client !== undefined && serviceName.length > 0,
      fallbackError: "Failed to load the service story.",
      initialLoading: client !== undefined && serviceName.length > 0,
      resetDataOnReload: true,
    },
  );
}
