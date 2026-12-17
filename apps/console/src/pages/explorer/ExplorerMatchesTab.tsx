// pages/explorer/ExplorerMatchesTab.tsx
// Entity Matches tab (#12816): every indexed entity whose name matches the
// search, one Go page at a time from POST /api/v0/entities/resolve. The
// offset and limit live in the URL, Next follows Go's next_offset only, and
// Retry re-reads the same offset. A failed page clears its rows.
import { useState, type FormEvent } from "react";

import { ExplorerPager } from "./ExplorerPager";
import {
  MATCH_PAGE_SIZES,
  parseOffset,
  parsePageSize,
  withParams,
  type ExplorerParamsControl,
} from "./explorerTabState";
import type { EshuApiClient } from "../../api/client";
import {
  ENTITY_RESOLVE_DEFAULT_LIMIT,
  ENTITY_RESOLVE_MAX_OFFSET,
  resolveEntityPage,
  type EntityMatchPage,
  type EntityMatchRow,
} from "../../api/entityWorkbench";
import { useAsyncResource } from "../../hooks/useAsyncResource";

export function ExplorerMatchesTab({
  client,
  onExplore,
  onOpenContext,
  params,
}: {
  readonly client?: EshuApiClient;
  readonly onExplore: (query: string) => void;
  readonly onOpenContext: (entityId: string) => void;
  readonly params: ExplorerParamsControl;
}): React.JSX.Element {
  const { searchParams, setSearchParams } = params;
  const name = (searchParams.get("q") ?? "").trim();
  const offset = parseOffset(searchParams.get("offset"), ENTITY_RESOLVE_MAX_OFFSET);
  const limit = parsePageSize(
    searchParams.get("limit"),
    MATCH_PAGE_SIZES,
    ENTITY_RESOLVE_DEFAULT_LIMIT,
  );
  // draft is tagged with the ?q= it was typed under, so a link or
  // Back/Forward that moves ?q= shows the new name instead of stale input.
  const [draft, setDraft] = useState<{ readonly name: string; readonly value: string } | null>(
    null,
  );
  const [nonce, setNonce] = useState(0);
  const input = draft !== null && draft.name === name ? draft.value : name;

  const page = useAsyncResource<EntityMatchPage>(
    (signal) => {
      if (!client) throw new Error("Live Eshu API connection unavailable.");
      return resolveEntityPage(client, { limit, name, offset, signal });
    },
    [client, name, limit, offset, nonce],
    {
      enabled: !!client && name !== "",
      fallbackError: "Entity matches are unavailable",
      resetDataOnReload: true,
    },
  );

  function submit(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    const next = input.trim();
    if (next === "") return;
    setDraft(null);
    if (next === name && offset === 0) {
      setNonce((n) => n + 1);
      return;
    }
    setSearchParams(withParams(searchParams, { q: next, offset: null }));
  }

  function goTo(nextOffset: number): void {
    setSearchParams(withParams(searchParams, { offset: nextOffset > 0 ? nextOffset : null }));
  }

  const data = page.data;
  return (
    <div className="explorer-tab-body" data-testid="explorer-matches-tab">
      <form className="explorer-form" onSubmit={submit}>
        <label className="explorer-field">
          <span>Entity name</span>
          <input
            aria-label="Match name"
            autoComplete="off"
            onChange={(e) => setDraft({ name, value: e.target.value })}
            placeholder="Exact entity, symbol, or service name"
            value={input}
          />
        </label>
        <label className="explorer-field">
          <span>Page size</span>
          <select
            aria-label="Matches page size"
            onChange={(e) =>
              setSearchParams(withParams(searchParams, { limit: e.target.value, offset: null }))
            }
            value={limit}
          >
            {MATCH_PAGE_SIZES.map((size) => (
              <option key={size} value={size}>
                {size}
              </option>
            ))}
          </select>
        </label>
        <button className="btn primary" disabled={!client || page.loading} type="submit">
          Find matches
        </button>
      </form>

      {!client ? <p className="explorer-muted">Live Eshu API connection unavailable.</p> : null}
      {client && name === "" ? (
        <p className="explorer-muted">
          Enter a name to list every indexed entity it resolves to (up to Go's 200-row resolve
          window).
        </p>
      ) : null}
      {page.loading ? <p className="explorer-muted">Loading matches…</p> : null}
      {page.error ? (
        <div className="explorer-error" role="alert">
          <span>⚠ {page.error}</span>
          <button className="btn-ghost" onClick={() => setNonce((n) => n + 1)} type="button">
            Retry
          </button>
        </div>
      ) : null}
      {data !== null && !page.loading && !page.error ? (
        <MatchResults
          data={data}
          onExplore={onExplore}
          onNext={data.nextOffset === null ? null : () => goTo(data.nextOffset ?? 0)}
          onOpenContext={onOpenContext}
          onPrevious={offset === 0 ? null : () => goTo(Math.max(0, offset - limit))}
        />
      ) : null}
    </div>
  );
}

