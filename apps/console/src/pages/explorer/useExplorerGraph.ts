// pages/explorer/useExplorerGraph.ts
// The Graph Explorer tab's live read (#12816). Every load is a request
// descriptor held in state; useAsyncResource keys on [client, request], so a
// newer search aborts the older one (AbortSignal) and a failed load clears the
// canvas (resetDataOnReload) instead of leaving stale rows. The seed request
// (?q=, defaultQuery, or the first catalog service) is derived during render,
// so no effect is needed to auto-load, and none to reset on a client change:
// ExplorerPage remounts this tab per client. A user request is tagged with the
// seed it was issued under; once ?q= moves (a link, Back/Forward), the tag no
// longer matches and the new seed wins, again without an effect.
import { useMemo, useState } from "react";

import { EshuApiHttpError, type EshuApiClient } from "../../api/client";
import { resolveEntity } from "../../api/entityResolution";
import { EshuEnvelopeError } from "../../api/envelope";
import {
  loadEntityGraph,
  loadEntityStoryGraph,
  resolveEntityHandle,
  type DeploymentGraphDetail,
} from "../../api/eshuGraph";
import {
  canonicalServiceIdParam,
  disambiguatingServiceIdParam,
  resolveCatalogServiceId,
} from "../../api/serviceSelector";
import {
  parseAmbiguousServiceError,
  type AmbiguousServiceCandidate,
} from "../../components/studio";
import type { ConsoleModel, GraphModel, GraphNode } from "../../console/types";
import { useAsyncResource } from "../../hooks/useAsyncResource";
import { modeForNode, repoIDForNode } from "../ExplorerGraphHelpers";

export type ExplorerMode = "direct" | "neighborhood";

export type GraphRequest =
  | {
      readonly kind: "resolve";
      readonly detail: DeploymentGraphDetail;
      // forcedMode is the operator's pinned mode; null follows the resolved kind.
      readonly forcedMode: ExplorerMode | null;
      readonly query: string;
    }
  | {
      readonly kind: "center";
      readonly detail: DeploymentGraphDetail;
      readonly node: GraphNode;
    };

export interface GraphResult {
  readonly ambiguousCandidates?: readonly AmbiguousServiceCandidate[];
  readonly ambiguousSelector?: string;
  readonly detail: DeploymentGraphDetail;
  readonly graph: GraphModel;
  readonly hint: string;
  readonly mode: ExplorerMode;
  // selected is the node to inspect once this result renders.
  readonly selected: GraphNode | undefined;
}

const CONTENT_ENTITY_PREFIX = "content-entity:";

export const NO_DIRECT_HINT = "No direct code relationships for this entity — try Neighborhood.";

export interface ExplorerGraphState {
  readonly busy: boolean;
  readonly detail: DeploymentGraphDetail;
  readonly error: string | null;
  readonly mode: ExplorerMode;
  readonly request: GraphRequest | null;
  readonly result: GraphResult | null;
  readonly center: (node: GraphNode) => void;
  readonly pickMode: (mode: ExplorerMode, query: string) => void;
  // retry re-issues the current request (same query or same centered node).
  readonly retry: () => void;
  // search issues a resolve request. nextSeed is the seed the caller is about
  // to set (?q=); it defaults to the current seed when the URL stays put.
  readonly search: (query: string, detail?: DeploymentGraphDetail, nextSeed?: string) => void;
}

interface SeededRequest {
  readonly request: GraphRequest;
  readonly seed: string;
}

