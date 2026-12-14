// api/relationshipVocabulary.ts
// Canonical Go relationship verb catalog and source_tool vocabulary mirrored
// from go/internal/query/relationships_catalog_cypher.go and
// go/internal/sourcetool/sourcetool.go (#12817).
// Kept separate from demo fixtures so production UI tabs can populate
// selectors without bundling synthetic demo edge rows.

import type { GraphLayer } from "../console/types";

export interface CanonicalRelationshipVerb {
  readonly verb: string;
  readonly layer: GraphLayer;
  readonly sourceLabels: readonly string[];
  readonly evidence: string;
  readonly detail: string;
  readonly carriesSourceTool: boolean;
}

export const GRAPH_LAYERS: readonly GraphLayer[] = [
  "code",
  "deploy",
  "infra",
  "runtime",
  "security",
  "ops",
];

// CANONICAL_SOURCE_TOOLS mirrors go/internal/sourcetool/sourcetool.go.
export const CANONICAL_SOURCE_TOOLS: readonly string[] = [
  "terraform",
  "terragrunt",
  "helm",
  "kustomize",
  "argocd",
  "flux",
  "crossplane",
  "ansible",
  "puppet",
  "chef",
  "salt",
  "jenkins",
  "github_actions",
  "docker",
  "docker_compose",
  "gcp",
  "atlantis",
  "gitlab",
  "gomod",
  "npm",
  "pip",
  "maven",
  "composer",
  "cargo",
  "aws",
  "azure",
  "kubernetes",
  "oci",
  "unknown",
];

export const CANONICAL_SOURCE_TOOL_SET: ReadonlySet<string> = new Set(CANONICAL_SOURCE_TOOLS);

