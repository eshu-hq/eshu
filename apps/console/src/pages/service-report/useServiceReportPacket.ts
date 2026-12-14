// pages/service-report/useServiceReportPacket.ts
// Shared packet loader hook for the /service-report packet and gaps tabs.
// Each tab mounts its own instance gated on its active flag, so an inactive
// tab issues zero requests. resetDataOnReload clears rendered rows while a
// refetch is in flight and when it fails, so stale evidence never survives a
// failed reload behind a fresh error.

import type { EshuApiClient } from "../../api/client";
import {
  emptyServiceInvestigation,
  loadServiceInvestigation,
  type ServiceReportResult,
} from "../../api/serviceInvestigation";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface ServicePacketResource {
  readonly error: string | null;
  readonly loading: boolean;
  readonly nonce: number;
  readonly result: ServiceReportResult | null;
}

export function useServiceReportPacket(
  client: EshuApiClient | undefined,
  serviceName: string,
  active: boolean,
  nonce: number,
  serviceId?: string,
): ServicePacketResource {
  const trimmed = serviceName.trim();
  const resource = useAsyncResource<ServiceReportResult>(
    async (signal) => {
      if (client === undefined || trimmed.length === 0) {
        return {
          contextPath: "",
          error: { code: "selection_required", message: "Choose a service to open its report." },
          investigation: emptyServiceInvestigation,
          serviceName: trimmed,
          storyPath: "",
          truth: null,
        };
      }
      return loadServiceInvestigation(client, trimmed, signal, serviceId);
    },
    [client, trimmed, serviceId, nonce],
    {
      enabled: active && client !== undefined && trimmed.length > 0,
      fallbackError: "Service investigation is unavailable.",
      initialLoading: active && client !== undefined && trimmed.length > 0,
      resetDataOnReload: true,
    },
  );
  const result =
    resource.data !== null && resource.data.serviceName === trimmed ? resource.data : null;
  const failed = result !== null && result.error !== null ? result.error : null;
  return {
    error: failed !== null ? `${failed.code}: ${failed.message}` : resource.error,
    loading: resource.loading,
    nonce,
    result,
  };
}
