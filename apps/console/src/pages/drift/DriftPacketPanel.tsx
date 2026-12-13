// pages/drift/DriftPacketPanel.tsx
// Drift evidence packet view of the /cloud-drift workbench (#12733),
// lazy-loaded. It starts from the runtime tab's applied scope (scope_id,
// account/project/subscription alias, provider) and adds max_source_facts,
// bounded 1..200 (default 50) on the console side; the Go route itself only
// treats a positive value as a lower cap on the source_facts layer. Loading
// goes through useAsyncResource, so a superseding request or leaving the tab
// aborts the read in flight.
import { useState } from "react";

import { describedRead } from "./driftErrors";
import type { EshuApiClient } from "../../api/client";
import { loadCloudRuntimeDriftPacket } from "../../api/investigationPacket";
import { Panel } from "../../components/atoms";
import { InvestigationEvidencePacketReader } from "../../components/InvestigationEvidencePacketReader";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { TruthPair } from "../CloudDriftPresentation";
import { cleanFilter, filtersKey, hasBoundedScope, type DriftFilters } from "../CloudDriftQuery";

export const PACKET_DEFAULT_MAX_SOURCE_FACTS = 50;
export const PACKET_MAX_SOURCE_FACTS = 200;

export interface DriftPacketPanelProps {
  readonly applied: DriftFilters;
  readonly client: EshuApiClient | undefined;
}

interface PacketForm {
  readonly filters: DriftFilters;
  readonly maxSourceFacts: string;
}

interface PacketRequest extends PacketForm {
  readonly nonce: number;
}

/** Clamps the typed value to 1..200, falling back to the default of 50. */
export function boundedMaxSourceFacts(raw: string): number {
  const parsed = Number.parseInt(raw, 10);
  if (!Number.isFinite(parsed) || parsed <= 0) return PACKET_DEFAULT_MAX_SOURCE_FACTS;
  return Math.min(parsed, PACKET_MAX_SOURCE_FACTS);
}

export default function DriftPacketPanel({
  applied,
  client,
}: DriftPacketPanelProps): React.JSX.Element {
  const initial: PacketForm = {
    filters: applied,
    maxSourceFacts: String(PACKET_DEFAULT_MAX_SOURCE_FACTS),
  };
  const appliedKey = filtersKey(applied);
  const [seedKey, setSeedKey] = useState(appliedKey);
  const [draft, setDraft] = useState<PacketForm>(initial);
  const [request, setRequest] = useState<PacketRequest>({ ...initial, nonce: 0 });
  if (seedKey !== appliedKey) {
    setSeedKey(appliedKey);
    setDraft(initial);
    setRequest({ ...initial, nonce: request.nonce + 1 });
  }
  const scoped = hasBoundedScope(request.filters);
  const enabled = client !== undefined && scoped;

  const packet = useAsyncResource(
    (signal) =>
      describedRead("Drift evidence packet", () => {
        if (client === undefined) throw new Error("drift API client is not configured");
        const filters = request.filters;
        return loadCloudRuntimeDriftPacket(
          client,
          {
            accountId: cleanFilter(filters.accountId),
            maxSourceFacts: boundedMaxSourceFacts(request.maxSourceFacts),
            projectId: cleanFilter(filters.projectId),
            provider: cleanFilter(filters.provider),
            scopeId: cleanFilter(filters.scopeId),
            subscriptionId: cleanFilter(filters.subscriptionId),
          },
          { signal },
        );
      }),
    [request],
    {
      enabled,
      fallbackError: "Drift evidence packet failed",
      initialLoading: enabled,
      resetDataOnReload: true,
    },
  );

  const set = (field: keyof DriftFilters, value: string): void =>
    setDraft({ ...draft, filters: { ...draft.filters, [field]: value } });

  return (
    <div className="drift-packet">
      <form
        aria-label="Drift evidence packet query"
        className="drift-tf-form"
        noValidate
        onSubmit={(event) => {
          event.preventDefault();
          // Clamp instead of blocking the submit, and show the value sent.
          const submitted = {
            ...draft,
            maxSourceFacts: String(boundedMaxSourceFacts(draft.maxSourceFacts)),
          };
          setDraft(submitted);
          setRequest({ ...submitted, nonce: request.nonce + 1 });
        }}
      >
        <select
          aria-label="Packet provider"
          className="popover-input"
          value={draft.filters.provider}
          onChange={(event) => set("provider", event.target.value)}
        >
          <option value="">Any provider</option>
          <option value="aws">AWS</option>
          <option value="gcp">GCP</option>
          <option value="azure">Azure</option>
        </select>
        <input
          aria-label="Packet account ID"
          className="popover-input mono"
          placeholder="account_id"
          value={draft.filters.accountId}
          onChange={(event) => set("accountId", event.target.value)}
        />
        {draft.filters.provider === "gcp" || draft.filters.projectId !== "" ? (
          <input
            aria-label="Packet project ID"
            className="popover-input mono"
            placeholder="project_id"
            value={draft.filters.projectId}
            onChange={(event) => set("projectId", event.target.value)}
          />
        ) : null}
        {draft.filters.provider === "azure" || draft.filters.subscriptionId !== "" ? (
          <input
            aria-label="Packet subscription ID"
            className="popover-input mono"
            placeholder="subscription_id"
            value={draft.filters.subscriptionId}
            onChange={(event) => set("subscriptionId", event.target.value)}
          />
        ) : null}
        <input
          aria-label="Packet scope ID"
          className="popover-input mono"
          placeholder="scope_id"
          value={draft.filters.scopeId}
          onChange={(event) => set("scopeId", event.target.value)}
        />
        <input
          aria-label="Max source facts"
          className="popover-input mono drift-packet-max"
          inputMode="numeric"
          max={PACKET_MAX_SOURCE_FACTS}
          min={1}
          type="number"
          value={draft.maxSourceFacts}
          onChange={(event) => setDraft({ ...draft, maxSourceFacts: event.target.value })}
        />
        <button className="btn-ghost active" type="submit">
          Load drift evidence packet
        </button>
      </form>
      <Panel
        className="drift-panel mt"
        title="Drift evidence packet"
        sub="investigation_evidence_packet.v2 for bounded provider-neutral runtime drift"
        action={packet.data ? <TruthPair truth={packetTruth(packet.data.truth)} /> : null}
      >
        {!scoped ? (
          <p className="empty">Enter a scope or account to load a drift evidence packet.</p>
        ) : null}
        {packet.loading ? <p className="empty">Loading drift evidence packet…</p> : null}
        {packet.error ? (
          <p className="empty drift-error" role="alert">
            {packet.error}
          </p>
        ) : null}
        {packet.data ? <InvestigationEvidencePacketReader packet={packet.data.packet} /> : null}
      </Panel>
    </div>
  );
}

function packetTruth(truth: {
  readonly freshness: { readonly state: string };
  readonly level: string;
}): { readonly freshness: string; readonly level: string } {
  return { freshness: truth.freshness.state, level: truth.level };
}
