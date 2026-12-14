// pages/nodes/nodesTabs.ts
// Tab definitions, kind labels, and URL query helpers for the /nodes
// workbench (#12818). The URL carries ?tab=, ?kind=, ?q=, and ?entity= so a
// filtered inventory or a selected node's context deep-links and survives a
// reload.

export type NodesTabId = "inventory" | "context";

export interface NodesTabDef {
  readonly id: NodesTabId;
  readonly label: string;
  readonly description: string;
}

export const NODES_TABS: readonly NodesTabDef[] = [
  {
    id: "inventory",
    label: "Entity Inventory",
    description: "Server-paged graph entity inventory with per-kind counts, search, and filters",
  },
  {
    id: "context",
    label: "Entity Context & Provenance",
    description: "Live context, relationships, and truth provenance for one selected node",
  },
];

export function parseNodesTab(raw: string | null): NodesTabId {
  return (raw ?? "").trim().toLowerCase() === "context" ? "context" : "inventory";
}

// KIND_LABELS maps each facet key to its human chip label. Keys must match the
// backend facet catalog (graph_entity_inventory.go); unknown keys fall back to
// the raw key so a backend-added facet still renders.
export const KIND_LABELS: Readonly<Record<string, string>> = {
  services: "Services",
  repositories: "Repositories",
  libraries: "Libraries",
  container_images: "Container images",
  environments: "Environments",
  cloud_resources: "Cloud resources",
  identity_iam: "Identity & IAM",
  networking: "Networking",
};

export function chipLabel(kind: string): string {
  return KIND_LABELS[kind] ?? kind;
}

// withParam returns a copy of params with key set to value, or removed when
// value is empty/null. Other keys are preserved.
export function withParam(
  params: URLSearchParams,
  key: string,
  value: string | null,
): URLSearchParams {
  const next = new URLSearchParams(params);
  if (value === null || value === "") next.delete(key);
  else next.set(key, value);
  return next;
}
