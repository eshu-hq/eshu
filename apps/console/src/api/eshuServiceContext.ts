// api/eshuServiceContext.ts
// Wire shapes for GET /api/v0/services/{name}/story and /context plus the
// small normalisation helpers the service-spotlight modules share. Every
// field is optional: the API omits keys it has no evidence for, and the
// helpers treat anything that is not the expected type as absent.

export interface EvidenceRow {
  readonly id?: string;
  readonly name?: string;
  readonly artifact_name?: string;
  readonly artifact_family?: string;
  readonly artifact_type?: string;
  readonly source_tool?: string;
  readonly runtime_platform_kind?: string;
  readonly environment?: string;
  readonly repo_id?: string;
  readonly repo_name?: string;
  readonly source_repo_id?: string;
  readonly source_repo_name?: string;
  readonly relative_path?: string;
  readonly file_path?: string;
  readonly path?: string;
  readonly relationship_type?: string;
}

export interface DeploymentEvidence {
  readonly artifacts?: readonly EvidenceRow[];
  readonly delivery_paths?: readonly EvidenceRow[];
  readonly delivery_workflows?: readonly EvidenceRow[];
  readonly shared_config_paths?: readonly EvidenceRow[];
}

export interface PlatformRecord {
  readonly platform_id?: string;
  readonly platform_name?: string;
  readonly platform_kind?: string;
  readonly topology_basis?: string;
}

export interface InstanceRecord {
  readonly instance_id?: string;
  readonly environment?: string;
  readonly platform_name?: string;
  readonly platform_kind?: string;
  readonly platforms?: readonly PlatformRecord[];
  readonly materialization_provenance?: readonly string[];
}

export interface DeploymentLane {
  readonly lane_type?: string;
  readonly environments?: readonly string[];
  readonly runtime_platforms?: readonly string[];
  readonly platform_kinds?: readonly string[];
  readonly source_repositories?: readonly string[];
  readonly relationship_types?: readonly string[];
  readonly max_confidence?: number;
}

export interface InfrastructureRecord {
  readonly type?: string;
  readonly name?: string;
  readonly file_path?: string;
  readonly relative_path?: string;
  readonly kind?: string;
  readonly source?: string;
  readonly terraform_source?: string;
  readonly config_path?: string;
  readonly provider?: string;
  readonly resource_type?: string;
  readonly resource_service?: string;
  readonly resource_category?: string;
}

/** Aggregated per-repository chain emitted by LoadProvisioningSourceChainsFromCandidates. */
export interface ProvisioningChain {
  readonly repository?: string;
  readonly repo_id?: string;
  readonly relationship_types?: readonly string[];
  readonly relationship_reasons?: readonly string[];
  readonly evidence_kinds?: readonly string[];
  readonly sample_paths?: readonly string[];
  readonly modules?: readonly string[];
  readonly config_paths?: readonly string[];
}

export interface CloudResourceRecord {
  readonly id?: string;
  readonly name?: string;
  readonly kind?: string;
  readonly resource_type?: string;
  readonly provider?: string;
  readonly environment?: string;
  readonly resource_id?: string;
  readonly arn?: string;
  readonly account_id?: string;
  readonly region?: string;
  readonly relationship_basis?: string;
  readonly resolution_mode?: string;
  readonly evidence_source?: string;
  readonly service_anchor_source?: string;
  readonly service_anchor_reason?: string;
}

export interface UncorrelatedCloudResourceRecord {
  readonly id?: string;
  readonly name?: string;
  readonly kind?: string;
  readonly resource_type?: string;
  readonly provider?: string;
  readonly environment?: string;
  readonly resource_service?: string;
  readonly resource_category?: string;
  readonly resource_id?: string;
  readonly arn?: string;
  readonly account_id?: string;
  readonly region?: string;
  readonly candidate_status?: string;
  readonly missing_relationship?: string;
  readonly service_anchor_status?: string;
  readonly service_anchor_reason?: string;
}

export interface HostnameRecord {
  readonly hostname?: string;
  readonly environment?: string;
  readonly relative_path?: string;
  readonly reason?: string;
}

export interface EntrypointRecord {
  readonly type?: string;
  readonly target?: string;
  readonly environment?: string;
  readonly visibility?: string;
  readonly relative_path?: string;
  readonly reason?: string;
}

export type DependencyRecord =
  | string
  | {
      readonly name?: string;
      readonly relationship_type?: string;
      readonly target_name?: string;
      readonly repo_id?: string;
      readonly repo_name?: string;
    };

