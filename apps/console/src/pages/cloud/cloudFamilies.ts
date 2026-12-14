// pages/cloud/cloudFamilies.ts
// Pure presentation helpers for the Cloud workbench: resource families derived
// from resource_type, per-page account rollups, origin badge tones, and the
// Account -> Region -> Family -> Resource layered graph for one bounded page.
// Families are a console-side grouping, never a server field, so anything
// built from them is labeled as derived.
import type { CloudResourceRow } from "../../api/cloudResources";
import type { GraphEdge, GraphModel, GraphNode } from "../../console/types";

export interface CloudFamily {
  readonly key: string;
  readonly label: string;
  readonly color: string;
  readonly count: number;
}

export interface AccountRollup {
  readonly id: string;
  readonly provider: string;
  readonly region: string;
  readonly count: number;
}

export function familyForType(resourceType: string): CloudFamily {
  const type = resourceType.toLowerCase();
  if (type.includes("iam") || type.includes("role") || type.includes("policy"))
    return { key: "identity", label: "Identity & access", color: "#ff9d2e", count: 0 };
  if (
    type.includes("s3") ||
    type.includes("rds") ||
    type.includes("dynamo") ||
    type.includes("elasticache") ||
    type.includes("opensearch")
  )
    return { key: "storage", label: "Storage", color: "#f59e0b", count: 0 };
  if (
    type.includes("vpc") ||
    type.includes("subnet") ||
    type.includes("security_group") ||
    type.includes("gateway") ||
    type.includes("route") ||
    type.includes("_lb")
  )
    return { key: "network", label: "Network", color: "#4f8cff", count: 0 };
  if (
    type.includes("eks") ||
    type.includes("ecs") ||
    type.includes("lambda") ||
    type.includes("apigateway")
  )
    return { key: "compute", label: "Compute & runtime", color: "#14b8a6", count: 0 };
  if (
    type.includes("cloudwatch") ||
    type.includes("grafana") ||
    type.includes("log") ||
    type.includes("alarm")
  )
    return { key: "observability", label: "Observability", color: "#22c55e", count: 0 };
  return { key: "other", label: "Other", color: "#8b5cf6", count: 0 };
}

export function familyFor(row: CloudResourceRow): CloudFamily {
  return familyForType(row.resourceType);
}

// familyRollups groups weighted resource types into families, largest first.
export function familyRollups(
  types: readonly { readonly resourceType: string; readonly count: number }[],
): readonly CloudFamily[] {
  const counts = new Map<string, CloudFamily>();
  for (const entry of types) {
    const family = familyForType(entry.resourceType);
    counts.set(family.key, {
      ...family,
      count: (counts.get(family.key)?.count ?? 0) + entry.count,
    });
  }
  return [...counts.values()].sort((a, b) => b.count - a.count || a.label.localeCompare(b.label));
}

export function rowFamilyRollups(rows: readonly CloudResourceRow[]): readonly CloudFamily[] {
  return familyRollups(rows.map((row) => ({ resourceType: row.resourceType, count: 1 })));
}

export function accountRollups(rows: readonly CloudResourceRow[]): readonly AccountRollup[] {
  const accounts = new Map<string, AccountRollup>();
  for (const row of rows) {
    const id = row.accountId || "unknown";
    const current = accounts.get(id);
    accounts.set(id, {
      id,
      provider: current?.provider || row.provider,
      region: current?.region || row.region,
      count: (current?.count ?? 0) + 1,
    });
  }
  return [...accounts.values()].sort((a, b) => b.count - a.count || a.id.localeCompare(b.id));
}

export function distinctCount(
  rows: readonly CloudResourceRow[],
  key: (row: CloudResourceRow) => string,
): number {
  return new Set(rows.map((row) => key(row) || "unknown")).size;
}

export type OriginTone = "teal" | "violet" | "ember" | "neutral";

export function originTone(origin: string): OriginTone {
  if (origin === "declared") return "teal";
  if (origin === "applied") return "violet";
  if (origin === "observed") return "ember";
  return "neutral";
}

export interface CloudIacClassification {
  readonly shortLabel: string;
  readonly label: string;
  readonly tone: "teal" | "warn" | "violet" | "neutral" | "ember";
}

