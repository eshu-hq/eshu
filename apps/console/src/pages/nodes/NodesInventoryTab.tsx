// pages/nodes/NodesInventoryTab.tsx
// Entity Inventory tab of the /nodes workbench (#12818): per-kind stat tiles,
// kind chips with live counts, a name search, and a server-paged entity table
// backed by GET /api/v0/graph/entities. Paging is offset-based per the Go
// contract; Previous replays the visited-offset history, Retry re-reads the
// same offset, and a failed page clears its rows (resetDataOnReload) rather
// than leaving the last page on screen. Selecting a row loads its live
// context in an inspector that is lazy: no context request fires until a
// node is selected.
import { lazy, Suspense, useState } from "react";

import { chipLabel } from "./nodesTabs";
import { useUrlSyncedValue } from "./useUrlSyncedValue";
import type { EshuApiClient } from "../../api/client";
import { GRAPH_ENTITY_DEFAULT_LIMIT, loadGraphEntities } from "../../api/graphEntities";
import type { GraphEntityKindCount, GraphEntityPage } from "../../api/graphEntities";
import { Badge, FreshDot, Panel, TruthChip } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import { fmt, uiFresh, uiTruth } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import {
  LoadingState,
  PagerRow,
  RetryErrorBar,
  ConnectionUnavailable,
} from "../repositories/RepositoryPagerParts";
import { usePageHistory } from "../repositories/usePageHistory";

const NodeContextPanel = lazy(() =>
  import("./NodeContextPanel").then((m) => ({ default: m.NodeContextPanel })),
);

const PAGE_SIZE_OPTIONS: readonly number[] = [25, 50, 100, 200];

export interface NodesInventoryTabProps {
  readonly client?: EshuApiClient;
  readonly sourceLabel: string;
  readonly kind: string | null;
  // initialQuery is the URL's ?q=. The search box owns its value locally (a
  // controlled input bound to router state can drop keystrokes) and mirrors
  // each change back through onQueryChange; an external URL change (back,
  // forward, a pasted link) is adopted during render (see useUrlSyncedValue).
  readonly initialQuery: string;
  readonly selectedId: string | null;
  readonly onSelectKind: (kind: string | null) => void;
  readonly onQueryChange: (q: string) => void;
  readonly onSelectEntity: (id: string | null) => void;
}

