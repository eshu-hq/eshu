// pages/explorer/ExplorerContextTab.tsx
// Context & Relations tab (#12816): one entity's relationships from
// GET /api/v0/entities/{entity_id}/context. The Go route takes no paging
// parameters and cuts relationships at 50 rows, so this tab pages client-side
// over the rows Go shipped and keeps Go's own truncation facts visible:
//   - server cap: relationship_count is the exact pre-cut total;
//   - upstream bound: relationships_complete=false, so the count is a floor.
import { useState, type FormEvent } from "react";

import { ExplorerPager } from "./ExplorerPager";
import {
  CONTEXT_PAGE_SIZES,
  parseOffset,
  parsePageSize,
  withParams,
  type ExplorerParamsControl,
} from "./explorerTabState";
import { EshuApiHttpError, type EshuApiClient } from "../../api/client";
import {
  ENTITY_CONTEXT_RELATIONSHIP_CAP,
  loadEntityContext,
  type EntityContext,
  type EntityContextRelationship,
} from "../../api/entityWorkbench";
import { EshuEnvelopeError } from "../../api/envelope";
import { RouterSafeLink } from "../../components/RouterSafeLink";
import { useAsyncResource } from "../../hooks/useAsyncResource";

type ContextRead =
  | { readonly kind: "found"; readonly context: EntityContext }
  | { readonly kind: "not_found" };

const DEFAULT_CONTEXT_PAGE = 25;

