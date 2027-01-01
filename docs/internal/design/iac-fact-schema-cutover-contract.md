# Canonical `iac.*` Fact Schema Cutover Contract

Status: Active architectural contract (companion to
[Ecosystem Scaling Architecture](ecosystem-scaling-architecture.md), ADR-007).
This document defines the canonical `iac.*` fact family that replaces
format-specific IaC document parsers inside core `go/internal/relationships/`,
records the current parser boundary state, and states the parity gates required
before retiring `github.com/hashicorp/hcl/v2` (`tfconfig`) and the remaining six
raw-only formats into `eshu-parser`.

**All Infrastructure-as-Code and CI/CD format parsing belongs in `eshu-parser`
emitting versioned structured facts; core `go/internal/relationships/` owns
cross-source catalog matching, fail-closed correlation, and evidence emission
only.**

## Architecture Boundary

```mermaid
flowchart LR
  Parser["eshu-parser + eshu-collector-git\n(format-specific YAML/HCL/Groovy/Ruby/DSL parsing)"] -->|"file (parsed_file_data)\n-> canonical iac.* (v1.0.0)"| Store[("Postgres\nfact_records")]
  Store --> Rel["go/internal/relationships/\n(structured discovery + catalog matching\n+ fail-closed resolution)"]
  Rel --> Red["go/internal/reducer/\n(admission + graph projection)"]
  Red --> Graph[("Neo4j\ncanonical graph")]
```

Core `go/internal/relationships/` enforces a self-checking architecture ratchet
in `boundary_guard_test.go`:

- The exact allowlist of all non-test `.go` files under
  `go/internal/relationships/` is frozen; no new format-specific extractor file
  (whether suffixed `*_evidence.go` or under a new subdirectory for Pulumi,
  CDK, or Nomad) may be added in core.
- No new file under `go/internal/relationships/` may import `gopkg.in/yaml.v3`,
  `go.yaml.in/yaml/v3`, `gopkg.in/yaml.v2`, or `github.com/hashicorp/hcl/v2`.
- Raw YAML imports are frozen to `ansible_evidence.go` (retained only until
  `eshu-parser` emits structured Ansible role/playbook buckets; `v0.4.0` emits
  `variables` and `iac_runtime_evidence` only), `argocd_template_params.go`,
  `salt_evidence.go`, and `yaml_iac_evidence.go`; `hcl/v2` is frozen to
  `tfconfig/parse.go`.
- Whenever a legacy extractor or raw import is retired, the allowlists in
  `boundary_guard_test.go` must shrink in the same pull request.

## Current Format Inventory

| Format | Core path status | Structured source in `parsed_file_data` | Remaining raw residue |
| --- | --- | --- | --- |
| Packer | Structured-only | `packer_metadata` | Legacy JSON detection only (`packer.IsJSONDocument`) |
| Dockerfile | Structured-only | `dockerfile_labels`, `dockerfile_stages` | None |
| Flux | Structured-only | `flux_git_repositories` | None |
| Terragrunt | Structured-only | `terragrunt_configs`, `terragrunt_dependencies`, `terraform_modules` | None |
| CloudFormation / SAM | Structured-only | `cloudformation_resources`, `cloudformation_cross_stack_imports`, `cloudformation_cross_stack_exports`, `cloudformation_outputs` (verified against `eshu-parser v0.4.0`) | None |
| Kustomize | Structured-preferred | `kustomize_overlays` | Content-only fallback suppressed whenever a structured `file` fact covers `(repo, path)` |
| Argo CD | Structured-preferred | `argocd_applications`, `argocd_applicationsets` | Content-only fallback suppressed whenever a structured `file` fact covers `(repo, path)`; an ApplicationSet whose generator has `generator_source_repos` and whose raw content holds a `{{ ... }}` template expression (literal-only, templated-only, or mixed) is not suppressed, so templated rendering still reads `contentIndex`; a pure-literal ApplicationSet stays suppressed |
| Helm | Structured-preferred (dependencies) | `helm_charts` (`name`, `dependencies`, `dependency_repositories`), `helm_values` | Raw `Chart.yaml` `dependencies` suppressed when `helm_charts` covers `(repo, path)`; raw `Chart.yaml` fallback retained for URL-shaped `home`/`sources` until `eshu-parser` emits `home`/`sources` (`v0.4.0` omits them) |
| Ansible | Structured-preferred with raw fallback | `ansible_role_references`, `ansible_roles`, `ansible_playbook_imports`, `ansible_metadata` (consumer wired) | Raw `yaml.NewDecoder` fallback in `ansible_evidence.go` retained until `eshu-parser` emits role/playbook buckets (`v0.4.0` emits `variables` and `iac_runtime_evidence` only); raw fallback is suppressed per `(repo, path)` once structured Ansible buckets are present |
| Terraform / OpenTofu | Dual-path | `terraform_modules`, `terraform_resources`, `terraform_data_sources` | `tfconfig/` (`hashicorp/hcl/v2`) and raw HCL regexes in `terraform*.go` |
| Jenkins | Dual-path | `shared_libraries`, `ansible_playbook_hints`, `shell_commands` | Raw `Jenkinsfile` text scan for GitHub URLs and `@Library` |
| Crossplane packages | Raw-only | None yet | `crossplane_package_evidence.go` (uses `parseYAMLDocuments`) |
| Docker Compose | Raw-only | None yet | `docker_compose_evidence.go` (uses `parseYAMLDocuments`) |
| GitHub Actions | Raw-only | None yet | `github_actions_evidence.go` (uses `parseYAMLDocuments`) |
| Puppet (`Puppetfile`) | Raw-only | None yet | `puppet_evidence.go` |
| Chef (`Berksfile`) | Raw-only | None yet | `chef_evidence.go` |
| Salt (`gitfs_remotes`) | Raw-only | None yet | `salt_evidence.go` (`gopkg.in/yaml.v3`) |

