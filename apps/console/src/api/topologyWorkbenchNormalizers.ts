// api/topologyWorkbenchNormalizers.ts
// Wire normalizers for the /topology workbench tabs (#12819).

import type {
  TopologyDependencyEdgeRow,
  TopologyEntrypointRow,
  TopologyHostnameRow,
  TopologyIngressPosture,
  TopologyNetworkPathRow,
  TopologyRuntimePlatformRow,
} from "./topologyWorkbenchTypes";

export type Wire = Record<string, unknown>;

export function asRecord(value: unknown): Wire {
  return typeof value === "object" && value !== null && !Array.isArray(value)
    ? (value as Wire)
    : {};
}

export function asRows(value: unknown): readonly Wire[] {
  return Array.isArray(value) ? value.map(asRecord) : [];
}

export function asStrings(value: unknown): readonly string[] {
  return Array.isArray(value)
    ? value.filter((v): v is string => typeof v === "string" && v.trim().length > 0)
    : [];
}

export function str(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

export function num(value: unknown, fallback: number): number {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : fallback;
}

export function unique(values: readonly string[]): readonly string[] {
  return [...new Set(values)];
}

export function normalizeNetworkPathRow(row: Wire, index: number): TopologyNetworkPathRow {
  const from = str(row.from);
  const to = str(row.to);
  return {
    environment: str(row.environment),
    from: from || "unknown source",
    fromType: str(row.from_type) || "entrypoint",
    key: `netpath:${index}:${from}:${to}`,
    pathType: str(row.path_type) || "network_path",
    platformKind: str(row.platform_kind),
    reason: str(row.reason),
    to: to || "unknown target",
    toType: str(row.to_type) || "runtime_platform",
    visibility: str(row.visibility),
  };
}

export function normalizeEntrypointRow(row: Wire, index: number): TopologyEntrypointRow {
  const target = str(row.target);
  return {
    environment: str(row.environment),
    key: `entrypoint:${index}:${target}`,
    target: target || str(row.type) || `entrypoint ${index + 1}`,
    type: str(row.type) || "entrypoint",
    visibility: str(row.visibility),
  };
}

export function normalizeHostnameRow(row: Wire, index: number): TopologyHostnameRow {
  const hostname = str(row.hostname);
  return {
    environment: str(row.environment),
    hostname: hostname || `hostname ${index + 1}`,
    key: `hostname:${index}:${hostname}`,
    relativePath: str(row.relative_path),
  };
}

export function normalizeRuntimePlatformRow(row: Wire, index: number): TopologyRuntimePlatformRow {
  const platforms = asRows(row.platforms)
    .map((p) => [str(p.platform_kind), str(p.platform_name)].filter(Boolean).join(" "))
    .filter(Boolean);
  const direct = [str(row.platform_kind), str(row.platform_name)].filter(Boolean).join(" ");
  const instanceId = str(row.instance_id) || `instance-${index + 1}`;
  return {
    environment: str(row.environment),
    instanceId,
    key: `platform:${instanceId}:${index}`,
    platforms: platforms.length > 0 ? platforms : direct ? [direct] : [],
    provenance: asStrings(row.materialization_provenance),
  };
}

export function normalizeIngressPosture(raw: unknown): TopologyIngressPosture | null {
  const rec = asRecord(raw);
  if (Object.keys(rec).length === 0) return null;
  return {
    edgeCount: num(rec.edge_count, 0),
    reason: str(rec.reason),
    tlsTerminated: num(rec.tls_terminated, 0),
    tlsTermination: str(rec.tls_termination) || "unknown",
    wafCoverage: str(rec.waf_coverage) || "unknown",
    wafProtected: num(rec.waf_protected, 0),
  };
}

export function normalizeUpstreamRow(row: Wire, index: number): TopologyDependencyEdgeRow {
  const name =
    str(row.source) || str(row.target) || str(row.source_repo_id) || `upstream-${index + 1}`;
  const relType = str(row.relationship_type) || "DEPENDS_ON";
  return {
    confidence:
      typeof row.confidence === "number" && Number.isFinite(row.confidence)
        ? row.confidence
        : undefined,
    consumerKinds: [],
    direction: "upstream",
    evidenceCount:
      typeof row.evidence_count === "number" && Number.isFinite(row.evidence_count)
        ? row.evidence_count
        : undefined,
    evidenceKinds: [],
    key: `upstream:${index}:${name}:${relType}`,
    name,
    rationale: str(row.rationale),
    relationshipTypes: [relType],
    repoId: str(row.source_repo_id) || str(row.target_repo_id) || str(row.repo_id) || str(row.id),
    samplePaths: [],
    section: "upstream",
  };
}

export function normalizeDownstreamRow(
  row: Wire,
  index: number,
  section: "dependents" | "consumers",
): TopologyDependencyEdgeRow {
  const name =
    str(row.repository) ||
    str(row.repo_name) ||
    str(row.name) ||
    str(row.repo_id) ||
    `${section}-${index + 1}`;
  const relTypes = unique([
    ...asStrings(row.relationship_types),
    ...asStrings(row.graph_relationship_types),
  ]);
  return {
    confidence:
      typeof row.confidence === "number" && Number.isFinite(row.confidence)
        ? row.confidence
        : undefined,
    consumerKinds: asStrings(row.consumer_kinds),
    direction: "downstream",
    evidenceCount:
      typeof row.evidence_count === "number" && Number.isFinite(row.evidence_count)
        ? row.evidence_count
        : undefined,
    evidenceKinds: asStrings(row.evidence_kinds),
    key: `${section}:${index}:${name}`,
    name,
    rationale: str(row.rationale),
    relationshipTypes: relTypes,
    repoId: str(row.repo_id) || str(row.id),
    samplePaths: asStrings(row.sample_paths),
    section,
  };
}
