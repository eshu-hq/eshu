// api/eshuServiceIac.ts
// Builds the "deployment & IaC references" rows for the service drawer from the
// context's parsed infrastructure entities, the deployment evidence lists, and
// the story's provisioning source chains. Each row is tagged with a tool family
// so the UI can group Terraform, Helm, ArgoCD and the rest, and keeps the
// repository and path so the drawer can link straight to the source file.

import type {
  ContextResponse,
  DeploymentEvidence,
  EvidenceRow,
  InfrastructureRecord,
  ProvisioningChain,
  StoryResponse,
} from "./eshuServiceContext";
import { asList, text, uniqueStrings } from "./eshuServiceContext";

export const IAC_FAMILIES = [
  "Terraform",
  "Terragrunt",
  "Helm",
  "Kustomize",
  "ArgoCD",
  "Kubernetes",
  "CloudFormation",
  "Crossplane",
  "ECS",
  "Workflows",
  "Config",
] as const;

export type IacFamily = (typeof IAC_FAMILIES)[number];

export interface IacReference {
  readonly family: IacFamily;
  readonly name: string;
  readonly detail: string;
  readonly filePath: string;
  readonly repoId: string;
  readonly repoName: string;
}

export interface IacDefaults {
  readonly repoId: string;
  readonly repoName: string;
}

const FAMILY_RANK: Readonly<Record<IacFamily, number>> = Object.fromEntries(
  IAC_FAMILIES.map((family, index) => [family, index]),
) as Record<IacFamily, number>;

function tokensOf(hint: string): Set<string> {
  return new Set(
    hint
      .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
      .toLowerCase()
      .split(/[^a-z0-9]+/)
      .filter((token) => token.length > 0),
  );
}

function classifyHint(hint: string): IacFamily | undefined {
  const lower = hint.toLowerCase();
  const tokens = tokensOf(hint);
  const has = (...names: string[]): boolean => names.some((name) => tokens.has(name));
  if (lower.includes("terragrunt")) return "Terragrunt";
  if (lower.includes("terraform") || has("tf", "tfvars")) return "Terraform";
  if (has("helm", "chart", "charts")) return "Helm";
  if (lower.includes("kustomiz")) return "Kustomize";
  if (lower.includes("argocd") || has("argo")) return "ArgoCD";
  if (lower.includes("cloudformation") || has("cfn")) return "CloudFormation";
  if (lower.includes("crossplane")) return "Crossplane";
  if (has("ecs")) return "ECS";
  if (lower.includes("kubernetes") || has("k8s", "kubectl")) return "Kubernetes";
  if (
    lower.includes("jenkinsfile") ||
    lower.includes("github_actions") ||
    lower.includes("github-actions") ||
    has("workflow", "workflows", "jenkins")
  ) {
    return "Workflows";
  }
  return undefined;
}

/**
 * Classifies a reference into a tool family. Hints are tried in priority order
 * (type, family, tool, then path); the first hint that names a tool wins.
 */
export function classifyIacFamily(hints: readonly string[]): IacFamily {
  for (const hint of hints) {
    if (!text(hint)) continue;
    const family = classifyHint(hint);
    if (family) return family;
  }
  return "Config";
}

function basename(path: string): string {
  const parts = path.split("/").filter((part) => part.length > 0);
  return parts[parts.length - 1] ?? "";
}

function firstText(...values: readonly unknown[]): string {
  for (const value of values) {
    const trimmed = text(value);
    if (trimmed) return trimmed;
  }
  return "";
}

function fromInfrastructure(
  row: InfrastructureRecord | null | undefined,
  own: IacDefaults,
): IacReference[] {
  if (!row || typeof row !== "object") return [];
  const filePath = firstText(row.file_path, row.relative_path);
  const type = text(row.type);
  return [
    {
      family: classifyIacFamily([type, text(row.provider), filePath]),
      name: firstText(row.name, basename(filePath), type),
      detail: firstText(
        row.kind,
        row.resource_type,
        row.source,
        row.terraform_source,
        row.config_path,
      ),
      filePath,
      repoId: own.repoId,
      repoName: own.repoName,
    },
  ];
}

function repoOf(row: EvidenceRow, own: IacDefaults): Pick<IacReference, "repoId" | "repoName"> {
  const repoId = firstText(row.repo_id, row.source_repo_id);
  if (!repoId) return { repoId: own.repoId, repoName: own.repoName };
  return {
    repoId,
    repoName:
      firstText(row.repo_name, row.source_repo_name) || (repoId === own.repoId ? own.repoName : ""),
  };
}

