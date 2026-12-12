import { describe, expect, it } from "vitest";

import { buildIacReferences, classifyIacFamily } from "./eshuServiceIac";

const OWN = { repoId: "repository:r_svc", repoName: "checkout-api" };

describe("classifyIacFamily", () => {
  it.each([
    ["TerraformResource", "Terraform"],
    ["TerraformModule", "Terraform"],
    ["TerraformLockProvider", "Terraform"],
    ["TerragruntConfig", "Terragrunt"],
    ["TerragruntDependency", "Terragrunt"],
    ["HelmChart", "Helm"],
    ["HelmValues", "Helm"],
    ["KustomizeOverlay", "Kustomize"],
    ["ArgoCDApplication", "ArgoCD"],
    ["ArgoCDApplicationSet", "ArgoCD"],
    ["K8sResource", "Kubernetes"],
    ["CloudFormationResource", "CloudFormation"],
    ["CrossplaneXRD", "Crossplane"],
    ["CrossplaneComposition", "Crossplane"],
  ])("maps infrastructure type %s to %s", (type, family) => {
    expect(classifyIacFamily([type])).toBe(family);
  });

  it("prefers Terragrunt over Terraform when both words appear", () => {
    expect(classifyIacFamily(["terragrunt", "terraform"])).toBe("Terragrunt");
  });

  it("classifies by path when the tool hints are generic", () => {
    expect(classifyIacFamily(["", "infra/main.tf"])).toBe("Terraform");
    expect(classifyIacFamily(["", "live/prod/terragrunt.hcl"])).toBe("Terragrunt");
    expect(classifyIacFamily(["", "charts/api/Chart.yaml"])).toBe("Helm");
    expect(classifyIacFamily(["", "overlays/prod/kustomization.yaml"])).toBe("Kustomize");
    expect(classifyIacFamily(["", ".github/workflows/deploy.yml"])).toBe("Workflows");
  });

  it("matches ECS and Kubernetes as whole tokens only", () => {
    expect(classifyIacFamily(["terraform_ecs_service"])).toBe("Terraform");
    expect(classifyIacFamily(["ecs_task_definition"])).toBe("ECS");
    expect(classifyIacFamily(["k8s_manifest"])).toBe("Kubernetes");
    expect(classifyIacFamily(["specs"])).toBe("Config");
  });

  it("classifies github_actions and jenkins workflow families", () => {
    expect(classifyIacFamily(["github_actions"])).toBe("Workflows");
    expect(classifyIacFamily(["github-actions"])).toBe("Workflows");
    expect(classifyIacFamily(["jenkins"])).toBe("Workflows");
  });

  it("falls back to Config", () => {
    expect(classifyIacFamily(["", ""])).toBe("Config");
  });
});

