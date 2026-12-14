// pages/relationships/RelationshipsEdgesTab.tsx
// Tab 2 (lazy): Zero-useEffect server-paginated concrete edges browser over
// POST /api/v0/relationships/edges with opaque keyset cursor continuation,
// verb/layer/source_tool/endpoint filters, stale-row clearing on error,
// cursor-preserving Retry, and honest truncation disclosure (#12817).

import { useMemo, useState } from "react";

import { edgeEndpointHref } from "./RelationshipsEdgePreviewPanel";
import { ToolLegend } from "./RelationshipsShared";
import {
  parseGraphLayer,
  parsePositiveLimit,
  resolveEdgeVerb,
  verbsForLayer,
} from "./relationshipsTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadRelationshipEdgesPage,
  RELATIONSHIP_EDGES_DEFAULT_LIMIT,
  RELATIONSHIP_EDGES_MAX_LIMIT,
} from "../../api/relationshipsCatalog";
import { CANONICAL_SOURCE_TOOLS, GRAPH_LAYERS } from "../../api/relationshipVocabulary";
import { Badge, Panel } from "../../components/atoms";
import type { GraphLayer } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { RouterSafeLink } from "../repositories/RouterSafeLink";

const EDGE_LIMIT_OPTIONS: readonly number[] = [10, 25, 50, 100, 200];

