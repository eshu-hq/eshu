// pages/serviceStory/ServiceStoryLanesTab.tsx
// Tab 2 (Derived Lanes): the derive packet's nodes and edges grouped into
// delivery lanes, paged client-side over the packet the server already bounded
// at 60 nodes / 120 edges (#12802). Zero useEffect; one story + derive resource.

import { useState, type FormEvent } from "react";

import { ServiceStoryPager } from "./ServiceStoryPager";
import {
  ErrorBar,
  LoadingState,
  NextCalls,
  StateList,
  TruncationNotice,
  TruthLine,
} from "./ServiceStoryParts";
import {
  pageWindow,
  parseOffset,
  parsePageSize,
  SERVICE_STORY_DEFAULT_PAGE_SIZE,
  SERVICE_STORY_PAGE_SIZES,
  withParams,
} from "./serviceStoryTabState";
import { useServiceStoryResource } from "./useServiceStoryResource";
import type { VisualizationEdge, VisualizationNode } from "../../api/answerVisualization";
import type { EshuApiClient } from "../../api/client";
import { SERVICE_STORY_LANES, serviceStoryLaneIndex } from "../../api/serviceEvidenceGraph";
import { Badge, Panel } from "../../components/atoms";
import {
  parseAmbiguousServiceError,
  StudioAmbiguousPicker,
  type AmbiguousServiceCandidate,
} from "../../components/studio";
import "../../components/studio/studioPrimitives.css";
import { uiTruth } from "../../console/types";

export interface ServiceStoryLanesTabProps {
  readonly client?: EshuApiClient;
  readonly onRetry: () => void;
  readonly onSelectCandidate?: (candidate: AmbiguousServiceCandidate) => void;
  readonly reloadNonce: number;
  readonly searchParams: URLSearchParams;
  readonly serviceId?: string;
  readonly serviceName: string;
  readonly setSearchParams: (
    next: URLSearchParams,
    options?: { readonly replace?: boolean },
  ) => void;
}

type ListKind = "nodes" | "edges";

function laneIdOf(node: VisualizationNode): string {
  return SERVICE_STORY_LANES[serviceStoryLaneIndex(node)]?.id ?? "other";
}