## Canonical `iac.*` Fact Family (`schema_version: "1.0.0"`)

Each fact kind below belongs to the `iac` domain family in
`github.com/eshu-hq/eshu-sdk/factschema` (v1 target), emitted by
`eshu-collector-git` from `eshu-parser` output with deterministic
`stable_fact_key` values and optional byte-level source citations
(`start_line`, `end_line`, `byte_offset`, `byte_length`, `commit_sha`).

All seven kinds share four required identity/provenance fields:

| Field | Type | Required | Semantics |
| --- | --- | --- | --- |
| `repo_id` | `string` | Yes | Owning repository identifier matching envelope scope. |
| `relative_path` | `string` | Yes | Repository-relative POSIX file path. |
| `tool` | `string` | Yes | Canonical parser tool token (`terraform`, `terragrunt`, `cloudformation`, `helm`, `kustomize`, `argocd`, `flux`, `ansible`, `packer`, `docker_compose`, `dockerfile`, `github_actions`, `jenkins`, `crossplane`, `puppet`, `chef`, `salt`, `pulumi`, `cdk`, `nomad`). |
| `source_location` | `object` | No | Optional `{start_line, end_line, byte_offset, byte_length}` citation. |

### 1. `iac.resource`

Represents one declared infrastructure resource or workload unit parsed from an
IaC template or manifest.

- **Stable key:** `iac.resource:<repo_id>:<relative_path>:<tool>:<resource_type>:<logical_name>`
- **Required fields:** `resource_type` (provider/schema type, e.g. `aws_s3_bucket`, `AWS::CloudFormation::Stack`), `logical_name` (block or logical ID).
- **Optional fields:** `provider_source`, `provider_major`, `condition_evaluated` (`bool`), `condition_value` (`bool`), `identity_attributes` (`map[string]string`, non-sensitive/non-write-only only), `depends_on` (`[]string`), `attributes` (`map[string]any` open remainder).
- **Replaces:** raw `tfconfig` resource block reads in `terraform_schema.go`, `terraform_iam_evidence.go`, and `cloudformation_resources` raw lookups.

### 2. `iac.module_ref`

Represents one reusable module, chart, role, cookbook, formula, package, or
workflow composition reference.

- **Stable key:** `iac.module_ref:<repo_id>:<relative_path>:<tool>:<ref_kind>:<name>:<source_ref>`
- **Required fields:** `ref_kind` (`terraform_module`, `terragrunt_source`, `helm_dependency`, `kustomize_base`, `kustomize_helm_chart`, `ansible_role`, `ansible_import_playbook`, `packer_ansible_playbook`, `crossplane_package_install`, `crossplane_package_dependency`, `github_actions_workflow`, `github_actions_action`, `jenkins_shared_library`, `puppet_module`, `chef_cookbook`, `salt_formula`), `source_ref` (raw normalized reference string).
- **Optional fields:** `name` (declared module/role/chart name), `version_pin` (explicit tag, constraint, or commit SHA), `subpath`, `source_class` (for Ansible `playbook`/`role`/`vars_or_inventory` scoping), `is_local_path` (`bool`).
- **Replaces:** `terraform_modules`, `helm_charts` dependencies, `kustomize_overlays` bases/resources/helm_refs, `ansible_evidence.go`, `crossplane_package_evidence.go`, `github_actions_evidence.go`, `jenkins_evidence.go`, `puppet_evidence.go`, `chef_evidence.go`, and `salt_evidence.go`.

### 3. `iac.stack_ref`

Represents a nested stack, cross-stack export/import, Terragrunt dependency,
or GitOps discovery/deployment reference linking one stack or overlay to
another.