export interface RelationshipsEdgesTabProps {
  readonly client?: EshuApiClient;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

export function RelationshipsEdgesTab({
  client,
  searchParams,
  setSearchParams,
}: RelationshipsEdgesTabProps): React.JSX.Element {
  const layer = parseGraphLayer(searchParams.get("layer"));
  const availableVerbs = useMemo(() => verbsForLayer(layer), [layer]);
  const activeVerbMeta = resolveEdgeVerb(searchParams.get("verb"), layer);
  const activeVerb = activeVerbMeta.verb;
  const sourceTool = (searchParams.get("source_tool") ?? "").trim().toLowerCase();
  const limit = parsePositiveLimit(
    searchParams.get("limit"),
    RELATIONSHIP_EDGES_DEFAULT_LIMIT,
    RELATIONSHIP_EDGES_MAX_LIMIT,
  );

  const [sourceFilter, setSourceFilter] = useState("");
  const [targetFilter, setTargetFilter] = useState("");
  const [retryNonce, setRetryNonce] = useState(0);

  const queryKey = `${activeVerb}|${sourceTool}|${limit}`;
  const [cursorState, setCursorState] = useState<{
    readonly queryKey: string;
    readonly stack: readonly (string | null)[];
  }>({ queryKey, stack: [null] });

  const activeStack = cursorState.queryKey === queryKey ? cursorState.stack : [null];
  const activeCursor = activeStack[activeStack.length - 1] ?? undefined;
  const pageNumber = activeStack.length;

  const edgesRes = useAsyncResource(
    (signal) => {
      if (!client) {
        return Promise.reject(new Error("Live Eshu API connection unavailable."));
      }
      return loadRelationshipEdgesPage(
        client,
        {
          verb: activeVerb,
          limit,
          sourceTool: sourceTool || undefined,
          cursor: activeCursor,
        },
        { signal },
      );
    },
    [client, activeVerb, sourceTool, limit, activeCursor, retryNonce],
    {
      enabled: Boolean(client),
      fallbackError: "Failed to load relationship edges.",
      initialLoading: Boolean(client),
      resetDataOnReload: true,
    },
  );

  function updateParams(mutate: (next: URLSearchParams) => void): void {
    const next = new URLSearchParams(searchParams);
    next.set("tab", "edges");
    mutate(next);
    setSearchParams(next, { replace: true });
  }

  function handleLayerChange(nextLayer: GraphLayer | "all"): void {
    const nextVerb = resolveEdgeVerb(activeVerb, nextLayer).verb;
    setCursorState({ queryKey: `${nextVerb}|${sourceTool}|${limit}`, stack: [null] });
    updateParams((next) => {
      if (nextLayer === "all") next.delete("layer");
      else next.set("layer", nextLayer);
      next.set("verb", nextVerb);
    });
  }

  function handleVerbChange(nextVerb: string): void {
    setCursorState({ queryKey: `${nextVerb}|${sourceTool}|${limit}`, stack: [null] });
    updateParams((next) => {
      next.set("verb", nextVerb);
    });
  }

  function handleSourceToolChange(nextTool: string): void {
    setCursorState({ queryKey: `${activeVerb}|${nextTool}|${limit}`, stack: [null] });
    updateParams((next) => {
      if (nextTool) next.set("source_tool", nextTool);
      else next.delete("source_tool");
    });
  }

  function handleLimitChange(nextLimit: number): void {
    setCursorState({ queryKey: `${activeVerb}|${sourceTool}|${nextLimit}`, stack: [null] });
    updateParams((next) => {
      next.set("limit", String(nextLimit));
    });
  }

  function handleReset(): void {
    setSourceFilter("");
    setTargetFilter("");
    const defaultVerb = resolveEdgeVerb(null, "all").verb;
    setCursorState({
      queryKey: `${defaultVerb}||${RELATIONSHIP_EDGES_DEFAULT_LIMIT}`,
      stack: [null],
    });
    const next = new URLSearchParams();
    next.set("tab", "edges");
    next.set("verb", defaultVerb);
    setSearchParams(next, { replace: true });
  }

  const data = edgesRes.data;
  const sourceNeedle = sourceFilter.trim().toLowerCase();
  const targetNeedle = targetFilter.trim().toLowerCase();
  const filteredEdges = useMemo(() => {
    const rows = data?.edges ?? [];
    if (!sourceNeedle && !targetNeedle) return rows;
    return rows.filter((edge) => {
      if (
        sourceNeedle &&
        !`${edge.sourceName} ${edge.sourceId}`.toLowerCase().includes(sourceNeedle)
      ) {
        return false;
      }
      if (
        targetNeedle &&
        !`${edge.targetName} ${edge.targetId}`.toLowerCase().includes(targetNeedle)
      ) {
        return false;
      }
      return true;
    });
  }, [data, sourceNeedle, targetNeedle]);

  const hasMore = data?.hasMore === true && data.nextCursor !== null;
  const endpointFilterActive = Boolean(sourceNeedle || targetNeedle);
  const unstampedToolFilter = Boolean(sourceTool && !activeVerbMeta.carriesSourceTool);
  const limitOptions = EDGE_LIMIT_OPTIONS.includes(limit)
    ? EDGE_LIMIT_OPTIONS
    : [...EDGE_LIMIT_OPTIONS, limit].sort((a, b) => a - b);

  const summaryStatus = !data
    ? undefined
    : hasMore
      ? `Bounded keyset slice (limit ${data.limit}): more edges exist past page ${pageNumber}. Use Next to continue with the server cursor.`
      : pageNumber === 1 && data.pagination?.totalCountAccuracy === "exact"
        ? `Complete slice (${data.count} exact edge${data.count === 1 ? "" : "s"}).`
        : `End of keyset traversal on page ${pageNumber} (${data.count} edge${data.count === 1 ? "" : "s"} returned).`;

  return (
    <div className="rel-wb-body" data-testid="relationships-edges-tab">
      <div className="rel-edges-filter-bar" aria-label="Sampled edges filters">
        <label className="rel-wb-field">
          <span>Layer</span>
          <select
            aria-label="Filter verbs by layer"
            onChange={(event) => handleLayerChange(parseGraphLayer(event.target.value))}
            value={layer}
          >
            <option value="all">All layers</option>
            {GRAPH_LAYERS.map((key) => (
              <option key={key} value={key}>
                {key}
              </option>
            ))}
          </select>
        </label>

        <label className="rel-wb-field">
          <span>Verb</span>
          <select
            aria-label="Relationship verb"
            onChange={(event) => handleVerbChange(event.target.value)}
            value={activeVerb}
          >
            {availableVerbs.map((entry) => (
              <option key={entry.verb} value={entry.verb}>
                {`${entry.verb} (${entry.layer})`}
              </option>
            ))}
          </select>
        </label>

        <label className="rel-wb-field">
          <span>Source tool</span>
          <select
            aria-label="Source tool filter"
            onChange={(event) => handleSourceToolChange(event.target.value)}
            value={sourceTool}
          >
            <option value="">All tools</option>
            {CANONICAL_SOURCE_TOOLS.map((tool) => (
              <option key={tool} value={tool}>
                {tool}
              </option>
            ))}
          </select>
        </label>

        <label className="rel-wb-field">
          <span>Page size</span>
          <select
            aria-label="Edges page size"
            onChange={(event) =>
              handleLimitChange(
                parsePositiveLimit(
                  event.target.value,
                  RELATIONSHIP_EDGES_DEFAULT_LIMIT,
                  RELATIONSHIP_EDGES_MAX_LIMIT,
                ),
              )
            }
            value={String(limit)}
          >
            {limitOptions.map((size) => (
              <option key={size} value={String(size)}>
                {`${size} / page`}
              </option>
            ))}
          </select>
        </label>

        <label className="rel-wb-field">
          <span>Source endpoint (page)</span>
          <input
            aria-label="Filter source endpoint"
            onChange={(event) => setSourceFilter(event.target.value)}
            placeholder="Filter source on page…"
            type="text"
            value={sourceFilter}
          />
        </label>

        <label className="rel-wb-field">
          <span>Target endpoint (page)</span>
          <input
            aria-label="Filter target endpoint"
            onChange={(event) => setTargetFilter(event.target.value)}
            placeholder="Filter target on page…"
            type="text"
            value={targetFilter}
          />
        </label>

        <div className="rel-edges-filter-actions">
          <button className="btn ghost" onClick={handleReset} type="button">
            Reset
          </button>
        </div>
      </div>

      {unstampedToolFilter ? (
        <div className="rel-wb-notice" role="status">
          <span>
            <span className="mono">{activeVerb}</span> is an unstamped Tier-1/Tier-3 verb that does
            not carry <span className="mono">source_tool</span>; filtering by{" "}
            <span className="mono">{sourceTool}</span> short-circuits to an exact empty slice on the
            server.
          </span>
        </div>
      ) : null}

      <Panel
        className="flush"
        title={`${activeVerb} edges`}
        sub={`${activeVerbMeta.layer} · ${activeVerbMeta.evidence} · ${activeVerbMeta.detail}`}
        action={sourceTool ? <Badge tone="teal">{`source_tool: ${sourceTool}`}</Badge> : undefined}
      >
        {!client ? (
          <p className="empty">Live Eshu API connection unavailable.</p>
        ) : (
          <>
            {edgesRes.error ? (
              <div className="rel-wb-error-pad">
                <div className="rel-wb-error-bar" role="alert">
                  <span>{edgesRes.error}</span>
                  <button
                    className="btn ghost"
                    onClick={() => setRetryNonce((n) => n + 1)}
                    type="button"
                  >
                    Retry
                  </button>
                </div>
              </div>
            ) : null}

            {edgesRes.loading ? (
              <p className="inline-state" role="status">
                Loading {activeVerb} edges…
              </p>
            ) : null}

            {!edgesRes.loading && !edgesRes.error && data ? (
              <>
                {summaryStatus ? (
                  <div
                    className={`rel-wb-disclosure${hasMore ? " warn" : ""}`}
                    data-testid="relationships-edges-disclosure"
                  >
                    <span>{summaryStatus}</span>
                    {endpointFilterActive ? (
                      <span className="t-mut">
                        {` Showing ${filteredEdges.length} of ${data.edges.length} edges on this page matching endpoint filters.`}
                      </span>
                    ) : null}
                  </div>
                ) : null}

                <div className="rel-edges-table-wrap">
                  <table className="tbl rel-edges-table">
                    <thead>
                      <tr>
                        <th>Source</th>
                        <th>Target</th>
                        <th>Evidence</th>
                        <th>Source tool</th>
                        <th>Graph</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredEdges.length === 0 ? (
                        <tr>
                          <td className="empty" colSpan={5}>
                            {endpointFilterActive
                              ? "No edges on this page match the source/target endpoint filters."
                              : sourceTool
                                ? `No edges stamped by "${sourceTool}" for ${activeVerb}.`
                                : `No concrete edges recorded for ${activeVerb}.`}
                          </td>
                        </tr>
                      ) : (
                        filteredEdges.map((edge, index) => (
                          <tr
                            className="rel-edge-row"
                            key={`${edge.sourceId}-${edge.targetId}-${index}`}
                          >
                            <td>
                              <RouterSafeLink
                                className="mono rel-edge-primary rel-edge-link"
                                to={edgeEndpointHref(
                                  edge.sourceId,
                                  edge.sourceName,
                                  edge.sourceRepoId,
                                  edge.sourceFilePath,
                                )}
                              >
                                {edge.sourceName}
                              </RouterSafeLink>
                              {edge.sourceFilePath ||
                              edge.sourceLabel ||
                              (edge.sourceId && edge.sourceId !== edge.sourceName) ? (
                                <div className="mono t-mut rel-edge-sub">
                                  {[
                                    edge.sourceLabel,
                                    edge.sourceFilePath ??
                                      (edge.sourceId !== edge.sourceName ? edge.sourceId : ""),
                                  ]
                                    .filter(Boolean)
                                    .join(" · ")}
                                </div>
                              ) : null}
                            </td>
                            <td>
                              <RouterSafeLink
                                className="mono rel-edge-primary rel-edge-link"
                                to={edgeEndpointHref(
                                  edge.targetId,
                                  edge.targetName,
                                  edge.targetRepoId,
                                  edge.targetFilePath,
                                )}
                              >
                                {edge.targetName}
                              </RouterSafeLink>
                              {edge.targetFilePath ||
                              edge.targetLabel ||
                              (edge.targetId && edge.targetId !== edge.targetName) ? (
                                <div className="mono t-mut rel-edge-sub">
                                  {[
                                    edge.targetLabel,
                                    edge.targetFilePath ??
                                      (edge.targetId !== edge.targetName ? edge.targetId : ""),
                                  ]
                                    .filter(Boolean)
                                    .join(" · ")}
                                </div>
                              ) : null}
                            </td>
                            <td className="t-mut">{edge.evidence || "—"}</td>
                            <td>
                              {edge.sourceTool ? (
                                <Badge tone="teal">{edge.sourceTool}</Badge>
                              ) : (
                                <span className="t-mut">—</span>
                              )}
                            </td>
                            <td>
                              <RouterSafeLink
                                className="rel-edge-explore"
                                to={`/explorer?q=${encodeURIComponent(edge.sourceId || edge.sourceName)}`}
                              >
                                Explore →
                              </RouterSafeLink>
                            </td>
                          </tr>
                        ))
                      )}
                    </tbody>
                  </table>
                </div>

                <div className="rel-edges-legend-pad">
                  <ToolLegend />
                </div>
              </>
            ) : null}

            <div className="rel-wb-pager" aria-label="Sampled edges pagination">
              <span className="t-mut">
                {data
                  ? `Page ${pageNumber} · ${data.edges.length} edge${data.edges.length === 1 ? "" : "s"} on page (limit ${data.limit})${hasMore ? " · more available" : ""}`
                  : `Page ${pageNumber}`}
              </span>
              <div className="rel-wb-pager-actions">
                <button
                  className="btn ghost"
                  disabled={pageNumber <= 1 || edgesRes.loading}
                  onClick={() =>
                    setCursorState({
                      queryKey,
                      stack: activeStack.slice(0, -1),
                    })
                  }
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn ghost"
                  disabled={!hasMore || edgesRes.loading}
                  onClick={() => {
                    if (data?.nextCursor) {
                      setCursorState({
                        queryKey,
                        stack: [...activeStack, data.nextCursor],
                      });
                    }
                  }}
                  type="button"
                >
                  Next
                </button>
              </div>
            </div>
          </>
        )}
      </Panel>
    </div>
  );
}