export function NodesInventoryTab({
  client,
  sourceLabel,
  kind,
  initialQuery,
  selectedId,
  onSelectKind,
  onQueryChange,
  onSelectEntity,
}: NodesInventoryTabProps): React.JSX.Element {
  const [q, setQ] = useUrlSyncedValue(initialQuery);
  const [limit, setLimit] = useState(GRAPH_ENTITY_DEFAULT_LIMIT);
  const [retry, setRetry] = useState(0);
  // The chips and tiles keep the last good facet counts while a page reloads
  // or fails, so only the entity rows (not the filter controls) are cleared.
  const [kinds, setKinds] = useState<readonly GraphEntityKindCount[]>([]);
  const pages = usePageHistory(`${kind ?? ""}|${q}|${limit}`, 0);
  const offset = pages.token;

  const res = useAsyncResource(
    async (signal) =>
      client
        ? loadGraphEntities(client, { kind: kind ?? undefined, q, limit, offset }, { signal })
        : null,
    [client, kind, q, limit, offset, retry],
    {
      enabled: client !== undefined,
      fallbackError: "Failed to load the graph entity inventory.",
      initialLoading: client !== undefined,
      resetDataOnReload: true,
      onSuccess: (page) => {
        if (page && page.provenance === "live") setKinds(page.kinds);
      },
    },
  );
  const page: GraphEntityPage | null = res.data;
  const unavailable = page?.provenance === "unavailable";
  const rows = page?.entities ?? [];
  const kindCount = kinds.reduce((sum, row) => sum + row.count, 0);
  const cloudCount = kinds.find((row) => row.kind === "cloud_resources")?.count ?? null;
  const showCounts = client !== undefined && !unavailable && kinds.length > 0;

  const sub = !client
    ? "unavailable"
    : res.loading && page === null
      ? "loading…"
      : unavailable
        ? "unavailable"
        : kind === null
          ? `${sourceLabel} · pick a kind to browse`
          : `${sourceLabel} · ${rows.length} shown`;

  return (
    <div className="nodes-tab-body" data-testid="nodes-inventory-tab">
      <StudioBentoStrip
        ariaLabel="Node inventory posture"
        tiles={[
          {
            id: "stored-entities",
            kicker: "Stored entities",
            sub: `${kinds.length} node kinds`,
            tone: "teal",
            value: showCounts ? fmt(kindCount) : "—",
          },
          {
            id: "node-kinds",
            kicker: "Node kinds",
            sub: "first-class facets",
            tone: "teal",
            value: showCounts ? kinds.length : "—",
          },
          {
            id: "cloud-resources",
            kicker: "Cloud resources",
            sub: "VPC · LB · SG · IAM · data",
            tone: "violet",
            value: showCounts && cloudCount !== null ? fmt(cloudCount) : "—",
          },
          {
            id: "total-in-facets",
            kicker: "Total in facets",
            sub: "stored graph-node totals",
            tone: "ember",
            value: page && !unavailable ? fmt(page.total) : showCounts ? fmt(kindCount) : "—",
          },
        ]}
      />

      <div className={selectedId ? "nodes-split" : undefined}>
        <Panel
          className="flush"
          title="Graph entities"
          sub={sub}
          action={
            <div className="panel-action-stack">
              {page?.truth ? <TruthChip level={uiTruth(page.truth.level)} /> : null}
              {page?.truth ? <FreshDot state={uiFresh(page.truth.freshness.state)} /> : null}
              <div className="searchbox compact">
                <input
                  aria-label="Find a node by name, type or account"
                  placeholder="Find a node by name, type or account…"
                  value={q}
                  onChange={(e) => {
                    setQ(e.target.value);
                    onQueryChange(e.target.value);
                  }}
                />
              </div>
            </div>
          }
        >
          <div className="chip-row" role="group" aria-label="Filter by kind">
            <button
              type="button"
              aria-pressed={kind === null}
              className={`chip${kind === null ? " active" : ""}`}
              onClick={() => onSelectKind(null)}
            >
              All <span className="chip-count">{showCounts ? fmt(kindCount) : "—"}</span>
            </button>
            {kinds.map((row) => (
              <button
                key={row.kind}
                type="button"
                aria-pressed={kind === row.kind}
                className={`chip${kind === row.kind ? " active" : ""}`}
                onClick={() => onSelectKind(row.kind)}
              >
                {chipLabel(row.kind)} <span className="chip-count">{fmt(row.count)}</span>
              </button>
            ))}
          </div>
          <div className="nodes-filter-note">
            <label className="nodes-page-size">
              <span>Rows per page</span>
              <select
                aria-label="Rows per page"
                value={limit}
                onChange={(e) => setLimit(Number(e.target.value))}
              >
                {PAGE_SIZE_OPTIONS.map((option) => (
                  <option key={option} value={option}>
                    {option}
                  </option>
                ))}
              </select>
            </label>
            <span className="t-mut">
              Search matches entity names on the server once a kind is picked. Counts are label
              totals and can include historical records the list excludes.
            </span>
          </div>

          {!client ? (
            <ConnectionUnavailable />
          ) : res.error !== null ? (
            <RetryErrorBar message={res.error} onRetry={() => setRetry((n) => n + 1)} />
          ) : page === null ? (
            <LoadingState message="Loading graph entities…" />
          ) : unavailable ? (
            <p className="empty">
              Graph entity inventory unavailable from this source. An authoritative platform profile
              with a materialised graph is required.
            </p>
          ) : kind === null ? (
            <p className="empty">Select a kind above to browse its entities.</p>
          ) : (
            <>
              <div
                aria-label="Node inventory table"
                className="table-scroll"
                role="region"
                tabIndex={0}
              >
                <table className="tbl wide">
                  <thead>
                    <tr>
                      <th>Name</th>
                      <th>Kind</th>
                      <th>Account / scope</th>
                    </tr>
                  </thead>
                  <tbody>
                    {rows.map((row) => (
                      <tr
                        className={row.id !== "" && row.id === selectedId ? "is-sel" : undefined}
                        key={row.id || row.name}
                      >
                        <td className="t-name">
                          {row.id !== "" ? (
                            <button
                              aria-pressed={row.id === selectedId}
                              className="repo-row-btn"
                              onClick={() => onSelectEntity(row.id === selectedId ? null : row.id)}
                              type="button"
                            >
                              {row.name || row.id}
                            </button>
                          ) : (
                            <span title="This row has no graph id, so its context cannot be read.">
                              {row.name || "—"}
                            </span>
                          )}
                        </td>
                        <td>
                          <Badge tone="teal">{chipLabel(row.kind)}</Badge>
                        </td>
                        <td className="t-mut mono nodes-account">{row.account || "—"}</td>
                      </tr>
                    ))}
                    {rows.length === 0 ? (
                      <tr>
                        <td colSpan={3} className="empty">
                          {q !== ""
                            ? "No nodes match this search."
                            : "No nodes of this kind from this source."}
                        </td>
                      </tr>
                    ) : null}
                  </tbody>
                </table>
              </div>
              {page.truncated ? (
                <p className="nodes-truncation" role="status">
                  More rows follow this page; any total for this list is only a lower bound while
                  truncated.
                </p>
              ) : null}
            </>
          )}
          {/* The pager sits outside the error/loading/table switch so a failed
              later page keeps Previous reachable and busy reflects the read. */}
          {client && !unavailable && kind !== null ? (
            <PagerRow
              label="Graph entities pagination"
              summary={
                rows.length > 0 ? `rows ${offset + 1}–${offset + rows.length}` : `offset ${offset}`
              }
              canPrevious={pages.depth > 0}
              canNext={page !== null && page.nextOffset !== null}
              busy={res.loading}
              onPrevious={pages.previous}
              onNext={() => {
                if (page !== null && page.nextOffset !== null) pages.next(page.nextOffset);
              }}
            />
          ) : null}
        </Panel>

        {selectedId ? (
          <Suspense fallback={<LoadingState message="Loading node context…" />}>
            <NodeContextPanel
              client={client}
              entityId={selectedId}
              key={selectedId}
              onClose={() => onSelectEntity(null)}
              onSelectEntity={onSelectEntity}
            />
          </Suspense>
        ) : null}
      </div>
    </div>
  );
}
