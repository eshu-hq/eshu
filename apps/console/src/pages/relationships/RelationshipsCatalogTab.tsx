// pages/relationships/RelationshipsCatalogTab.tsx
// Tab 1 (default): Zero-useEffect Relationship Catalog workbench over
// POST /api/v0/relationships/catalog (limit/offset paginated) with inline
// concrete-edge preview over POST /api/v0/relationships/edges (#12817).

import { useMemo, useState } from "react";

import { RelationshipsEdgePreviewPanel } from "./RelationshipsEdgePreviewPanel";
import { SourceToolBreakdown, ToolFilter } from "./RelationshipsShared";
import {
  parseGraphLayer,
  parseNonNegativeOffset,
  parsePositiveLimit,
} from "./relationshipsTabState";
import type { EshuApiClient } from "../../api/client";
import {
  loadRelationshipEdgesPage,
  loadRelationshipsCatalog,
  RELATIONSHIPS_CATALOG_DEFAULT_LIMIT,
  RELATIONSHIPS_CATALOG_MAX_LIMIT,
  RELATIONSHIPS_CATALOG_MAX_OFFSET,
  type RelationshipVerbTile,
} from "../../api/relationshipsCatalog";
import { GRAPH_LAYERS } from "../../api/relationshipVocabulary";
import { Panel } from "../../components/atoms";
import { StudioBentoStrip } from "../../components/studio";
import type { ConsoleModel, GraphLayer } from "../../console/types";
import { LAYER_COLOR, fmt } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";

const CATALOG_LIMIT_OPTIONS: readonly number[] = [10, 25, 50, 100, 200];

export interface RelationshipsCatalogTabProps {
  readonly client?: EshuApiClient;
  readonly model: ConsoleModel;
  readonly searchParams: URLSearchParams;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
  readonly onOpenSampledEdges: (
    verb: string,
    sourceTool: string,
    layer: GraphLayer | "all",
  ) => void;
}