// classifyCloudIacManagement derives one consistent IaC management status used
// by both the Cloud table and the Cloud resource inspector.
export function classifyCloudIacManagement(row: CloudResourceRow): CloudIacClassification {
  const origin = row.managementOrigin.trim().toLowerCase();
  const managedBy = (
    row.attributes.managed_by ??
    row.attributes.iac_tool ??
    row.attributes.controller ??
    ""
  )
    .trim()
    .toLowerCase();
  if (managedBy.includes("crossplane") || origin.includes("crossplane")) {
    return { shortLabel: "Crossplane", label: "Managed by Crossplane", tone: "teal" };
  }
  if (managedBy.includes("kubernetes") || managedBy.includes("k8s") || origin.includes("k8s")) {
    return { shortLabel: "Kubernetes", label: "Managed by Kubernetes", tone: "teal" };
  }
  if (managedBy.includes("terragrunt") || origin.includes("terragrunt")) {
    return { shortLabel: "Terragrunt", label: "Managed by Terragrunt", tone: "teal" };
  }
  if (row.terraformStateAddress || origin === "applied" || origin.includes("terraform")) {
    return { shortLabel: "Terraform", label: "Managed by Terraform", tone: "teal" };
  }
  if (origin === "declared" || row.owningRepoId) {
    return { shortLabel: "Declared IaC", label: "Declared in IaC", tone: "violet" };
  }
  if (origin === "observed") {
    return { shortLabel: "Unmanaged", label: "Unmanaged (No IaC observed)", tone: "warn" };
  }
  return {
    shortLabel: row.managementOrigin || "Unknown",
    label: row.managementOrigin ? `Origin: ${row.managementOrigin}` : "Unknown IaC status",
    tone: originTone(row.managementOrigin),
  };
}

// repoLabel shows a repository id without its "repository:" prefix.
export function repoLabel(repoId: string): string {
  return repoId.startsWith("repository:") ? repoId.slice("repository:".length) : repoId;
}

export function repoSourcePath(repoId: string): string {
  return `/repositories/${encodeURIComponent(repoId)}/source`;
}

export function explorerPath(id: string): string {
  return `/explorer?q=${encodeURIComponent(id)}`;
}

function kindForFamily(family: CloudFamily): string {
  if (family.key === "storage") return "datastore";
  if (family.key === "network") return "workload";
  if (family.key === "compute") return "service";
  return "aws";
}

// cloudNetworkGraph lays out one account's resources from the current page.
export function cloudNetworkGraph(
  rows: readonly CloudResourceRow[],
  accountId: string,
): GraphModel {
  const scoped = rows.filter((row) => (row.accountId || "unknown") === accountId);
  if (accountId === "" || scoped.length === 0) return { nodes: [], edges: [] };
  const nodes = new Map<string, GraphNode>();
  const edges: GraphEdge[] = [];
  const accountNode = `account:${accountId}`;
  nodes.set(accountNode, {
    id: accountNode,
    label: accountId,
    kind: "aws",
    sub: "account",
    col: 0,
    hero: true,
  });
  const linked = new Set<string>();
  const link = (edge: GraphEdge): void => {
    const key = `${edge.s}\u0000${edge.t}`;
    if (linked.has(key)) return;
    linked.add(key);
    edges.push(edge);
  };
  for (const row of scoped) {
    const regionId = `region:${row.region || "unknown"}`;
    const family = familyFor(row);
    const familyId = `family:${row.region || "unknown"}:${family.key}`;
    nodes.set(regionId, {
      id: regionId,
      label: row.region || "unknown",
      kind: "env",
      sub: row.provider || "provider",
      col: 1,
    });
    nodes.set(familyId, {
      id: familyId,
      label: family.label,
      kind: kindForFamily(family),
      sub: "resource family",
      col: 2,
    });
    nodes.set(row.id, {
      id: row.id,
      label: row.name || row.resourceType || row.id,
      kind: kindForFamily(family),
      sub: row.resourceType,
      col: 3,
    });
    link({ s: accountNode, t: regionId, verb: "CONTAINS", layer: "infra" });
    link({ s: regionId, t: familyId, verb: "GROUPS", layer: "infra" });
    link({ s: familyId, t: row.id, verb: "HAS_RESOURCE", layer: "infra" });
  }
  return { nodes: [...nodes.values()], edges };
}