function fromEvidence(
  row: EvidenceRow | null | undefined,
  own: IacDefaults,
  forced?: IacFamily,
): IacReference[] {
  if (!row || typeof row !== "object") return [];
  const filePath = firstText(row.relative_path, row.file_path, row.path);
  const family =
    forced ??
    classifyIacFamily([
      text(row.artifact_family),
      text(row.artifact_type),
      text(row.source_tool),
      text(row.runtime_platform_kind),
      filePath,
    ]);
  return [
    {
      family,
      name: firstText(row.artifact_name, row.name, row.id, basename(filePath), row.artifact_type),
      detail: firstText(row.artifact_type, row.source_tool, row.relationship_type),
      filePath,
      ...repoOf(row, own),
    },
  ];
}

function fromChain(row: ProvisioningChain | null | undefined, own: IacDefaults): IacReference[] {
  if (!row || typeof row !== "object") return [];
  const repoId = text(row.repo_id) || own.repoId;
  const repoName = text(row.repository) || (repoId === own.repoId ? own.repoName : "");
  const relTypes = uniqueStrings(asList(row.relationship_types));
  const evidenceKinds = uniqueStrings(asList(row.evidence_kinds));
  const modules = uniqueStrings(asList(row.modules));
  const paths = uniqueStrings([...asList(row.sample_paths), ...asList(row.config_paths)]);
  const detail = relTypes.join(", ") || modules[0] || "";
  if (paths.length > 0) {
    return paths.map((filePath) => ({
      family: classifyIacFamily([...evidenceKinds, filePath, ...modules]),
      name: basename(filePath) || modules[0] || repoName || repoId,
      detail,
      filePath,
      repoId,
      repoName,
    }));
  }
  const fallbackName = modules[0] || repoName || repoId;
  if (!fallbackName) return [];
  return [
    {
      family: classifyIacFamily([...evidenceKinds, ...modules, ...relTypes]),
      name: fallbackName,
      detail: relTypes.join(", "),
      filePath: "",
      repoId,
      repoName,
    },
  ];
}

function evidenceReferences(
  evidence: DeploymentEvidence | undefined,
  own: IacDefaults,
): IacReference[] {
  if (!evidence || typeof evidence !== "object") return [];
  return [
    ...asList<EvidenceRow>(evidence.artifacts).flatMap((row) => fromEvidence(row, own)),
    ...asList<EvidenceRow>(evidence.delivery_paths).flatMap((row) => fromEvidence(row, own)),
    ...asList<EvidenceRow>(evidence.delivery_workflows).flatMap((row) =>
      fromEvidence(row, own, "Workflows"),
    ),
    ...asList<EvidenceRow>(evidence.shared_config_paths).flatMap((row) =>
      fromEvidence(row, own, "Config"),
    ),
  ];
}

export function iacReferenceKey(ref: IacReference): string {
  return [ref.family, ref.repoId, ref.filePath, ref.name, ref.detail].join("\u0000");
}

function compareReferences(own: IacDefaults): (a: IacReference, b: IacReference) => number {
  const isOwn = (ref: IacReference): number => (ref.repoId === own.repoId ? 0 : 1);
  return (a, b) =>
    FAMILY_RANK[a.family] - FAMILY_RANK[b.family] ||
    isOwn(a) - isOwn(b) ||
    a.repoId.localeCompare(b.repoId) ||
    a.filePath.localeCompare(b.filePath) ||
    a.name.localeCompare(b.name) ||
    a.detail.localeCompare(b.detail);
}

/**
 * Combines parsed infrastructure, deployment evidence, and provisioning chains
 * into deduplicated references ordered by family, then own repository first,
 * then path and name. The context's deployment evidence wins over the story's
 * copy so the same rows are never listed twice.
 */
export function buildIacReferences(
  ctx: Pick<ContextResponse, "infrastructure" | "deployment_evidence">,
  story: Pick<StoryResponse, "deployment_evidence" | "provisioning_source_chains">,
  own: IacDefaults,
): readonly IacReference[] {
  const candidates: IacReference[] = [
    ...asList<InfrastructureRecord>(ctx.infrastructure).flatMap((row) =>
      fromInfrastructure(row, own),
    ),
    ...evidenceReferences(ctx.deployment_evidence ?? story.deployment_evidence, own),
    ...asList<ProvisioningChain>(story.provisioning_source_chains).flatMap((row) =>
      fromChain(row, own),
    ),
  ];
  const unique = new Map<string, IacReference>();
  for (const candidate of candidates) {
    const key = iacReferenceKey(candidate);
    if (!unique.has(key)) unique.set(key, candidate);
  }
  return [...unique.values()].sort(compareReferences(own));
}
