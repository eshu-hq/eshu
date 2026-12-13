// pages/impact/DeployableUnitPacketPanel.tsx
// Deployable-unit packet /impact tab (#12722). The packet query is URL-owned
// (scope_id, generation_id, repository_id): submitting writes those keys only,
// keeping the impact query and tab, and the packet loads from the URL through
// useAsyncResource. Each result carries the key it was loaded for, so a slow
// response for an older packet can never replace a newer one, and nothing
// updates after the tab unmounts. Lazy-loaded by ImpactEvidenceTabs.
import { useState, type FormEvent } from "react";

import { packetQueryKey, type PacketQuery } from "./impactQueryState";
import type { EshuApiClient } from "../../api/client";
import {
  loadDeployableUnitPacket,
  type InvestigationPacketResult,
} from "../../api/investigationPacket";
import { Panel } from "../../components/atoms";
import { InvestigationEvidencePacketReader } from "../../components/InvestigationEvidencePacketReader";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export interface DeployableUnitPacketPanelProps {
  readonly canLoad: boolean;
  readonly client?: EshuApiClient;
  readonly onSubmit: (query: PacketQuery) => void;
  readonly query: PacketQuery;
}

interface KeyedPacket {
  readonly error: string;
  readonly key: string;
  readonly packet: InvestigationPacketResult | null;
}

const MAX_SOURCE_FACTS = 50;

export default function DeployableUnitPacketPanel({
  canLoad,
  client,
  onSubmit,
  query,
}: DeployableUnitPacketPanelProps): React.JSX.Element {
  // reload counts explicit submits so resubmitting unchanged inputs (a retry)
  // still refetches; it is part of the request key.
  const [reload, setReload] = useState(0);
  const [formError, setFormError] = useState("");
  const scopeId = query.scopeId.trim();
  const generationId = query.generationId.trim();
  const repositoryId = query.repositoryId.trim();
  const key = `${packetQueryKey(query)}#${reload}`;
  const enabled = canLoad && client !== undefined && scopeId.length > 0 && generationId.length > 0;
  const resource = useAsyncResource<KeyedPacket>(
    async () => {
      if (client === undefined) return { error: "", key, packet: null };
      try {
        const packet = await loadDeployableUnitPacket(client, {
          generationId,
          maxSourceFacts: MAX_SOURCE_FACTS,
          repositoryId: repositoryId.length > 0 ? repositoryId : undefined,
          scopeId,
        });
        return { error: "", key, packet };
      } catch (loadError: unknown) {
        const message =
          loadError instanceof Error ? loadError.message : "failed to load deployable-unit packet";
        return { error: message, key, packet: null };
      }
    },
    [client, key],
    {
      enabled,
      fallbackError: "failed to load deployable-unit packet",
      initialLoading: enabled,
    },
  );
  const current = enabled && resource.data?.key === key ? resource.data : null;
  const busy = enabled && current === null;
  const error = formError || current?.error || "";

  const submit = (next: PacketQuery): void => {
    if (next.scopeId.trim().length === 0 || next.generationId.trim().length === 0) {
      setFormError("scope_id and generation_id are required.");
      return;
    }
    setFormError("");
    setReload((count) => count + 1);
    onSubmit(next);
  };

  return (
    <Panel
      title="Deployable-unit packet"
      sub="Bounded admission truth from the shared investigation packet route"
    >
      <PacketForm canLoad={canLoad} initial={query} key={packetQueryKey(query)} onSubmit={submit} />
      {busy ? (
        <p className="inline-state" role="status">
          Loading packet...
        </p>
      ) : null}
      {error ? <p className="src-err">{error}</p> : null}
      {current?.packet ? (
        <div className="mt">
          <InvestigationEvidencePacketReader packet={current.packet.packet} />
        </div>
      ) : null}
    </Panel>
  );
}

// PacketForm holds the draft inputs. The parent keys it on the URL packet
// query, so a URL change (back/forward, deep link) resets the draft without an
// effect.
function PacketForm({
  canLoad,
  initial,
  onSubmit,
}: {
  readonly canLoad: boolean;
  readonly initial: PacketQuery;
  readonly onSubmit: (query: PacketQuery) => void;
}): React.JSX.Element {
  const [draft, setDraft] = useState<PacketQuery>(initial);
  const submit = (event: FormEvent<HTMLFormElement>): void => {
    event.preventDefault();
    onSubmit({
      generationId: draft.generationId.trim(),
      repositoryId: draft.repositoryId.trim(),
      scopeId: draft.scopeId.trim(),
    });
  };
  return (
    <form className="impact-packet-query" onSubmit={submit}>
      <label>
        <span>Scope ID</span>
        <input
          aria-label="Packet scope ID"
          className="popover-input mono"
          onChange={(event) => setDraft((value) => ({ ...value, scopeId: event.target.value }))}
          placeholder="scope_id"
          value={draft.scopeId}
        />
      </label>
      <label>
        <span>Generation ID</span>
        <input
          aria-label="Packet generation ID"
          className="popover-input mono"
          onChange={(event) =>
            setDraft((value) => ({ ...value, generationId: event.target.value }))
          }
          placeholder="generation_id"
          value={draft.generationId}
        />
      </label>
      <label>
        <span>Repository ID</span>
        <input
          aria-label="Packet repository ID"
          className="popover-input mono"
          onChange={(event) =>
            setDraft((value) => ({ ...value, repositoryId: event.target.value }))
          }
          placeholder="optional repository_id"
          value={draft.repositoryId}
        />
      </label>
      <button className="btn-ghost active" disabled={!canLoad} type="submit">
        Load deployable-unit packet
      </button>
    </form>
  );
}
