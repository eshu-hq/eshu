// pages/nodes/NodesContextTab.tsx
// Entity Context & Provenance tab of the /nodes workbench (#12818). The tab
// shows one node's live context (GET /api/v0/entities/{entity_id}/context).
// With no node selected it shows a prompt and issues zero requests; the node
// is chosen from the Entity Inventory tab or typed in by entity id. The Entity
// ID input is a local draft that follows ?entity= whenever the URL changes
// (a selection, Close, back/forward, or a pasted link) without an effect.
import { lazy, Suspense } from "react";
import type { FormEvent } from "react";

import { useUrlSyncedValue } from "./useUrlSyncedValue";
import type { EshuApiClient } from "../../api/client";
import { Panel } from "../../components/atoms";
import { LoadingState } from "../repositories/RepositoryPagerParts";

const NodeContextPanel = lazy(() =>
  import("./NodeContextPanel").then((m) => ({ default: m.NodeContextPanel })),
);

export interface NodesContextTabProps {
  readonly client?: EshuApiClient;
  readonly entityId: string | null;
  readonly onSelectEntity: (id: string | null) => void;
}

export function NodesContextTab({
  client,
  entityId,
  onSelectEntity,
}: NodesContextTabProps): React.JSX.Element {
  // The draft reaches the URL only on submit, so a keystroke does not mark it
  // as acknowledged; the next ?entity= change replaces it.
  const [draft, setDraft] = useUrlSyncedValue(entityId ?? "", { mirrorToUrl: false });

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const next = draft.trim();
    onSelectEntity(next === "" ? null : next);
  }

  return (
    <div className="nodes-tab-body" data-testid="nodes-context-tab">
      <form aria-label="Load node context" className="nodes-id-form" onSubmit={submit}>
        <label className="nodes-id-field">
          <span>Entity ID</span>
          <input
            aria-label="Entity ID"
            onChange={(e) => setDraft(e.target.value)}
            placeholder="e.g. workload:checkout-service"
            type="text"
            value={draft}
          />
        </label>
        <button className="btn-ghost" type="submit">
          Load context
        </button>
      </form>

      {entityId ? (
        <Suspense fallback={<LoadingState message="Loading node context…" />}>
          <NodeContextPanel
            client={client}
            entityId={entityId}
            key={entityId}
            onClose={() => onSelectEntity(null)}
            onSelectEntity={onSelectEntity}
          />
        </Suspense>
      ) : (
        <Panel className="flush" title="Entity context" sub="no node selected">
          <p className="empty">
            Select a node in the Entity Inventory tab, or enter an entity ID above, to load its live
            context and provenance.
          </p>
        </Panel>
      )}
    </div>
  );
}