export function ExplorerContextTab({
  client,
  params,
}: {
  readonly client?: EshuApiClient;
  readonly params: ExplorerParamsControl;
}): React.JSX.Element {
  const { searchParams, setSearchParams } = params;
  const entityId = (searchParams.get("entity_id") ?? "").trim();
  const limit = parsePageSize(searchParams.get("limit"), CONTEXT_PAGE_SIZES, DEFAULT_CONTEXT_PAGE);
  const [draft, setDraft] = useState<string | null>(null);
  const [nonce, setNonce] = useState(0);
  const input = draft ?? entityId;

  const read = useAsyncResource<ContextRead>(
    async (signal) => {
      if (!client) throw new Error("Live Eshu API connection unavailable.");
      try {
        return { kind: "found", context: await loadEntityContext(client, entityId, signal) };
      } catch (error) {
        if (isNotFound(error)) return { kind: "not_found" };
        throw error;
      }
    },
    [client, entityId, nonce],
    {
      enabled: !!client && entityId !== "",
      fallbackError: "Entity context is unavailable",
      resetDataOnReload: true,
    },
  );

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const next = input.trim();
    if (next === "") return;
    if (next === entityId) {
      setNonce((n) => n + 1);
      return;
    }
    openEntity(next);
  }

  function openEntity(id: string): void {
    setDraft(null);
    setSearchParams(withParams(searchParams, { entity_id: id, offset: null }));
  }

  const data = read.data;
  return (
    <div className="explorer-tab-body" data-testid="explorer-context-tab">
      <form className="explorer-form" onSubmit={submit}>
        <label className="explorer-field explorer-field-wide">
          <span>Entity id</span>
          <input
            aria-label="Context entity id"
            autoComplete="off"
            onChange={(e) => setDraft(e.target.value)}
            placeholder="content-entity:… or workload:…"
            value={input}
          />
        </label>
        <button className="btn primary" disabled={!client || read.loading} type="submit">
          Load context
        </button>
      </form>

      {!client ? <p className="explorer-muted">Live Eshu API connection unavailable.</p> : null}
      {client && entityId === "" ? (
        <p className="explorer-muted">
          Pick an entity in Entity Matches, or paste an entity id, to read its relationships.
        </p>
      ) : null}
      {read.loading ? <p className="explorer-muted">Loading entity context…</p> : null}
      {read.error ? (
        <div className="explorer-error" role="alert">
          <span>⚠ {read.error}</span>
          <button className="btn-ghost" onClick={() => setNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}
      {data?.kind === "not_found" && !read.loading ? (
        <p className="explorer-muted" data-testid="explorer-context-not-found">
          No entity with id <span className="mono">{entityId}</span> is indexed or visible to you.
        </p>
      ) : null}
      {data?.kind === "found" && !read.loading && !read.error ? (
        <ContextBody
          context={data.context}
          limit={limit}
          offset={parseOffset(searchParams.get("offset"), ENTITY_CONTEXT_RELATIONSHIP_CAP)}
          onLimit={(next) =>
            setSearchParams(withParams(searchParams, { limit: next, offset: null }))
          }
          onOffset={(next) =>
            setSearchParams(withParams(searchParams, { offset: next > 0 ? next : null }))
          }
          onOpenEntity={openEntity}
        />
      ) : null}
    </div>
  );
}

function ContextBody({
  context,
  limit,
  offset: requestedOffset,
  onLimit,
  onOffset,
  onOpenEntity,
}: {
  readonly context: EntityContext;
  readonly limit: number;
  readonly offset: number;
  readonly onLimit: (limit: number) => void;
  readonly onOffset: (offset: number) => void;
  readonly onOpenEntity: (id: string) => void;
}): React.JSX.Element {
  const rows = context.relationships;
  const shipped = rows.length;
  // Clamp a hand-edited offset to the last real window of shipped rows.
  const offset =
    shipped === 0 ? 0 : Math.min(requestedOffset, Math.floor((shipped - 1) / limit) * limit);
  const window = rows.slice(offset, offset + limit);
  const source = sourceHref(context);
  return (
    <>
      <div className="explorer-entity-head">
        <div>
          <div className="insp-kind">{context.labels.join(", ") || "entity"}</div>
          <div className="insp-title">{context.name || context.id}</div>
          <div className="t-mut mono">{context.id}</div>
        </div>
        <div className="kv-list">
          <div className="kv">
            <span>Repository</span>
            <strong>{context.repoName || context.repoId || "—"}</strong>
          </div>
          {source !== null ? (
            <div className="kv">
              <span>Source</span>
              <RouterSafeLink className="mono" to={source}>
                {sourceText(context)}
              </RouterSafeLink>
            </div>
          ) : null}
        </div>
      </div>

      <TruncationNotice context={context} />

      {shipped === 0 ? (
        <p className="explorer-muted">Go returned no relationships for this entity.</p>
      ) : (
        <>
          <div
            aria-label="Entity relationships table"
            className="explorer-table-scroll"
            role="region"
            tabIndex={0}
          >
            <table className="explorer-table" data-testid="explorer-context-list">
              <thead>
                <tr>
                  <th scope="col">Direction</th>
                  <th scope="col">Type</th>
                  <th scope="col">Other entity</th>
                  <th scope="col">Reason</th>
                </tr>
              </thead>
              <tbody>
                {window.map((row, index) => (
                  <RelationshipRow
                    key={`${offset + index}`}
                    onOpenEntity={onOpenEntity}
                    row={row}
                  />
                ))}
              </tbody>
            </table>
          </div>
          <div className="explorer-pager-bar">
            <label className="explorer-field explorer-field-inline">
              <span>Rows</span>
              <select
                aria-label="Context page size"
                onChange={(e) => onLimit(Number(e.target.value))}
                value={limit}
              >
                {CONTEXT_PAGE_SIZES.map((size) => (
                  <option key={size} value={size}>
                    {size}
                  </option>
                ))}
              </select>
            </label>
            <ExplorerPager
              label="Context relationships"
              onNext={offset + limit < shipped ? () => onOffset(offset + limit) : null}
              onPrevious={offset > 0 ? () => onOffset(Math.max(0, offset - limit)) : null}
              summary={`Showing ${offset + 1}–${Math.min(offset + limit, shipped)} of ${shipped}`}
            />
          </div>
        </>
      )}
    </>
  );
}

function TruncationNotice({ context }: { readonly context: EntityContext }): React.JSX.Element {
  const shipped = context.relationships.length;
  return (
    <div className="explorer-disclosure" data-testid="explorer-context-limits">
      <p>
        {context.serverCapped
          ? context.upstreamBounded
            ? // The pre-cut total is itself a lower bound; the upstream note says why.
              `Server cap: Go returned the first ${shipped} of at least ${context.relationshipCount} relationships (cap ${context.relationshipLimit} rows).`
            : `Server cap: Go returned the first ${shipped} of ${context.relationshipCount} relationships (cap ${context.relationshipLimit} rows; ${context.relationshipCount} is the exact pre-cut total).`
          : `${shipped} relationship${shipped === 1 ? "" : "s"} returned (server cap ${context.relationshipLimit} rows).`}
      </p>
      {context.upstreamBounded ? (
        <p className="explorer-trunc" role="note">
          Upstream bound: an upstream read stopped at its own limit
          {context.truncationReason ? ` (${context.truncationReason})` : ""}, so{" "}
          {context.relationshipCount} is a lower bound.
        </p>
      ) : null}
      {context.partialReasons.length > 0 ? (
        <p className="explorer-trunc" role="note">
          Partial: {context.partialReasons.join(", ")}
        </p>
      ) : null}
    </div>
  );
}

function RelationshipRow({
  onOpenEntity,
  row,
}: {
  readonly onOpenEntity: (id: string) => void;
  readonly row: EntityContextRelationship;
}): React.JSX.Element {
  const incoming = row.direction === "incoming";
  const otherId = incoming ? row.sourceId : row.targetId;
  const otherName = (incoming ? row.sourceName : row.targetName) || otherId || "unknown";
  return (
    <tr>
      <td>{incoming ? "← incoming" : "→ outgoing"}</td>
      <td className="mono">{row.type}</td>
      <td>
        {otherId !== "" ? (
          <button
            className="explorer-link"
            onClick={() => onOpenEntity(otherId)}
            title={`Open context for ${otherId}`}
            type="button"
          >
            {otherName}
          </button>
        ) : (
          otherName
        )}
      </td>
      <td className="t-mut">{row.reason || "—"}</td>
    </tr>
  );
}

function sourceHref(context: EntityContext): string | null {
  if (context.repoId === "" || context.filePath === "") return null;
  const params = new URLSearchParams({ path: context.filePath });
  if (context.startLine > 0) params.set("lineStart", String(context.startLine));
  if (context.endLine > 0) params.set("lineEnd", String(context.endLine));
  return `/repositories/${encodeURIComponent(context.repoId)}/source?${params.toString()}`;
}

function sourceText(context: EntityContext): string {
  if (context.startLine > 0 && context.endLine > 0) {
    return `${context.filePath}:${context.startLine}-${context.endLine}`;
  }
  return context.filePath;
}

function isNotFound(error: unknown): boolean {
  if (error instanceof EshuApiHttpError) return error.status === 404;
  if (error instanceof EshuEnvelopeError) return error.error.code.toLowerCase() === "not_found";
  return false;
}