function MatchResults({
  data,
  onExplore,
  onNext,
  onOpenContext,
  onPrevious,
}: {
  readonly data: EntityMatchPage;
  readonly onExplore: (query: string) => void;
  readonly onNext: (() => void) | null;
  readonly onOpenContext: (entityId: string) => void;
  readonly onPrevious: (() => void) | null;
}): React.JSX.Element {
  if (data.rows.length === 0) {
    if (data.offset === 0) {
      return <p className="explorer-muted">No indexed entity matched this name.</p>;
    }
    // A past-the-end offset (a stale link or a shrunk result) keeps Previous
    // so the operator can step back to rows that exist.
    return (
      <>
        <p className="explorer-muted">No matches on this page.</p>
        <ExplorerPager
          label="Entity matches"
          onNext={null}
          onPrevious={onPrevious}
          summary={pageSummary(data)}
        />
      </>
    );
  }
  const start = data.offset + 1;
  const end = data.offset + data.rows.length;
  const noun = data.totalCount === 1 ? "match" : "matches";
  const total =
    data.totalAccuracy === "exact"
      ? `${data.totalCount} ${noun} (exact)`
      : `at least ${data.totalCount} ${noun} (lower bound)`;
  return (
    <>
      <p className="explorer-disclosure" data-testid="explorer-matches-total">
        Showing {start}–{end} · {total} · server page size {data.limit}
      </p>
      {data.windowExhausted ? (
        <p className="explorer-trunc" role="note">
          More matches exist past Go&apos;s 200-row resolve window. Narrow the name to see them.
        </p>
      ) : null}
      <div
        aria-label="Graph entity matches table"
        className="explorer-table-scroll"
        role="region"
        tabIndex={0}
      >
        <table className="explorer-table" data-testid="explorer-matches-list">
          <thead>
            <tr>
              <th scope="col">Name</th>
              <th scope="col">Kind</th>
              <th scope="col">Repository</th>
              <th scope="col">Location</th>
              <th scope="col">Actions</th>
            </tr>
          </thead>
          <tbody>
            {data.rows.map((row) => (
              <tr key={row.id}>
                <td className="mono">{row.name}</td>
                <td>{row.labels.join(", ") || row.kind}</td>
                <td>{row.repoName || row.repoId || "—"}</td>
                <td className="mono">{locationLabel(row)}</td>
                <td className="explorer-actions">
                  <button
                    className="btn-ghost"
                    disabled={row.id === ""}
                    onClick={() => onOpenContext(row.id)}
                    type="button"
                  >
                    Open context
                  </button>
                  <button
                    className="btn-ghost"
                    onClick={() => onExplore(exploreQuery(row))}
                    type="button"
                  >
                    Explore graph
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <ExplorerPager
        label="Entity matches"
        onNext={onNext}
        onPrevious={onPrevious}
        summary={pageSummary(data)}
      />
    </>
  );
}

function pageSummary(data: EntityMatchPage): string {
  return `Page ${Math.floor(data.offset / Math.max(1, data.limit)) + 1}`;
}

function locationLabel(row: EntityMatchRow): string {
  if (row.filePath === "") return "—";
  if (row.startLine > 0 && row.endLine > 0)
    return `${row.filePath}:${row.startLine}-${row.endLine}`;
  if (row.startLine > 0) return `${row.filePath}:${row.startLine}`;
  return row.filePath;
}

// exploreQuery picks the graph-tab search that resolves to exactly this row:
// workloads through the bounded workload resolver, content entities by their
// canonical id (Go resolves a content-entity: handle directly), and anything
// else by name.
export function exploreQuery(row: EntityMatchRow): string {
  if (row.kind === "workload" || row.labels.includes("Workload")) return `workload:${row.name}`;
  if (row.id.startsWith("content-entity:")) return row.id;
  return row.name;
}