export function ServiceStoryLanesTab({
  client,
  onRetry,
  onSelectCandidate,
  reloadNonce,
  searchParams,
  serviceId,
  serviceName,
  setSearchParams,
}: ServiceStoryLanesTabProps): React.JSX.Element {
  const list: ListKind = searchParams.get("list") === "edges" ? "edges" : "nodes";
  // An unknown ?lane= value falls back to "all" so a stale or hand-edited URL
  // never shows an empty table behind a filter the select cannot display.
  const lane =
    SERVICE_STORY_LANES.find((entry) => entry.id === searchParams.get("lane"))?.id ?? "all";
  const size = parsePageSize(searchParams.get("limit"));
  const offset = parseOffset(searchParams.get("offset"));
  const sig = `${list}|${lane}|${size}`;

  const [prevSig, setPrevSig] = useState(sig);
  const [draft, setDraft] = useState({ lane, list, size });
  if (prevSig !== sig) {
    setPrevSig(sig);
    setDraft({ lane, list, size });
  }

  const res = useServiceStoryResource(client, serviceName, reloadNonce, serviceId);
  const result = res.data;
  const packet = result?.packet ?? null;

  function commit(updates: Readonly<Record<string, string | null>>): void {
    setSearchParams(withParams(searchParams, updates), { replace: true });
  }

  function apply(event: FormEvent<HTMLFormElement>): void {
    event.preventDefault();
    commit({
      lane: draft.list === "nodes" && draft.lane !== "all" ? draft.lane : null,
      limit: draft.size === SERVICE_STORY_DEFAULT_PAGE_SIZE ? null : String(draft.size),
      list: draft.list === "nodes" ? null : draft.list,
      offset: null,
    });
  }

  function reset(): void {
    commit({ lane: null, limit: null, list: null, offset: null });
  }

  const nodes = packet?.supported === true ? packet.nodes : [];
  const edges = packet?.supported === true ? packet.edges : [];
  const laneCounts = SERVICE_STORY_LANES.map((entry) => ({
    ...entry,
    count: nodes.filter((node) => laneIdOf(node) === entry.id).length,
  }));
  const visibleNodes = lane === "all" ? nodes : nodes.filter((node) => laneIdOf(node) === lane);
  const total = list === "nodes" ? visibleNodes.length : edges.length;
  const win = pageWindow(total, offset, size);
  const labelById = new Map(nodes.map((node) => [node.id, node.label || node.id]));
  const hasFilters = list !== "nodes" || lane !== "all" || size !== SERVICE_STORY_DEFAULT_PAGE_SIZE;

  const ambiguousStory = parseAmbiguousServiceError(result?.storyError, serviceName);

  return (
    <div className="seg-tab-body" data-testid="service-story-lanes-tab">
      {res.error !== null ? <ErrorBar onRetry={onRetry}>{res.error}</ErrorBar> : null}
      {res.loading && result === null ? <LoadingState message="Loading derived lanes…" /> : null}
      {ambiguousStory !== null &&
      ambiguousStory.candidates.length > 0 &&
      onSelectCandidate !== undefined ? (
        <StudioAmbiguousPicker
          candidates={ambiguousStory.candidates}
          onRetry={onRetry}
          onSelect={onSelectCandidate}
          selector={ambiguousStory.selector}
          truncated={ambiguousStory.truncated}
        />
      ) : result?.storyError ? (
        <ErrorBar onRetry={onRetry}>
          {result.storyError.code}: {result.storyError.message}
        </ErrorBar>
      ) : null}
      {result !== null && result.storyError === null && packet === null ? (
        <div className="seg-state" role="status">
          <strong>No visualization packet returned.</strong>
        </div>
      ) : null}
      {packet !== null && !packet.supported ? (
        <div className="seg-state" role="status">
          <strong>No renderable subgraph for this service story.</strong>
          <StateList title="Limitations" values={packet.limitations} />
          <NextCalls calls={packet.recommendedNextCalls} />
        </div>
      ) : null}

      {packet !== null && packet.supported ? (
        <>
          <TruthLine truth={result?.truth ?? null} />
          <TruncationNotice packet={packet} />
          <div aria-label="Lane summary" className="seg-lane-summary">
            {laneCounts.map((entry) => (
              <span className="seg-lane-chip" key={entry.id}>
                {entry.label}
                <Badge tone={entry.count > 0 ? "teal" : "neutral"}>{entry.count}</Badge>
              </span>
            ))}
          </div>

          <form className="seg-filter-bar" onSubmit={apply}>
            <label className="seg-filter-field">
              <span>List</span>
              <select
                aria-label="Lane list"
                onChange={(e) =>
                  setDraft((prev) => ({
                    ...prev,
                    list: e.target.value === "edges" ? "edges" : "nodes",
                  }))
                }
                value={draft.list}
              >
                <option value="nodes">Nodes</option>
                <option value="edges">Edges</option>
              </select>
            </label>
            <label className="seg-filter-field">
              <span>Lane</span>
              <select
                aria-label="Lane filter"
                disabled={draft.list === "edges"}
                onChange={(e) => setDraft((prev) => ({ ...prev, lane: e.target.value }))}
                value={draft.lane}
              >
                <option value="all">All lanes</option>
                {SERVICE_STORY_LANES.map((entry) => (
                  <option key={entry.id} value={entry.id}>
                    {entry.label}
                  </option>
                ))}
              </select>
            </label>
            <label className="seg-filter-field">
              <span>Page size</span>
              <select
                aria-label="Lane page size"
                onChange={(e) => setDraft((prev) => ({ ...prev, size: Number(e.target.value) }))}
                value={draft.size}
              >
                {SERVICE_STORY_PAGE_SIZES.map((option) => (
                  <option key={option} value={option}>
                    {option}
                  </option>
                ))}
              </select>
            </label>
            <div className="seg-filter-actions">
              <button className="btn-ghost active" type="submit">
                Apply filters
              </button>
              {hasFilters ? (
                <button className="btn-ghost" onClick={reset} type="button">
                  Reset
                </button>
              ) : null}
            </div>
          </form>

          <Panel
            className="flush"
            sub={`Derived packet · ${packet.nodes.length} nodes · ${packet.edges.length} edges · server caps ${packet.limits.maxNodes || "n/a"} nodes / ${packet.limits.maxEdges || "n/a"} edges`}
            title={list === "nodes" ? "Lane nodes" : "Lane edges"}
          >
            <div data-testid="service-story-lanes-list">
              <div className="table-scroll">
                {list === "nodes" ? (
                  <NodeTable nodes={visibleNodes.slice(win.start, win.end)} />
                ) : (
                  <EdgeTable edges={edges.slice(win.start, win.end)} labelById={labelById} />
                )}
              </div>
              <ServiceStoryPager
                label="Derived lanes"
                onOffset={(next) => commit({ offset: next > 0 ? String(next) : null })}
                window={win}
              />
            </div>
          </Panel>
          <StateList title="Limitations" values={packet.limitations} />
        </>
      ) : null}
    </div>
  );
}

