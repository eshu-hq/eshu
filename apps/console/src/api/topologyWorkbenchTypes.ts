// api/topologyWorkbenchTypes.ts
// Shared types for the zero-useEffect /topology workbench (#12819).

import type { EshuTruth } from "./envelope";
import type { ServiceRow } from "./eshuConsoleLive";
import type { ServiceContextSectionId } from "./serviceContextWorkbench";
import type { ServiceTopology } from "./serviceTopology";

export interface TopologyCatalogQuery {
  readonly allowRepositoryFallback?: boolean;
  readonly limit?: number;
  readonly offset?: number;
}

export interface TopologyCatalogPage {
  readonly count: number;
  readonly hasMore: boolean;
  readonly limit: number;
  readonly limitations: readonly string[];
  readonly nextOffset: number | null;
  readonly offset: number;
  readonly services: readonly ServiceRow[];
  readonly source: "workloads" | "repositories";
  readonly truncated: boolean;
  readonly truth: EshuTruth | null;
  readonly workloadsTruncated: boolean;
}

export interface TopologyTruncationSummary {
  readonly downstreamReadLimit: number | null;
  readonly downstreamRenderLimit: number | null;
  readonly listCapSections: readonly ServiceContextSectionId[];
  readonly serverRowCap: number;
  readonly storyDownstreamTruncated: boolean;
  readonly truncated: boolean;
  readonly upstreamBoundReasons: readonly string[];
  readonly upstreamBoundSections: readonly ServiceContextSectionId[];
}

export interface TopologyCanvasData {
  readonly limitations: readonly string[];
  readonly partialReasons: readonly string[];
  readonly sourcePartialNotice: string | null;
  readonly topology: ServiceTopology;
  readonly truncation: TopologyTruncationSummary;
  readonly truth: EshuTruth | null;
}

export type TopologyNetworkSectionId = "network_paths" | "entrypoints" | "hostnames" | "instances";

export interface TopologyNetworkPathRow {
  readonly environment: string;
  readonly from: string;
  readonly fromType: string;
  readonly key: string;
  readonly pathType: string;
  readonly platformKind: string;
  readonly reason: string;
  readonly to: string;
  readonly toType: string;
  readonly visibility: string;
}

export interface TopologyEntrypointRow {
  readonly environment: string;
  readonly key: string;
  readonly target: string;
  readonly type: string;
  readonly visibility: string;
}

export interface TopologyHostnameRow {
  readonly environment: string;
  readonly hostname: string;
  readonly key: string;
  readonly relativePath: string;
}

export interface TopologyRuntimePlatformRow {
  readonly environment: string;
  readonly instanceId: string;
  readonly key: string;
  readonly platforms: readonly string[];
  readonly provenance: readonly string[];
}

export interface TopologyIngressPosture {
  readonly edgeCount: number;
  readonly reason: string;
  readonly tlsTerminated: number;
  readonly tlsTermination: string;
  readonly wafCoverage: string;
  readonly wafProtected: number;
}

export interface TopologyNetworkData {
  readonly counts: Readonly<Record<TopologyNetworkSectionId, number>>;
  readonly entrypoints: readonly TopologyEntrypointRow[];
  readonly hostnames: readonly TopologyHostnameRow[];
  readonly ingressPosture: TopologyIngressPosture | null;
  readonly limitations: readonly string[];
  readonly networkPaths: readonly TopologyNetworkPathRow[];
  readonly partialReasons: readonly string[];
  readonly platforms: readonly TopologyRuntimePlatformRow[];
  readonly serviceName: string;
  readonly truncation: TopologyTruncationSummary;
  readonly truth: EshuTruth | null;
}

export type TopologyDependencySectionId = "all" | "upstream" | "dependents" | "consumers";

export interface TopologyDependencyEdgeRow {
  readonly confidence?: number;
  readonly consumerKinds: readonly string[];
  readonly direction: "upstream" | "downstream";
  readonly evidenceCount?: number;
  readonly evidenceKinds: readonly string[];
  readonly key: string;
  readonly name: string;
  readonly rationale: string;
  readonly relationshipTypes: readonly string[];
  readonly repoId: string;
  readonly samplePaths: readonly string[];
  readonly section: "upstream" | "dependents" | "consumers";
}

export interface TopologyDependenciesQuery {
  readonly downstreamReadLimit?: number;
  readonly serviceId?: string;
}

export interface TopologyDependenciesData {
  readonly all: readonly TopologyDependencyEdgeRow[];
  readonly consumers: readonly TopologyDependencyEdgeRow[];
  readonly counts: Readonly<Record<TopologyDependencySectionId, number>>;
  readonly dependents: readonly TopologyDependencyEdgeRow[];
  readonly limitations: readonly string[];
  readonly partialReasons: readonly string[];
  readonly serviceName: string;
  readonly sourcePartialNotice: string | null;
  readonly truncation: TopologyTruncationSummary;
  readonly truth: EshuTruth | null;
  readonly upstream: readonly TopologyDependencyEdgeRow[];
}