export function useExplorerGraph({
  client,
  live,
  model,
  seed,
}: {
  readonly client?: EshuApiClient;
  readonly live: boolean;
  readonly model: ConsoleModel;
  readonly seed: string;
}): ExplorerGraphState {
  const [userRequest, setUserRequest] = useState<SeededRequest | null>(null);
  const [pinnedMode, setPinnedMode] = useState<ExplorerMode | null>(null);
  const [lastMode, setLastMode] = useState<ExplorerMode>("direct");

  const seedRequest = useMemo<GraphRequest | null>(
    () =>
      seed.trim() === ""
        ? null
        : { kind: "resolve", detail: "summary", forcedMode: null, query: seed },
    [seed],
  );
  const request =
    userRequest !== null && userRequest.seed === seed ? userRequest.request : seedRequest;

  const resource = useAsyncResource<GraphResult>(
    (signal) => loadGraphRequest(client, model, request, signal),
    [client, request],
    {
      enabled: live && !!client && request !== null,
      fallbackError: "Explorer data is unavailable",
      onSuccess: (value) => setLastMode(value.mode),
      resetDataOnReload: true,
    },
  );

  const requestedMode: ExplorerMode | null =
    request === null
      ? null
      : request.kind === "center"
        ? modeForNode(request.node)
        : request.forcedMode;
  const mode = resource.data?.mode ?? requestedMode ?? lastMode;

  // Each issued request is a fresh object, so even a same-name resubmit
  // changes the resource deps and re-reads (Load doubles as Retry).
  function issue(next: GraphRequest, tag: string = seed): void {
    setUserRequest({ request: next, seed: tag });
  }

  return {
    busy: resource.loading,
    detail: request?.detail ?? "summary",
    error: resource.error,
    mode,
    request,
    result: resource.data,
    center: (node) => issue({ kind: "center", detail: request?.detail ?? "summary", node }),
    pickMode: (next, query) => {
      setPinnedMode(next);
      if (query.trim() === "") return;
      issue({ kind: "resolve", detail: request?.detail ?? "summary", forcedMode: next, query });
    },
    retry: () => {
      if (request !== null) issue({ ...request });
    },
    search: (query, detail, nextSeed) => {
      // A deployment-detail toggle always reads the Neighborhood story.
      const forcedMode = detail === undefined ? pinnedMode : "neighborhood";
      issue(
        {
          kind: "resolve",
          detail: detail ?? request?.detail ?? "summary",
          forcedMode,
          query,
        },
        nextSeed ?? seed,
      );
    },
  };
}

async function loadGraphRequest(
  client: EshuApiClient | undefined,
  model: ConsoleModel,
  request: GraphRequest | null,
  signal: AbortSignal,
): Promise<GraphResult> {
  if (!client || request === null) throw new Error("Explorer data is unavailable");
  if (request.kind === "center") {
    const node = request.node;
    const mode = modeForNode(node);
    const handle = node.id.trim() !== "" ? node.id : node.label;
    const graph =
      mode === "neighborhood"
        ? await loadEntityStoryGraph(client, handle, repoIDForNode(node), request.detail, signal)
        : await loadEntityGraph(client, handle, signal);
    return {
      detail: request.detail,
      graph,
      hint: mode === "direct" && graph.edges.length === 0 ? NO_DIRECT_HINT : "",
      mode,
      selected: graph.nodes.find((n) => n.hero) ?? node,
    };
  }
  // Resolve the typed name to a canonical entity and kind first. Unless the
  // operator pinned a mode, follow the kind-recommended mode so a
  // service/infra search lands on Neighborhood instead of Direct's code-only
  // relationships (#1725).
  const resolved = await resolveEntityHandle(
    client,
    resolverInputForModel(model, request.query),
    signal,
  );
  if (resolved.id === "") {
    return {
      detail: request.detail,
      graph: { nodes: [], edges: [] },
      hint: `No indexed entity matched "${request.query}".`,
      mode: request.forcedMode ?? resolved.mode,
      selected: undefined,
    };
  }
  const mode = request.forcedMode ?? resolved.mode;
  // A content entity keeps its canonical id for the direct read: re-resolving
  // a shared name (one symbol defined in many files) would land on whichever
  // definition ranks first, not the one that was resolved.
  const directHandle = resolved.id.startsWith(CONTENT_ENTITY_PREFIX) ? resolved.id : resolved.name;
  const explicitServiceId = disambiguatingServiceIdParam(request.query) ?? undefined;
  const catalogServiceId =
    explicitServiceId ??
    resolveCatalogServiceId(model.services, request.query) ??
    resolveCatalogServiceId(model.services, resolved.name) ??
    canonicalServiceIdParam(resolved.id) ??
    undefined;
  let graph: GraphModel;
  try {
    graph =
      mode === "neighborhood"
        ? await loadEntityStoryGraph(
            client,
            resolved.name,
            resolved.repoId,
            request.detail,
            signal,
            catalogServiceId,
          )
        : await loadEntityGraph(client, directHandle, signal);
  } catch (error) {
    if (isAmbiguousExplorerError(error)) {
      const candidates = await resolveExplorerAmbiguousCandidates(
        client,
        model,
        request.query,
        error,
        signal,
      );
      if (candidates.length > 0) {
        return {
          ambiguousCandidates: candidates,
          ambiguousSelector: request.query.trim(),
          detail: request.detail,
          graph: { nodes: [], edges: [] },
          hint: "",
          mode,
          selected: undefined,
        };
      }
    }
    throw error;
  }
  return {
    detail: request.detail,
    graph,
    hint: mode === "direct" && graph.edges.length === 0 ? NO_DIRECT_HINT : "",
    mode,
    selected: graph.nodes.find((n) => n.hero),
  };
}