function NodeTable({ nodes }: { readonly nodes: readonly VisualizationNode[] }): React.JSX.Element {
  return (
    <table className="tbl">
      <thead>
        <tr>
          <th>Node</th>
          <th>Lane</th>
          <th>Type</th>
          <th>Role</th>
          <th>Truth</th>
        </tr>
      </thead>
      <tbody>
        {nodes.map((node) => (
          <tr key={node.id}>
            <td className="t-name">
              <span className="mono">{node.label || node.id}</span>
            </td>
            <td>{SERVICE_STORY_LANES[serviceStoryLaneIndex(node)]?.label ?? "Uncategorized"}</td>
            <td>{node.type || "—"}</td>
            <td>{node.role ? node.role.replaceAll("_", " ") : "—"}</td>
            <td>
              {node.truthLabel ? (
                <Badge tone={truthTone(node.truthLabel)}>{uiTruth(node.truthLabel)}</Badge>
              ) : (
                "—"
              )}
            </td>
          </tr>
        ))}
        {nodes.length === 0 ? (
          <tr>
            <td className="empty" colSpan={5}>
              No nodes in this lane.
            </td>
          </tr>
        ) : null}
      </tbody>
    </table>
  );
}

function EdgeTable({
  edges,
  labelById,
}: {
  readonly edges: readonly VisualizationEdge[];
  readonly labelById: ReadonlyMap<string, string>;
}): React.JSX.Element {
  return (
    <table className="tbl">
      <thead>
        <tr>
          <th>Source</th>
          <th>Relationship</th>
          <th>Target</th>
          <th>Truth</th>
        </tr>
      </thead>
      <tbody>
        {edges.map((edge) => (
          <tr key={edge.id || `${edge.source}->${edge.target}:${edge.relationship}`}>
            <td className="mono">{labelById.get(edge.source) ?? edge.source}</td>
            <td>
              <Badge tone="violet">{edge.relationship || "RELATED"}</Badge>
            </td>
            <td className="mono">{labelById.get(edge.target) ?? edge.target}</td>
            <td>
              {edge.truthLabel ? (
                <Badge tone={truthTone(edge.truthLabel)}>{uiTruth(edge.truthLabel)}</Badge>
              ) : (
                "—"
              )}
            </td>
          </tr>
        ))}
        {edges.length === 0 ? (
          <tr>
            <td className="empty" colSpan={4}>
              No edges in this packet.
            </td>
          </tr>
        ) : null}
      </tbody>
    </table>
  );
}

function truthTone(label: string): "teal" | "warn" | "violet" {
  const level = uiTruth(label);
  if (level === "exact") return "teal";
  return level === "inferred" ? "warn" : "violet";
}