- **Stable key:** `iac.stack_ref:<repo_id>:<relative_path>:<tool>:<direction>:<ref_kind>:<target_key>`
- **Required fields:** `direction` (`export`, `import`, `nested_template`, `config_dependency`, `deploy_source`), `ref_kind` (`cloudformation_template_url`, `cloudformation_cross_stack_export`, `cloudformation_cross_stack_import`, `terragrunt_dependency`, `terragrunt_helper_path`, `argocd_application_source`, `argocd_applicationset_generator`, `argocd_applicationset_template`, `flux_git_repository`), `target_key` (literal export name, template URL, repo URL, or config path).
- **Optional fields:** `stack_name`, `source_path`, `source_root`, `source_revision`, `destination_name`, `destination_server`, `destination_namespace`, `template_expressions` (`[]string` for unresolved `{{ ... }}` Argo CD generator templates).
- **Replaces:** `cloudformation_cross_stack_exports`/`imports`, `terragrunt_dependencies`, `terragrunt_configs`, `argocd_applications`, `argocd_applicationsets`, `argocd_document_parse.go`, and `flux_git_repositories`.

### 4. `iac.state_backend`

Represents a state-storage backend declaration owning a durable state key.

- **Stable key:** `iac.state_backend:<repo_id>:<relative_path>:<tool>:<backend_type>:<state_key>`
- **Required fields:** `backend_type` (`s3`, `gcs`, `azurerm`, `remote`, `local`, etc.), `state_key` (evaluated literal state key or workspace prefix).
- **Optional fields:** `bucket`, `region`, `workspace`, `is_literal_bucket` (`bool`), `is_literal_key` (`bool`).
- **Replaces:** raw `tfconfig` backend block parsing in `go/internal/relationships/tfstatebackend/` and `storage/postgres/tfstate/`.

### 5. `iac.remote_state_read`

Represents a read of another stack's remote state.

- **Stable key:** `iac.remote_state_read:<repo_id>:<relative_path>:<tool>:<data_name>:<backend_type>:<state_key>`
- **Required fields:** `data_name`, `backend_type`, `state_key`.
- **Optional fields:** `bucket`, `region`, `workspace`, `is_literal_bucket` (`bool`), `is_literal_key` (`bool`).
- **Replaces:** `terraform_data_sources` remote-state locator extraction in `terraform_evidence.go`.

### 6. `iac.image_ref`

Represents a container image, OCI package, or base AMI reference declared in
IaC or build manifests.

- **Stable key:** `iac.image_ref:<repo_id>:<relative_path>:<tool>:<ref_kind>:<image_ref>`
- **Required fields:** `ref_kind` (`helm_values_image`, `kustomize_image`, `docker_compose_image`, `dockerfile_base_image`, `packer_base_ami`), `image_ref` (normalized registry/repository reference without credentials).
- **Optional fields:** `tag`, `digest`, `environment`, `service_name`.
- **Replaces:** `helm_values.image_repositories`, `kustomize_overlays.image_refs`, `docker_compose_evidence.go` image scan, and `packer_metadata.sources`.

### 7. `iac.repo_ref`

Represents an explicit repository URL, checkout reference, build context, or
OCI source label binding a manifest to a source repository.

- **Stable key:** `iac.repo_ref:<repo_id>:<relative_path>:<tool>:<ref_kind>:<repo_ref>`
- **Required fields:** `ref_kind` (`terraform_app_repo`, `terraform_app_name`, `terraform_github_repo`, `terraform_github_actions_oidc`, `terraform_config_path`, `terraform_iam_ssm_config_read`, `dockerfile_source_label`, `docker_compose_build_context`, `docker_compose_depends_on`, `github_actions_checkout`, `github_actions_workflow_input`, `jenkins_github_repo`), `repo_ref`.
- **Optional fields:** `attribute_name`, `permission_family`, `version_pin`, `is_explicit_url` (`bool`).
- **Replaces:** raw regex and HCL/YAML repo-reference scans across `terraform_evidence.go`, `terraform_iam_evidence.go`, `terraform_runtime_service_evidence.go`, `docker_compose_evidence.go`, `github_actions_evidence.go`, and `jenkins_evidence.go`.

## Parity Gates for Final Retirement

No raw parser or `hcl/v2` dependency may be deleted from
`go/internal/relationships/` until every gate below passes for the target
format.

### Gate A: Retiring `github.com/hashicorp/hcl/v2` (`tfconfig`)

1. **Structured `eshu-parser/hcl` coverage:** `eshu-parser` emits `iac.resource`,
   `iac.module_ref`, `iac.state_backend`, `iac.remote_state_read`, and
   `iac.repo_ref` (or equivalent typed `parsed_file_data` buckets) covering
   `.tf`, `.tofu`, JSON-syntax Terraform/OpenTofu, and `.tfvars` files, including
   provider major pins, sensitive/write-only attribute exclusion, IAM SSM
   parameter ARN statements, and runtime-service module blocks.