function isAmbiguousExplorerError(error: unknown): boolean {
  if (error instanceof EshuApiHttpError) {
    return error.status === 409 || error.error?.code === "ambiguous";
  }
  if (error instanceof EshuEnvelopeError) {
    return error.error.code === "ambiguous";
  }
  return false;
}

async function resolveExplorerAmbiguousCandidates(
  client: EshuApiClient,
  model: ConsoleModel,
  query: string,
  error: unknown,
  signal: AbortSignal,
): Promise<readonly AmbiguousServiceCandidate[]> {
  const envelopeErr =
    error instanceof EshuApiHttpError
      ? error.error
      : error instanceof EshuEnvelopeError
        ? error.error
        : null;
  const parsed = parseAmbiguousServiceError(envelopeErr, query);
  if (parsed !== null && parsed.candidates.length > 0) {
    return parsed.candidates;
  }
  const byId = new Map<string, AmbiguousServiceCandidate>();
  const needle = query.trim().toLowerCase();
  for (const svc of model.services) {
    if (svc.name.toLowerCase() === needle || svc.id.toLowerCase() === needle) {
      byId.set(svc.id, {
        environment: svc.environments[0] ?? "",
        kind: svc.kind,
        legacyId: false,
        repoId: svc.repoId ?? "",
        repoName: svc.repo,
        serviceId: svc.id,
        serviceName: svc.name,
      });
    }
  }
  if (byId.size >= 2) return [...byId.values()];
  try {
    const resolved = await resolveEntity({ client, limit: 10, name: query, signal });
    for (const candidate of resolved.candidates) {
      const id = candidate.id.trim();
      if (id === "" || byId.has(id)) continue;
      byId.set(id, {
        environment: "",
        kind: candidate.type || "workload",
        legacyId: false,
        repoId: candidate.repoId ?? "",
        repoName: candidate.repoName ?? "",
        serviceId: id,
        serviceName: candidate.name || id,
      });
    }
  } catch {
    /* keep any catalog matches already gathered */
  }
  return [...byId.values()];
}

// resolverInputForModel routes a catalog service name through the bounded
// workload resolver (workload:<name>) so it never fans out name-first.
export function resolverInputForModel(model: ConsoleModel, query: string): string {
  const needle = query.trim().toLowerCase();
  if (needle === "" || needle.startsWith("workload:")) return query;
  const service = model.services.find(
    (row) => row.id.toLowerCase() === needle || row.name.toLowerCase() === needle,
  );
  return service ? `workload:${service.name}` : query;
}