export function RelationshipsCatalogTab({
  client,
  model,
  searchParams,
  setSearchParams,
  onOpenSampledEdges,
}: RelationshipsCatalogTabProps): React.JSX.Element {
  const hasExplicitCatalogPaging = searchParams.has("limit") || searchParams.has("offset");
  const catalogLimit = parsePositiveLimit(
    searchParams.get("limit"),
    RELATIONSHIPS_CATALOG_DEFAULT_LIMIT,
    RELATIONSHIPS_CATALOG_MAX_LIMIT,
  );
  const catalogOffset = parseNonNegativeOffset(
    searchParams.get("offset"),
    RELATIONSHIPS_CATALOG_MAX_OFFSET,
  );
  const layer = parseGraphLayer(searchParams.get("layer"));
  const sourceTool = (searchParams.get("source_tool") ?? "").trim();
  const selectedVerb = (searchParams.get("verb") ?? "").trim() || null;

  const [searchQuery, setSearchQuery] = useState("");
  const [catalogRetryNonce, setCatalogRetryNonce] = useState(0);
  const [edgeRetryNonce, setEdgeRetryNonce] = useState(0);

  const edgeQueryKey = `${selectedVerb ?? ""}|${sourceTool}`;
  const [edgeCursorState, setEdgeCursorState] = useState<{
    readonly queryKey: string;
    readonly stack: readonly (string | null)[];
  }>({ queryKey: edgeQueryKey, stack: [null] });

  const activeEdgeStack =
    edgeCursorState.queryKey === edgeQueryKey ? edgeCursorState.stack : [null];
  const activeEdgeCursor = activeEdgeStack[activeEdgeStack.length - 1] ?? undefined;
  const edgePageNumber = activeEdgeStack.length;

  const catalogRes = useAsyncResource(
    (signal) => {
      if (!client) return Promise.reject(new Error("API client unavailable."));
      const params = hasExplicitCatalogPaging ? { limit: catalogLimit, offset: catalogOffset } : {};
      return loadRelationshipsCatalog(client, params, { signal });
    },
    [client, hasExplicitCatalogPaging, catalogLimit, catalogOffset, catalogRetryNonce],
    {
      enabled: Boolean(client),
      fallbackError: "failed to load relationships",
      initialLoading: Boolean(client),
      resetDataOnReload: true,
    },
  );

  const edgesRes = useAsyncResource(
    (signal) => {
      if (!client || !selectedVerb) {
        return Promise.reject(new Error("Select a verb to load edges."));
      }
      return loadRelationshipEdgesPage(
        client,
        {
          verb: selectedVerb,
          limit: 50,
          sourceTool: sourceTool || undefined,
          cursor: activeEdgeCursor,
        },
        { signal },
      );
    },
    [client, selectedVerb, sourceTool, activeEdgeCursor, edgeRetryNonce],
    {
      enabled: Boolean(client && selectedVerb),
      fallbackError: "failed to load edges",
      initialLoading: Boolean(client && selectedVerb),
      resetDataOnReload: true,
    },
  );

  // Fallback snapshot verbs only when rendered standalone without an API client.
  const snapshotVerbs = useMemo<readonly RelationshipVerbTile[]>(
    () =>
      model.relationships.map((row) => ({
        verb: row.verb,
        layer: row.layer,
        count: row.count,
        evidence: row.detail,
        detail: row.detail,
      })),
    [model.relationships],
  );

  const catalogData = catalogRes.data;
  const verbs = useMemo<readonly RelationshipVerbTile[]>(
    () => (client ? (catalogData?.verbs ?? []) : snapshotVerbs),
    [client, catalogData, snapshotVerbs],
  );
  const totalEdges =
    catalogData !== null
      ? catalogData.totalEdges
      : verbs.reduce((sum, verb) => sum + verb.count, 0);
  const totalVerbCount = catalogData !== null ? catalogData.verbCount : verbs.length;
  const layerCount =
    catalogData !== null ? catalogData.layerCount : new Set(verbs.map((verb) => verb.layer)).size;

  const layerCounts = useMemo(() => {
    const counts = new Map<GraphLayer, number>();
    for (const verb of verbs) counts.set(verb.layer, (counts.get(verb.layer) ?? 0) + 1);
    return counts;
  }, [verbs]);

  const needle = searchQuery.trim().toLowerCase();
  const visibleVerbs = useMemo(
    () =>
      verbs.filter((verb) => {
        if (layer !== "all" && verb.layer !== layer) return false;
        if (!needle) return true;
        return `${verb.verb} ${verb.layer} ${verb.evidence} ${verb.detail}`
          .toLowerCase()
          .includes(needle);
      }),
    [verbs, layer, needle],
  );

  const availableTools = useMemo<readonly string[]>(() => {
    const seen = new Set<string>();
    for (const verb of verbs) {
      if (verb.sourceTools) {
        for (const tool of Object.keys(verb.sourceTools)) seen.add(tool);
      }
    }
    return Array.from(seen).sort();
  }, [verbs]);

  function updateParams(mutate: (next: URLSearchParams) => void): void {
    const next = new URLSearchParams(searchParams);
    mutate(next);
    setSearchParams(next, { replace: true });
  }

  function applyLayer(nextLayer: GraphLayer | "all"): void {
    updateParams((next) => {
      if (nextLayer === "all") next.delete("layer");
      else next.set("layer", nextLayer);
    });
  }

  function applyToolFilter(tool: string): void {
    updateParams((next) => {
      if (tool) next.set("source_tool", tool);
      else next.delete("source_tool");
    });
  }

  function selectVerb(verb: string): void {
    setEdgeCursorState({ queryKey: `${verb}|${sourceTool}`, stack: [null] });
    updateParams((next) => {
      next.set("verb", verb);
    });
  }

  function commitCatalogPaging(nextLimit: number, nextOffset: number): void {
    updateParams((next) => {
      next.set("limit", String(nextLimit));
      if (nextOffset > 0) next.set("offset", String(nextOffset));
      else next.delete("offset");
    });
  }

  const catalogPageNumber = Math.floor(catalogOffset / catalogLimit) + 1;
  const catalogHasMore = catalogData?.truncated === true && catalogData.nextOffset !== null;
  const showCatalogPager = Boolean(
    client && (hasExplicitCatalogPaging || catalogHasMore || catalogOffset > 0),
  );
  const catalogLimitOptions = CATALOG_LIMIT_OPTIONS.includes(catalogLimit)
    ? CATALOG_LIMIT_OPTIONS
    : [...CATALOG_LIMIT_OPTIONS, catalogLimit].sort((a, b) => a - b);

  const catalogLoading = Boolean(client) && catalogRes.loading && catalogData === null;
  const catalogFailed = Boolean(client) && catalogRes.error !== null && catalogData === null;
  const hideCatalogCounts = catalogLoading || catalogFailed;
  const catalogPendingSub = catalogFailed ? "failed to load" : "loading";

  return (
    <div className="rel-wb-body" data-testid="relationships-catalog-tab">
      <StudioBentoStrip
        ariaLabel="Relationships catalog posture"
        tiles={[
          {
            id: "relationships",
            kicker: "Relationships",
            sub: hideCatalogCounts ? catalogPendingSub : "typed edges observed",
            tone: "teal",
            value: hideCatalogCounts ? "—" : fmt(totalEdges),
          },
          {
            id: "typed-verbs",
            kicker: "Typed verbs",
            sub: hideCatalogCounts
              ? catalogPendingSub
              : catalogData?.truncated
                ? `${verbs.length} of ${totalVerbCount} on page`
                : "relationship types",
            tone: "ember",
            value: hideCatalogCounts ? "—" : totalVerbCount,
          },
          {
            id: "layers",
            kicker: "Layers",
            sub: hideCatalogCounts ? catalogPendingSub : GRAPH_LAYERS.join(" · "),
            tone: "violet",
            value: hideCatalogCounts ? "—" : layerCount,
          },
          {
            id: "nodes",
            kicker: "Nodes",
            sub: "repositories",
            tone: "teal",
            value: fmt(model.runtime.repositories),
          },
        ]}
      />

      {catalogRes.error ? (
        <div className="prov-banner warn rel-wb-error-bar" role="alert">
          <span>Relationships unavailable: {catalogRes.error}</span>
          <button
            className="btn ghost"
            onClick={() => setCatalogRetryNonce((n) => n + 1)}
            type="button"
          >
            Retry
          </button>
        </div>
      ) : null}

      <div className="rel-catalog-controls">
        <div className="explorer-filters rel-layer-filter">
          <button
            className={`layer-toggle ${layer === "all" ? "on" : "off"}`}
            onClick={() => applyLayer("all")}
            type="button"
          >
            <span>All</span>
            <strong className="rel-layer-count">{verbs.length}</strong>
          </button>
          {GRAPH_LAYERS.map((key) => (
            <button
              key={key}
              className={`layer-toggle ${layer === key ? "on" : "off"}`}
              style={{ "--lc": LAYER_COLOR[key] } as React.CSSProperties}
              onClick={() => applyLayer(key)}
              type="button"
            >
              <i style={{ background: LAYER_COLOR[key] }} />
              <span style={{ textTransform: "capitalize" }}>{key}</span>
              <strong className="rel-layer-count">{layerCounts.get(key) ?? 0}</strong>
            </button>
          ))}
        </div>

        <div className="rel-catalog-search-row">
          <div className="searchbox rel-verb-search">
            <input
              aria-label="Filter relationship verbs"
              onChange={(event) => setSearchQuery(event.target.value)}
              placeholder="Filter verbs, evidence, or detail…"
              type="search"
              value={searchQuery}
            />
          </div>
          {client ? (
            <select
              aria-label="Catalog page size"
              className="rel-select-compact"
              onChange={(event) =>
                commitCatalogPaging(
                  parsePositiveLimit(
                    event.target.value,
                    RELATIONSHIPS_CATALOG_DEFAULT_LIMIT,
                    RELATIONSHIPS_CATALOG_MAX_LIMIT,
                  ),
                  0,
                )
              }
              value={String(catalogLimit)}
            >
              {catalogLimitOptions.map((size) => (
                <option key={size} value={String(size)}>
                  {`${size} verbs / page`}
                </option>
              ))}
            </select>
          ) : null}
        </div>
      </div>

      {availableTools.length > 0 || Boolean(sourceTool) ? (
        <ToolFilter available={availableTools} selected={sourceTool} onChange={applyToolFilter} />
      ) : null}

      <div className="rel-layout">
        <Panel
          title="Verb catalog"
          sub={
            catalogRes.loading
              ? "Loading…"
              : catalogData?.truncated
                ? `showing ${visibleVerbs.length} of ${totalVerbCount} relationship types (page ${catalogPageNumber})`
                : `${visibleVerbs.length} relationship types`
          }
        >
          {catalogRes.loading ? (
            <p className="empty" role="status">
              Loading verb catalog…
            </p>
          ) : visibleVerbs.length === 0 ? (
            <p className="empty">
              {catalogRes.error
                ? "Verb catalog could not be loaded."
                : needle
                  ? `No relationship verbs match "${searchQuery.trim()}".`
                  : "No relationship verbs for this layer."}
            </p>
          ) : (
            <ul className="rel-verb-list">
              {visibleVerbs.map((verb) => (
                <li key={verb.verb}>
                  <button
                    className={`rel-verb-row${selectedVerb === verb.verb ? " active" : ""}`}
                    onClick={() => selectVerb(verb.verb)}
                    type="button"
                  >
                    <span className="rel-verb-name">
                      <i style={{ background: LAYER_COLOR[verb.layer] }} />
                      <span className="mono">{verb.verb}</span>
                    </span>
                    <span className="rel-verb-meta">
                      <span className="rel-verb-layer" style={{ color: LAYER_COLOR[verb.layer] }}>
                        {verb.layer}
                      </span>
                      <strong>{fmt(verb.count)} edges</strong>
                      <span className="t-mut">{verb.evidence}</span>
                    </span>
                  </button>
                  {verb.sourceTools ? <SourceToolBreakdown tools={verb.sourceTools} /> : null}
                </li>
              ))}
            </ul>
          )}

          {showCatalogPager ? (
            <div className="rel-wb-pager" aria-label="Catalog pagination">
              <span className="t-mut">
                {`Page ${catalogPageNumber} · offset ${catalogOffset} · ${verbs.length} of ${totalVerbCount} verbs${catalogHasMore ? " (more available)" : ""}`}
              </span>
              <div className="rel-wb-pager-actions">
                <button
                  className="btn ghost"
                  disabled={catalogOffset <= 0 || catalogRes.loading}
                  onClick={() =>
                    commitCatalogPaging(catalogLimit, Math.max(0, catalogOffset - catalogLimit))
                  }
                  type="button"
                >
                  Previous
                </button>
                <button
                  className="btn ghost"
                  disabled={!catalogHasMore || catalogRes.loading}
                  onClick={() => {
                    if (catalogData?.nextOffset !== null && catalogData?.nextOffset !== undefined) {
                      commitCatalogPaging(catalogLimit, catalogData.nextOffset);
                    }
                  }}
                  type="button"
                >
                  Next
                </button>
              </div>
            </div>
          ) : null}
        </Panel>

        <RelationshipsEdgePreviewPanel
          client={client}
          edgePageNumber={edgePageNumber}
          edgesRes={edgesRes}
          onNext={(nextCursor) =>
            setEdgeCursorState({
              queryKey: edgeQueryKey,
              stack: [...activeEdgeStack, nextCursor],
            })
          }
          onOpenSampledEdges={() => {
            if (selectedVerb) onOpenSampledEdges(selectedVerb, sourceTool, layer);
          }}
          onPrevious={() =>
            setEdgeCursorState({
              queryKey: edgeQueryKey,
              stack: activeEdgeStack.slice(0, -1),
            })
          }
          onRetry={() => setEdgeRetryNonce((n) => n + 1)}
          selectedVerb={selectedVerb}
          sourceTool={sourceTool}
        />
      </div>
    </div>
  );
}