describe("buildIacReferences", () => {
  it("maps infrastructure rows with the service repository as the default source", () => {
    const refs = buildIacReferences(
      {
        infrastructure: [
          {
            type: "TerraformResource",
            name: "aws_ecs_service.api",
            resource_type: "aws_ecs_service",
            file_path: "infra/ecs.tf",
          },
          {
            type: "HelmChart",
            name: "checkout-api",
            kind: "chart",
            relative_path: "charts/checkout-api/Chart.yaml",
          },
          { type: "K8sResource", name: "checkout-api", kind: "Deployment" },
          { type: "TerragruntConfig", name: "prod", file_path: "live/prod/terragrunt.hcl" },
        ],
      },
      {},
      OWN,
    );

    expect(refs).toEqual(
      expect.arrayContaining([
        {
          family: "Terraform",
          name: "aws_ecs_service.api",
          detail: "aws_ecs_service",
          filePath: "infra/ecs.tf",
          repoId: OWN.repoId,
          repoName: OWN.repoName,
        },
        expect.objectContaining({
          family: "Helm",
          detail: "chart",
          filePath: "charts/checkout-api/Chart.yaml",
        }),
        expect.objectContaining({ family: "Kubernetes", detail: "Deployment", filePath: "" }),
        expect.objectContaining({ family: "Terragrunt", filePath: "live/prod/terragrunt.hcl" }),
      ]),
    );
    expect(refs).toHaveLength(4);
  });

  it("classifies deployment evidence and keeps cross-repository source links", () => {
    const refs = buildIacReferences(
      {
        deployment_evidence: {
          artifacts: [
            {
              artifact_name: "checkout-overlay",
              artifact_family: "kustomize",
              repo_id: "repository:r_gitops",
              repo_name: "gitops",
              relative_path: "apps/checkout/overlays/prod/kustomization.yaml",
              environment: "prod",
            },
            {
              name: "checkout-app",
              source_tool: "argocd",
              source_repo_id: "repository:r_gitops",
              source_repo_name: "gitops",
              file_path: "apps/checkout/application.yaml",
            },
          ],
          delivery_paths: [
            {
              path: "deploy/helm/values-prod.yaml",
              artifact_family: "helm",
              repo_id: "repository:r_svc",
            },
          ],
          delivery_workflows: [
            { name: "Deploy", path: ".github/workflows/deploy.yml", repo_id: "repository:r_svc" },
          ],
          shared_config_paths: [
            { path: "config/shared.yaml", repo_id: "repository:r_cfg", repo_name: "shared-config" },
          ],
        },
      },
      {},
      OWN,
    );

    const byFamily = (family: string) => refs.filter((r) => r.family === family);
    expect(byFamily("Kustomize")[0]).toMatchObject({
      name: "checkout-overlay",
      repoId: "repository:r_gitops",
      repoName: "gitops",
      filePath: "apps/checkout/overlays/prod/kustomization.yaml",
    });
    expect(byFamily("ArgoCD")[0]).toMatchObject({
      repoId: "repository:r_gitops",
      filePath: "apps/checkout/application.yaml",
    });
    expect(byFamily("Helm")[0]).toMatchObject({
      filePath: "deploy/helm/values-prod.yaml",
      repoId: OWN.repoId,
    });
    expect(byFamily("Workflows")[0]).toMatchObject({
      name: "Deploy",
      filePath: ".github/workflows/deploy.yml",
    });
    expect(byFamily("Config")[0]).toMatchObject({
      repoId: "repository:r_cfg",
      repoName: "shared-config",
    });
  });

  it("falls back to story deployment evidence and maps real aggregated provisioning source chains", () => {
    const refs = buildIacReferences(
      {},
      {
        deployment_evidence: {
          delivery_workflows: [{ name: "Release", path: ".github/workflows/release.yml" }],
        },
        provisioning_source_chains: [
          {
            repository: "platform-iac",
            repo_id: "repository:r_iac",
            relationship_types: ["PROVISIONS_PLATFORM"],
            evidence_kinds: ["terraform_module"],
            sample_paths: ["terraform/ecs/main.tf"],
            config_paths: ["live/prod/terragrunt.hcl"],
            modules: ["ecs-service"],
          },
          {
            repository: "shared-modules",
            repo_id: "repository:r_mods",
            relationship_types: ["PROVISIONS_DEPENDENCY_FOR"],
            evidence_kinds: ["terraform_module"],
            modules: ["rds-cluster"],
          },
        ],
      },
      OWN,
    );

    expect(refs).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ family: "Workflows", name: "Release", repoId: OWN.repoId }),
        expect.objectContaining({
          family: "Terraform",
          repoId: "repository:r_iac",
          repoName: "platform-iac",
          filePath: "terraform/ecs/main.tf",
          name: "main.tf",
          detail: "PROVISIONS_PLATFORM",
        }),
        expect.objectContaining({
          family: "Terraform",
          repoId: "repository:r_iac",
          repoName: "platform-iac",
          filePath: "live/prod/terragrunt.hcl",
          name: "terragrunt.hcl",
          detail: "PROVISIONS_PLATFORM",
        }),
        expect.objectContaining({
          family: "Terraform",
          repoId: "repository:r_mods",
          repoName: "shared-modules",
          filePath: "",
          name: "rds-cluster",
          detail: "PROVISIONS_DEPENDENCY_FOR",
        }),
      ]),
    );
  });

  it("unions context and story deployment evidence and dedupes identical rows", () => {
    const shared = { name: "Shared", path: "shared.yml" };
    const refs = buildIacReferences(
      {
        deployment_evidence: {
          delivery_workflows: [{ name: "FromContext", path: "a.yml" }, shared],
        },
      },
      {
        deployment_evidence: { delivery_workflows: [{ name: "FromStory", path: "b.yml" }, shared] },
      },
      OWN,
    );
    expect(refs.map((r) => r.name)).toEqual(["FromContext", "FromStory", "Shared"]);
  });

  it("dedupes identical references and orders by family, own repository, path, then name", () => {
    const row = { type: "TerraformResource", name: "b", file_path: "z.tf" };
    const refs = buildIacReferences(
      {
        infrastructure: [
          { type: "KustomizeOverlay", name: "k", file_path: "k/kustomization.yaml" },
          row,
          { ...row },
          { type: "TerraformResource", name: "a", file_path: "z.tf" },
          { type: "TerraformResource", name: "c", file_path: "a.tf" },
          { type: "HelmChart", name: "h", file_path: "Chart.yaml" },
        ],
      },
      {},
      OWN,
    );
    expect(refs.map((r) => `${r.family}:${r.filePath}:${r.name}`)).toEqual([
      "Terraform:a.tf:c",
      "Terraform:z.tf:a",
      "Terraform:z.tf:b",
      "Helm:Chart.yaml:h",
      "Kustomize:k/kustomization.yaml:k",
    ]);
  });

  it("returns nothing for empty or malformed payloads", () => {
    expect(buildIacReferences({}, {}, OWN)).toEqual([]);
    expect(
      buildIacReferences(
        { infrastructure: [null as never, "x" as never] },
        { provisioning_source_chains: 3 as never },
        OWN,
      ),
    ).toEqual([]);
  });
});
