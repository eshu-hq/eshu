// pages/nodes/NodeContextPanel.tsx
// Entity context and provenance inspector for the /nodes workbench (#12818).
// One read: GET /api/v0/entities/{entity_id}/context. It shows the entity
// identity, the truth envelope that backs the answer (level, freshness,
// profile, basis), the capped relationship list with an honest disclosure of
// the uncapped count, and any partial-evidence reasons. The panel mounts only
// once a node is selected, so it never issues a request on its own.
import { useState } from "react";

import type { EshuApiClient } from "../../api/client";
import { loadEntityContext } from "../../api/graphEntityContext";
import type { EntityContext } from "../../api/graphEntityContext";
import { Badge, FreshDot, Panel, TruthChip } from "../../components/atoms";
import { uiFresh, uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { LoadingState, RetryErrorBar } from "../repositories/RepositoryPagerParts";
import { RouterSafeLink } from "../repositories/RouterSafeLink";

export interface NodeContextPanelProps {
  readonly client?: EshuApiClient;
  readonly entityId: string;
  readonly onClose?: () => void;
  readonly onSelectEntity: (id: string) => void;
}

export function NodeContextPanel({
  client,
  entityId,
  onClose,
  onSelectEntity,
}: NodeContextPanelProps): React.JSX.Element {
  const [retry, setRetry] = useState(0);
  const res = useAsyncResource(
    async (signal) => (client ? loadEntityContext(client, entityId, { signal }) : null),
    [client, entityId, retry],
    {
      enabled: client !== undefined,
      fallbackError: "Failed to load the node context.",
      initialLoading: client !== undefined,
      resetDataOnReload: true,
    },
  );
  const context = res.data;

  return (
    <Panel
      className="flush nodes-context"
      title="Entity context"
      sub={entityId}
      action={
        onClose ? (
          <button className="btn-ghost" onClick={onClose} type="button">
            Close
          </button>
        ) : undefined
      }
    >
      <div aria-label="Node context" className="nodes-context-body" role="region">
        {!client ? (
          <p className="empty">Live Eshu API connection unavailable.</p>
        ) : res.error !== null ? (
          <RetryErrorBar message={res.error} onRetry={() => setRetry((n) => n + 1)} />
        ) : context === null ? (
          <LoadingState message="Loading node context…" />
        ) : (
          <ContextBody context={context} onSelectEntity={onSelectEntity} />
        )}
      </div>
    </Panel>
  );
}

function ContextBody({
  context,
  onSelectEntity,
}: {
  readonly context: EntityContext;
  readonly onSelectEntity: (id: string) => void;
}): React.JSX.Element {
  const truth = context.truth;
  const explorerTarget = context.name || context.id;
  const shown = context.relationships.length;
  return (
    <>
      <div className="nodes-context-head">
        <h3>{context.name || context.id}</h3>
        <div className="nodes-context-badges">
          {context.labels.map((label) => (
            <Badge key={label} tone="teal">
              {label}
            </Badge>
          ))}
          {truth ? <TruthChip level={uiTruth(truth.level)} /> : null}
          {truth ? <FreshDot state={uiFresh(truth.freshness.state)} /> : null}
        </div>
        <RouterSafeLink
          className="btn-ghost"
          to={`/explorer?q=${encodeURIComponent(explorerTarget)}`}
        >
          Open in Graph Explorer
        </RouterSafeLink>
      </div>

      {context.semanticSummary !== "" ? (
        <p className="nodes-summary">{context.semanticSummary}</p>
      ) : null}

      <dl className="nodes-kv">
        <dt>Entity id</dt>
        <dd className="mono">{context.id}</dd>
        {context.repoName !== "" || context.repoId !== "" ? (
          <>
            <dt>Repository</dt>
            <dd className="mono">{context.repoName || context.repoId}</dd>
          </>
        ) : null}
        {context.filePath !== "" ? (
          <>
            <dt>File</dt>
            <dd className="mono">
              {context.filePath}
              {context.startLine > 0 ? `:${context.startLine}` : ""}
              {context.endLine > context.startLine ? `–${context.endLine}` : ""}
            </dd>
          </>
        ) : null}
        {context.language !== "" ? (
          <>
            <dt>Language</dt>
            <dd>{context.language}</dd>
          </>
        ) : null}
      </dl>

      <section aria-label="Provenance" className="nodes-section">
        <h4>Provenance</h4>
        {truth ? (
          <dl className="nodes-kv">
            <dt>Truth level</dt>
            <dd>{truth.level}</dd>
            <dt>Freshness</dt>
            <dd>{truth.freshness.state}</dd>
            <dt>Capability</dt>
            <dd className="mono">{truth.capability}</dd>
            <dt>Profile</dt>
            <dd className="mono">{truth.profile}</dd>
            {truth.basis ? (
              <>
                <dt>Basis</dt>
                <dd>{truth.basis}</dd>
              </>
            ) : null}
            {truth.reason ? (
              <>
                <dt>Reason</dt>
                <dd>{truth.reason}</dd>
              </>
            ) : null}
          </dl>
        ) : (
          <p className="t-mut">This response carried no truth envelope.</p>
        )}
        {context.partialReasons.length > 0 ? (
          <ul aria-label="Partial evidence reasons" className="nodes-reasons">
            {context.partialReasons.map((reason) => (
              <li key={reason}>{reason}</li>
            ))}
          </ul>
        ) : null}
        {context.metadata.length > 0 ? (
          <dl aria-label="Entity metadata" className="nodes-kv">
            {context.metadata.map((entry) => (
              <MetadataRow entry={entry} key={entry.key} />
            ))}
          </dl>
        ) : null}
      </section>

      <section aria-label="Relationships" className="nodes-section">
        <h4>Relationships</h4>
        <p className="t-mut nodes-disclosure" role="status">
          {context.relationshipsTruncated
            ? `Showing ${shown} of ${context.relationshipCount} relationships (server cap ${context.relationshipLimit}).`
            : `Showing all ${shown} relationships.`}
        </p>
        {!context.relationshipsComplete ? (
          <p className="nodes-warning" role="status">
            Relationship build incomplete
            {context.truncationReason !== "" ? `: ${context.truncationReason}` : ""}. Absent
            relationships are not proof of absence.
          </p>
        ) : null}
        <div className="table-scroll">
          <table className="tbl wide">
            <thead>
              <tr>
                <th>Type</th>
                <th>Target</th>
              </tr>
            </thead>
            <tbody>
              {context.relationships.map((rel) => (
                <tr key={`${rel.type}|${rel.targetId}|${rel.targetName}`}>
                  <td>
                    <Badge tone="neutral">{rel.type}</Badge>
                  </td>
                  <td className="t-name">
                    {rel.targetId !== "" ? (
                      <button
                        className="repo-row-btn"
                        onClick={() => onSelectEntity(rel.targetId)}
                        type="button"
                      >
                        {rel.targetName || rel.targetId}
                      </button>
                    ) : (
                      rel.targetName || "—"
                    )}
                  </td>
                </tr>
              ))}
              {shown === 0 ? (
                <tr>
                  <td className="empty" colSpan={2}>
                    No outgoing relationships recorded for this node.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      </section>
    </>
  );
}

function MetadataRow({
  entry,
}: {
  readonly entry: { readonly key: string; readonly value: string };
}): React.JSX.Element {
  return (
    <>
      <dt>{entry.key}</dt>
      <dd className="mono">{entry.value}</dd>
    </>
  );
}