export interface StoryResponse {
  readonly story?: string;
  readonly summary?: string;
  readonly service_identity?: {
    readonly service_id?: string;
    readonly service_name?: string;
    readonly kind?: string;
    readonly repo_id?: string;
    readonly repo_name?: string;
    readonly materialization_status?: string;
    readonly limitations?: readonly string[];
  };
  readonly repository?: { readonly id?: string; readonly name?: string };
  readonly deployment_overview?: {
    readonly environments?: readonly string[];
  };
  readonly deployment_lanes?: readonly DeploymentLane[];
  readonly deployment_evidence?: DeploymentEvidence;
  readonly provisioning_source_chains?: readonly ProvisioningChain[];
  readonly cloud_resources?: readonly CloudResourceRecord[];
  readonly uncorrelated_cloud_resources?: readonly UncorrelatedCloudResourceRecord[];
  readonly uncorrelated_cloud_resources_truncated?: boolean;
  readonly hostnames?: readonly HostnameRecord[];
  readonly entrypoints?: readonly EntrypointRecord[];
  readonly dependencies?: readonly DependencyRecord[];
  readonly limitations?: readonly string[];
}

export interface ContextResponse {
  readonly id?: string;
  readonly name?: string;
  readonly kind?: string;
  readonly repo_id?: string;
  readonly repo_name?: string;
  readonly deployment_overview?: {
    readonly cloud_resource_count?: number;
    readonly environments?: readonly string[];
  };
  readonly dependents_truncated?: boolean;
  readonly environments?: readonly string[];
  readonly counts?: Readonly<Record<string, number>>;
  readonly result_limits?: Readonly<Record<string, unknown>>;
  readonly instances?: readonly InstanceRecord[];
  readonly deployment_evidence?: DeploymentEvidence;
  readonly infrastructure?: readonly InfrastructureRecord[];
  readonly cloud_resources?: readonly CloudResourceRecord[];
  readonly uncorrelated_cloud_resources?: readonly UncorrelatedCloudResourceRecord[];
  readonly uncorrelated_cloud_resources_truncated?: boolean;
  readonly hostnames?: readonly HostnameRecord[];
  readonly entrypoints?: readonly EntrypointRecord[];
  readonly dependencies?: readonly DependencyRecord[];
  readonly limitations?: readonly string[];
  readonly partial_reasons?: readonly string[];
}

/** Returns the trimmed string, or "" for anything that is not a string. */
export function text(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

/** Returns the value when it is an array and an empty list otherwise. */
export function asList<T>(value: unknown): readonly T[] {
  return Array.isArray(value) ? (value as readonly T[]) : [];
}

/** Trims, drops blanks, and dedupes while keeping first-seen order. */
export function uniqueStrings(values: readonly unknown[]): string[] {
  const seen = new Set<string>();
  for (const value of values) {
    const trimmed = text(value);
    if (trimmed) seen.add(trimmed);
  }
  return [...seen];
}

const PROVENANCE_LABELS: Readonly<Record<string, string>> = {
  helm_chart: "Helm",
  kustomize_overlay: "Kustomize",
  argocd_application: "ArgoCD",
  argocd_applicationset: "ArgoCD",
  terraform_ecs_service: "Terraform ECS",
  k8s_deployment: "Kubernetes",
  dockerfile_runtime: "Dockerfile",
};

const ACRONYMS: Readonly<Record<string, string>> = {
  ecs: "ECS",
  eks: "EKS",
  ecr: "ECR",
  alb: "ALB",
  iam: "IAM",
  k8s: "Kubernetes",
  argocd: "ArgoCD",
};

/** Turns a materialization-provenance token into a short display label. */
export function humanizeProvenance(token: string): string {
  const trimmed = text(token);
  if (!trimmed) return "";
  const known = PROVENANCE_LABELS[trimmed.toLowerCase()];
  if (known) return known;
  return trimmed
    .split(/[^A-Za-z0-9]+/)
    .filter((word) => word.length > 0)
    .map((word) => {
      const lower = word.toLowerCase();
      return ACRONYMS[lower] ?? lower.charAt(0).toUpperCase() + lower.slice(1);
    })
    .join(" ");
}

/** Humanizes a token list and dedupes labels several tokens map to. */
export function humanizeProvenanceList(tokens: readonly unknown[]): string[] {
  return uniqueStrings(tokens.map((token) => humanizeProvenance(text(token))));
}