2. **Differential fixture parity:** A differential test suite matching
   `TestStructuredKustomizeCoversEveryRawValue` proves 100% evidence-set parity
   against `tfconfig` across the recorded Terraform, Terragrunt, and `.tfvars`
   skeleton corpora (`tfvars_skeleton_differential_test.go`,
   `terraform_evidence_test.go`, `terraform_schema_test.go`).
3. **Golden corpus & remote-state parity:** The 20-repo golden-corpus gate,
   Terraform remote-state backfill tests, and drift evaluation suites produce
   identical resolved edges and zero new parse-error regressions.
4. **Module & boundary cleanup:** `go/internal/relationships/tfconfig/` is
   deleted, `frozenHCLImportFiles` in `boundary_guard_test.go` becomes empty,
   and `github.com/hashicorp/hcl/v2` is removed from `go/go.mod` once no other
   core package imports it.

### Gate B: Retiring the Six Remaining Raw-Only Formats

The six raw-only formats (`crossplane_package`, `docker_compose`,
`github_actions`, `puppet`, `chef`, `salt`) migrate in independent per-format
cutovers. Each format must satisfy all four checks before its raw parser is
deleted:

| Check | Requirement |
| --- | --- |
| 1. Parser emission | `eshu-parser` parses the format and emits the mapped `iac.*` / `parsed_file_data` records (with real line positions and vault/comment exclusions). |
| 2. Differential parity | Recorded-fixture differential test in `go/internal/relationships/` proves structured evidence equals the retired raw extractor on all positive, negative, ambiguous, and B-7 ecosystem fixtures (`puppet-platform-modules`, `chef-cookbooks`, `salt-formulas`, `relationship_platform` Compose/GHA, Crossplane `crossplane.yaml`/install manifests). |
| 3. Dual-path suppression | `DiscoverEvidence` stops dispatching `content` facts into the raw branch once structured `file` facts are present, then deletes the raw parser code once `eshu-collector-git` ships the new `eshu-parser` version. |
| 4. Ratchet shrink | Remove the retired file from `frozenRelationshipsNonTestFiles` (and `ansible_evidence.go` / `salt_evidence.go` / `yaml_iac_evidence.go` / `argocd_template_params.go` from `frozenRawYAMLImportFiles` once unused) in `boundary_guard_test.go`, and prune any stale `go-deadcode-baseline.v1.txt` entries. |

### Gate C: Retiring Remaining Ansible, Helm & Argo CD Raw Fallbacks

- **Ansible role and playbook buckets:** `eshu-parser v0.4.0` writes only
  `variables` and `iac_runtime_evidence` for Ansible files. Before deleting
  `discoverAnsibleEvidence` (`yaml.NewDecoder`) from `ansible_evidence.go` and
  removing `ansible_evidence.go` from `frozenRawYAMLImportFiles`:
  1. `eshu-parser` (and pinned `eshu-collector-git`) must emit structured
     `ansible_role_references`, `ansible_roles`, `ansible_playbook_imports`,
     and `ansible_metadata` (or canonical `iac.module_ref`) covering playbooks,
     role tasks/meta dependencies, `import_playbook`, vars/inventory explicit
     git refs, and `$ANSIBLE_VAULT` flags.
  2. Recorded-fixture parity against the B-7 `ansible-platform-playbooks`
     fixture (`playbooks/site.yml`), the Ansible/Jenkins controller fixture
     (`deploy.yml`), and `TestStructuredAnsibleCoversEveryRawValue` must pass
     with zero raw fallback.
- **Helm `Chart.yaml` `home`/`sources`:** `eshu-parser v0.4.0`'s
  `parseHelmChart` emits `name`, `dependencies`, and `dependency_repositories`
  only (omitting `home` and `sources`). Before deleting
  `discoverHelmChartHomeAndSourcesEvidence` / `discoverHelmEvidence`:
  1. Add `home` and `sources` fields to `eshu-parser`'s `helm_charts` emission
     (or `iac.repo_ref`) and update `factschema`.
  2. Prove recorded-fixture parity against `chartFreeTextFixture` (`repo-billing`,
     `repo-inventory`, `repo-orders`, `repo-shipping`) and
     `TestChartYAMLFreeTextEmitsNoEvidence` with zero raw YAML fallback.
- **Argo CD ApplicationSet templates:** Preserve raw `template_source_repos`
  template expressions (`{{ ... }}`) in `eshu-parser`'s `argocd_applicationsets`
  bucket (or `iac.stack_ref.template_expressions`) and emit parsed config-file
  key maps so `argocd_template_params.go` can drop `gopkg.in/yaml.v3` and
  `discoverArgoCDEvidence` / `argocd_document_parse.go` can be deleted.