// CANONICAL_RELATIONSHIP_VERBS mirrors relationshipVerbCatalog in
// go/internal/query/relationships_catalog_cypher.go.
export const CANONICAL_RELATIONSHIP_VERBS: readonly CanonicalRelationshipVerb[] = [
  {
    verb: "CALLS",
    layer: "code",
    sourceLabels: ["Function"],
    evidence: "Call graph",
    detail: "Function invokes another function",
    carriesSourceTool: false,
  },
  {
    verb: "IMPORTS",
    layer: "code",
    sourceLabels: ["File"],
    evidence: "Module imports",
    detail: "File imports a module or symbol",
    carriesSourceTool: false,
  },
  {
    verb: "INHERITS",
    layer: "code",
    sourceLabels: ["Class"],
    evidence: "Type hierarchy",
    detail: "Class inherits from a base type",
    carriesSourceTool: false,
  },
  {
    verb: "REFERENCES",
    layer: "code",
    sourceLabels: ["Function"],
    evidence: "Symbol references",
    detail: "Symbol references another symbol",
    carriesSourceTool: false,
  },
  {
    verb: "OVERRIDES",
    layer: "code",
    sourceLabels: ["Function"],
    evidence: "Type hierarchy",
    detail: "Method overrides a base method",
    carriesSourceTool: false,
  },
  {
    verb: "QUERIES_TABLE",
    layer: "code",
    sourceLabels: ["Function"],
    evidence: "Data access",
    detail: "Function queries a database table",
    carriesSourceTool: false,
  },
  {
    verb: "DEPLOYS_FROM",
    layer: "deploy",
    sourceLabels: ["Repository"],
    evidence: "Deployment evidence",
    detail: "Repository deploys from a source",
    carriesSourceTool: true,
  },
  {
    verb: "INSTANCE_OF",
    layer: "deploy",
    sourceLabels: ["WorkloadInstance"],
    evidence: "Workload model",
    detail: "Instance realizes a workload definition",
    carriesSourceTool: false,
  },
  {
    verb: "RECONCILES_FROM",
    layer: "deploy",
    sourceLabels: ["FluxKustomization"],
    evidence: "Flux GitOps",
    detail: "Flux Kustomization or HelmRelease reconciles from its source",
    carriesSourceTool: false,
  },
  {
    verb: "PROVISIONS_DEPENDENCY_FOR",
    layer: "infra",
    sourceLabels: ["Repository"],
    evidence: "Terraform",
    detail: "Repository provisions infrastructure for a target",
    carriesSourceTool: true,
  },
  {
    verb: "USES_MODULE",
    layer: "infra",
    sourceLabels: ["Repository"],
    evidence: "Terraform modules",
    detail: "Repository consumes a module repository",
    carriesSourceTool: true,
  },
  {
    verb: "DISCOVERS_CONFIG_IN",
    layer: "infra",
    sourceLabels: ["Repository"],
    evidence: "Config discovery",
    detail: "Repository discovers configuration in a target",
    carriesSourceTool: true,
  },
  {
    verb: "MANAGES",
    layer: "infra",
    sourceLabels: ["AtlantisProject"],
    evidence: "Atlantis governance",
    detail: "Atlantis project manages a Terraform directory",
    carriesSourceTool: false,
  },
  {
    verb: "ATLANTIS_DEPENDS_ON",
    layer: "infra",
    sourceLabels: ["AtlantisProject"],
    evidence: "Atlantis governance",
    detail: "Atlantis project applies after another project",
    carriesSourceTool: false,
  },
  {
    verb: "USES_WORKFLOW",
    layer: "infra",
    sourceLabels: ["AtlantisProject"],
    evidence: "Atlantis governance",
    detail: "Atlantis project uses a custom workflow",
    carriesSourceTool: false,
  },
  {
    verb: "SATISFIED_BY",
    layer: "infra",
    sourceLabels: ["K8sResource"],
    evidence: "Crossplane",
    detail: "Crossplane claim or composite resource is satisfied by an XRD",
    carriesSourceTool: false,
  },
  {
    verb: "READS_REMOTE_STATE",
    layer: "infra",
    sourceLabels: ["TerraformStateResource"],
    evidence: "Terraform state",
    detail: "Terraform remote-state data source reads outputs from a Terraform backend",
    carriesSourceTool: false,
  },
  {
    verb: "RUNS_ON",
    layer: "runtime",
    sourceLabels: ["WorkloadInstance"],
    evidence: "Runtime placement",
    detail: "Workload instance runs on a platform",
    carriesSourceTool: true,
  },
  {
    verb: "AWS_lambda_function_uses_image",
    layer: "runtime",
    sourceLabels: ["CloudResource"],
    evidence: "Lambda container image",
    detail: "AWS Lambda function uses a container image",
    carriesSourceTool: false,
  },
  {
    verb: "DEPENDS_ON",
    layer: "runtime",
    sourceLabels: ["Repository", "Workload"],
    evidence: "Runtime dependency",
    detail: "Workload or repository depends on another workload or repository",
    carriesSourceTool: true,
  },
  {
    verb: "INVOKES_CLOUD_ACTION",
    layer: "security",
    sourceLabels: ["Function"],
    evidence: "IAM call analysis",
    detail: "Function invokes a cloud action",
    carriesSourceTool: false,
  },
  {
    verb: "READS_CONFIG_FROM",
    layer: "ops",
    sourceLabels: ["Repository"],
    evidence: "Config access",
    detail: "Repository reads configuration from a target",
    carriesSourceTool: true,
  },
  {
    verb: "TAINT_FLOWS_TO",
    layer: "ops",
    sourceLabels: ["Function"],
    evidence: "Taint analysis",
    detail: "Tainted data flows to a sink",
    carriesSourceTool: false,
  },
];

export const CANONICAL_VERB_BY_UPPER: ReadonlyMap<string, CanonicalRelationshipVerb> = new Map(
  CANONICAL_RELATIONSHIP_VERBS.map((entry) => [entry.verb.toUpperCase(), entry]),
);
