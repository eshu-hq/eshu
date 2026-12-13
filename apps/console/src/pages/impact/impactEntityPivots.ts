// pages/impact/impactEntityPivots.ts
// Honest pivots for impact entities (#12722). A graph node's `kind` alone is
// not proof of what it is: the change-surface mapper falls back to "service"
// for any label it does not recognize. Pivots therefore come from an evidence
// index built from the loaded sections (explicit labels, blast rows, trace
// identities), and a link is offered only when the IDs it needs exist.
import type { ChangeSurfaceImpactNode } from "../../api/changeSurface";
import type { ImpactReview, ImpactTargetKind } from "../../api/impactReviewTypes";
import type { GraphNode } from "../../console/types";

export interface ImpactEntityFacts {
  readonly kind: ImpactTargetKind | null;
  readonly name: string;
  readonly repoId?: string;
}

export interface ImpactEntityLinks {
  readonly explorer: string;
  readonly investigate?: string;
  readonly repositorySource?: string;
  readonly serviceStory?: string;
}

const PIVOT_PRESERVED_KEYS = [
  "environment",
  "depth",
  "limit",
  "scope_id",
  "generation_id",
  "repository_id",
  "repo_id",
] as const;

/** Indexes every entity the loaded sections identify, keyed by graph node id. */
export function impactEntityIndex(review: ImpactReview): ReadonlyMap<string, ImpactEntityFacts> {
  const index = new Map<string, ImpactEntityFacts>();
  const add = (id: string | undefined, facts: ImpactEntityFacts): void => {
    if (id === undefined || id.trim().length === 0 || index.has(id)) return;
    index.set(id, facts);
  };
  if (review.changeSurface.status === "ready") {
    const investigation = review.changeSurface.data;
    const selected = investigation.resolution.selected;
    if (selected !== undefined) add(selected.id, impactNodeFacts(selected));
    for (const node of [...investigation.directImpact, ...investigation.transitiveImpact]) {
      add(node.id || node.name, impactNodeFacts(node));
    }
  }
  if (review.blast.status === "ready") {
    const blast = review.blast.data;
    if (blast.targetType === "repository")
      add(blast.target, { kind: "repository", name: blast.target });
    for (const entity of blast.affected) {
      add(entity.repoId ?? entity.repo, {
        kind: "repository",
        name: entity.repo,
        repoId: entity.repoId,
      });
    }
  }
  if (review.deploymentTrace.status === "ready") {
    const trace = review.deploymentTrace.data;
    if (trace.serviceName.length > 0) {
      add(trace.workloadId, { kind: "workload", name: trace.serviceName });
    }
    add(trace.repoId, {
      kind: "repository",
      name: trace.repoName || trace.repoId,
      repoId: trace.repoId,
    });
    for (const source of trace.deploymentSources) {
      if (source.id?.startsWith("repository:") === true) {
        add(source.id, { kind: "repository", name: source.name, repoId: source.id });
      }
    }
    for (const resource of trace.cloudResources) {
      add(resource.id, { kind: "resource", name: resource.name });
    }
  }
  return index;
}

/** Facts for a change-surface node, from its explicit graph labels only. */
export function impactNodeFacts(node: ChangeSurfaceImpactNode): ImpactEntityFacts {
  return {
    kind: kindFromLabels(node.labels),
    name: node.name,
    repoId: node.repoId.length > 0 ? node.repoId : undefined,
  };
}

/** Builds the links the inspector may offer for one selected node. */
export function impactEntityLinks(
  node: GraphNode,
  facts: ImpactEntityFacts | undefined,
  current: URLSearchParams,
): ImpactEntityLinks {
  const repoId = facts?.repoId ?? (node.id.startsWith("repository:") ? node.id : undefined);
  const isRepository = facts?.kind === "repository" || node.id.startsWith("repository:");
  const pivot = pivotTarget(node, facts);
  return {
    explorer: `/explorer?q=${encodeURIComponent(node.id)}`,
    investigate:
      pivot === undefined ? undefined : impactPivotHref(pivot.kind, pivot.target, current),
    repositorySource:
      isRepository && repoId !== undefined ? repositorySourceHref(repoId) : undefined,
    serviceStory:
      facts?.kind === "service" || facts?.kind === "workload"
        ? `/service-story/${encodeURIComponent(facts.name)}`
        : undefined,
  };
}

/** /impact deep link for a new target, keeping environment, bounds, and packet. */
export function impactPivotHref(
  kind: ImpactTargetKind,
  target: string,
  current: URLSearchParams,
): string {
  const next = new URLSearchParams({ kind, target });
  for (const key of PIVOT_PRESERVED_KEYS) {
    const value = current.get(key);
    if (value !== null) next.set(key, value);
  }
  return `/impact?${next.toString()}`;
}

export function repositorySourceHref(repoId: string, path?: string): string {
  const base = `/repositories/${encodeURIComponent(repoId)}/source`;
  return path === undefined || path.length === 0
    ? base
    : `${base}?path=${encodeURIComponent(path)}`;
}

function pivotTarget(
  node: GraphNode,
  facts: ImpactEntityFacts | undefined,
): { readonly kind: ImpactTargetKind; readonly target: string } | undefined {
  const kind = facts?.kind ?? kindFromGraphNode(node);
  if (kind === null) return undefined;
  if (kind === "resource") {
    return node.id.length > 0 ? { kind, target: node.id } : undefined;
  }
  // Blast radius matches repositories by name and the change-surface workload
  // ladder accepts bare names, so name pivots stay valid for both routes.
  const name = facts?.name ?? node.label;
  return name.trim().length > 0 ? { kind, target: name.trim() } : undefined;
}

// kindFromGraphNode trusts only node kinds the graph mappers set from
// canonical evidence; "service" is excluded because it is the label fallback.
function kindFromGraphNode(node: GraphNode): ImpactTargetKind | null {
  if (node.kind === "repo" && node.id.startsWith("repository:")) return "repository";
  if (node.kind === "workload" && node.id.startsWith("workload:")) return "workload";
  if (node.kind === "aws" || node.kind === "datastore") return "resource";
  return null;
}

function kindFromLabels(labels: readonly string[]): ImpactTargetKind | null {
  const normalized = labels.map((label) => label.toLowerCase());
  if (normalized.includes("repository")) return "repository";
  if (normalized.includes("workload")) return "workload";
  if (normalized.includes("service")) return "service";
  if (normalized.some((label) => label === "cloudresource" || label === "resource")) {
    return "resource";
  }
  return null;
}
