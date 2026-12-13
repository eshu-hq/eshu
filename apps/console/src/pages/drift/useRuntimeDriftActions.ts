// pages/drift/useRuntimeDriftActions.ts
// The two on-demand reads of the runtime tab: the exact-resource management
// explanation (POST /api/v0/iac/management-status/explain) and the drift
// evidence packet (GET /api/v0/investigations/drift/packet). Each click sets
// a request (with a nonce, so repeating a click retries) that
// useAsyncResource turns into one abortable read. Like the surfaces hook,
// the consumer is keyed by scope, so a scope change or Reset unmounts it and
// aborts any read still in flight; a superseding click aborts the previous
// read of the same kind.
import { useState } from "react";

import type { EshuApiClient } from "../../api/client";
import { loadIaCManagementExplanation } from "../../api/cloudDrift";
import type { IaCManagementExplanation, UnmanagedCloudResourceFinding } from "../../api/cloudDrift";
import { loadCloudRuntimeDriftPacket } from "../../api/investigationPacket";
import type { InvestigationPacketResult } from "../../api/investigationPacket";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { cleanFilter, hasBoundedScope, type DriftFilters } from "../CloudDriftQuery";

export const RUNTIME_PACKET_MAX_SOURCE_FACTS = 50;

export interface RuntimeDriftActions {
  readonly explainError: string;
  readonly explainPendingArn: string;
  readonly explanation: IaCManagementExplanation | null;
  readonly explain: (finding: UnmanagedCloudResourceFinding) => void;
  readonly packet: InvestigationPacketResult | null;
  readonly packetBusy: boolean;
  readonly packetError: string;
  readonly loadPacket: () => void;
}

interface ExplainRequest {
  readonly finding: UnmanagedCloudResourceFinding;
  readonly nonce: number;
}

function requireClient(client: EshuApiClient | undefined): EshuApiClient {
  if (client === undefined) throw new Error("drift API client is not configured");
  return client;
}

export function useRuntimeDriftActions(
  client: EshuApiClient | undefined,
  applied: DriftFilters,
): RuntimeDriftActions {
  const [explainRequest, setExplainRequest] = useState<ExplainRequest | null>(null);
  const [packetNonce, setPacketNonce] = useState(0);
  const hasScope = hasBoundedScope(applied);

  const explanation = useAsyncResource(
    (signal) => {
      const finding = explainRequest?.finding;
      if (finding === undefined) return Promise.reject(new Error("no resource selected"));
      return loadIaCManagementExplanation(
        requireClient(client),
        {
          accountId: finding.accountId || applied.accountId,
          arn: finding.arn,
          region: finding.region || applied.region,
          scopeId: applied.scopeId,
        },
        { signal },
      );
    },
    [explainRequest],
    {
      enabled: Boolean(client) && explainRequest !== null,
      fallbackError: "failed to explain management status",
    },
  );
  const packet = useAsyncResource(
    (signal) =>
      loadCloudRuntimeDriftPacket(
        requireClient(client),
        {
          accountId: cleanFilter(applied.accountId),
          maxSourceFacts: RUNTIME_PACKET_MAX_SOURCE_FACTS,
          projectId: cleanFilter(applied.projectId),
          provider: cleanFilter(applied.provider),
          scopeId: cleanFilter(applied.scopeId),
          subscriptionId: cleanFilter(applied.subscriptionId),
        },
        { signal },
      ),
    [packetNonce],
    {
      enabled: Boolean(client) && hasScope && packetNonce > 0,
      fallbackError: "failed to load drift evidence packet",
      resetDataOnReload: true,
    },
  );

  return {
    explain: (finding) => {
      if (!client || finding.arn === "") return;
      setExplainRequest((current) => ({ finding, nonce: (current?.nonce ?? 0) + 1 }));
    },
    explainError: explanation.error ?? "",
    explainPendingArn: explanation.loading ? (explainRequest?.finding.arn ?? "") : "",
    explanation: explanation.data,
    loadPacket: () => {
      if (!client || !hasScope) return;
      setPacketNonce((current) => current + 1);
    },
    packet: packet.data,
    packetBusy: packet.loading,
    packetError: packet.error ?? "",
  };
}
