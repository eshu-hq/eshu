# Parser Feature Matrix

This page tracks the checked-in Go parser contract matrix in the current repository state.

Coverage counts on this page describe checked-in fixture contract coverage, not
blanket parity claims for every end-to-end graph surface. Use each
language-specific page as the source of truth for current limitations, partial
real-repo validation, and end-to-end indexing status.

For audited family-level closure status, see
[`../reference/parity-closure-matrix.md`](https://github.com/eshu-hq/eshu/blob/main/docs/internal/gates/parity-closure-matrix.md).

## Language Parsers

| Parser | Parser Class | Functions | Classes | Interfaces | Traits | Imports | Calls | Variables | Structs | Enums | Macros | Fingerprint | Unit Coverage | Integration Coverage | Fixture |
|--------|--------------|-----------|---------|------------|--------|---------|-------|-----------|---------|-------|--------|-------------|---------------|----------------------|---------|
| [C](c.md) | `DefaultEngine (c)` | Y | - | - | - | Y | Y | Y | Y | Y | Y | Exact-only | 9/9 | 9/9 | - |
| [C++](cpp.md) | `DefaultEngine (cpp)` | Y | Y | - | - | Y | Y | Y | Y | Y | Y | Exact-only | 12/12 | 12/12 | `tests/fixtures/ecosystems/cpp_comprehensive/` |
| [C#](csharp.md) | `DefaultEngine (c_sharp)` | Y | Y | Y | - | Y | Y | - | Y | Y | - | Exact-only | 13/13 | 13/13 | `tests/fixtures/ecosystems/csharp_comprehensive/` |
| [Dart](dart.md) | `DefaultEngine (dart)` | Y | Y | - | - | Y | Y | Y | - | Y | - | Exact-only | 11/11 | 11/11 | `tests/fixtures/ecosystems/dart_comprehensive/` |
| [Elixir](elixir.md) | `DefaultEngine (elixir)` | Y | Y | - | - | Y | Y | P | - | - | - | Exact-only | 7/7 | 7/7 | `tests/fixtures/ecosystems/elixir_comprehensive/` |
| [Go](go.md) | `DefaultEngine (go)` | Y | - | Y | - | Y | Y | Y | Y | - | - | Full | 9/9 | 9/9 | `tests/fixtures/ecosystems/go_comprehensive/` |
| [Groovy](groovy.md) | `DefaultEngine (groovy)` | - | - | - | - | - | - | - | - | - | - | Exact-only | 6/6 | 6/6 | - |
| [Haskell](haskell.md) | `DefaultEngine (haskell)` | Y | - | - | Y | Y | Y | Y | Y | Y | - | Exact-only | 9/9 | 9/9 | `tests/fixtures/ecosystems/haskell_comprehensive/` |
| [Java](java.md) | `DefaultEngine (java)` | Y | Y | Y | - | Y | Y | Y | - | Y | - | Full | 11/11 | 11/11 | `tests/fixtures/ecosystems/java_comprehensive/` |
| [JavaScript](javascript.md) | `DefaultEngine (javascript)` | Y | Y | - | - | Y | Y | Y | - | - | - | Full | 9/9 | 9/9 | `tests/fixtures/ecosystems/javascript_comprehensive/` |
| [JSON Config](json.md) | `DefaultEngine (json)` | Y | - | - | - | - | - | Y | - | - | - | - | 5/5 | 5/5 | `tests/fixtures/ecosystems/json_comprehensive/` |
| [Kotlin](kotlin.md) | `DefaultEngine (kotlin)` | Y | Y | - | - | Y | Y | Y | - | - | - | Exact-only | 8/8 | 8/8 | `tests/fixtures/ecosystems/kotlin_comprehensive/` |
| [Perl](perl.md) | `DefaultEngine (perl)` | Y | Y | - | - | Y | Y | Y | - | - | - | Exact-only | 9/9 | 9/9 | `tests/fixtures/ecosystems/perl_comprehensive/` |
| [PHP](php.md) | `DefaultEngine (php)` | Y | Y | Y | Y | Y | Y | Y | - | - | - | Exact-only | 10/10 | 10/10 | `tests/fixtures/ecosystems/php_comprehensive/` |
| [Python](python.md) | `DefaultEngine (python)` | Y | Y | - | - | Y | Y | Y | - | - | - | Full | 6/6 | 6/6 | `tests/fixtures/ecosystems/python_comprehensive/` |
| [Ruby](ruby.md) | `DefaultEngine (ruby)` | Y | Y | - | - | Y | Y | Y | - | - | - | Exact-only | 9/9 | 9/9 | `tests/fixtures/ecosystems/ruby_comprehensive/` |
| [Rust](rust.md) | `DefaultEngine (rust)` | Y | - | - | Y | Y | Y | - | Y | Y | - | Exact-only | 8/8 | 8/8 | `tests/fixtures/ecosystems/rust_comprehensive/` |
| [Scala](scala.md) | `DefaultEngine (scala)` | Y | Y | - | Y | Y | Y | Y | - | - | - | Exact-only | 10/10 | 10/10 | `tests/fixtures/ecosystems/scala_comprehensive/` |
| [SQL](sql.md) | `DefaultEngine (sql)` | - | - | - | - | - | - | - | - | - | - | - | 8/8 | 8/8 | `tests/fixtures/ecosystems/sql_comprehensive/` |
| [Swift](swift.md) | `DefaultEngine (swift)` | Y | Y | - | Y | Y | Y | Y | Y | Y | - | Exact-only | 10/10 | 10/10 | `tests/fixtures/ecosystems/swift_comprehensive/` |
| [TypeScript](typescript.md) | `DefaultEngine (typescript)` | Y | Y | Y | - | Y | Y | Y | - | Y | - | Full | 7/7 | 7/7 | `tests/fixtures/ecosystems/typescript_comprehensive/` |
| [TypeScript JSX](typescriptjsx.md) | `DefaultEngine (tsx)` | Y | Y | Y | - | Y | Y | Y | - | - | - | Full | 6/6 | 6/6 | `tests/fixtures/ecosystems/tsx_comprehensive/` |

## Function Fingerprints

The Fingerprint column records the structural fingerprint tier wired in
`go/internal/parser/fingerprint`: `Full` tiers attach the exact hash,
the token count, the alpha-renamed hash, the MinHash sketch, and the renamed
5-shingle set; `Exact-only`
tiers attach the exact hash and token count with their grammar's comment kinds
excluded; `-` means no fingerprint wiring. Bodies below 50 tokens
(`MinTokenCount`) and bodies from error parses are skipped on every tier.
Fingerprints are parse-stage metadata for grouping work, not supported query
behavior.

## IaC Parsers

| Parser | Parser Class | Resources | Variables | Outputs | Modules | Unit Coverage | Integration Coverage | Fixture |
|--------|--------------|-----------|-----------|---------|---------|---------------|----------------------|---------|
| [ArgoCD](argocd.md) | `DefaultEngine (yaml)` | Y | - | - | Y | 7/7 | 7/7 | `tests/fixtures/ecosystems/argocd_comprehensive/` |
| [CloudFormation](cloudformation.md) | `DefaultEngine (yaml)` | Y | Y | Y | - | 7/7 | 7/7 | `tests/fixtures/ecosystems/cloudformation_comprehensive/` |
| [Crossplane](crossplane.md) | `DefaultEngine (yaml)` | Y | - | - | Y | 7/7 | 7/7 | `tests/fixtures/ecosystems/crossplane_comprehensive/` |
| [Flux](flux.md) | `DefaultEngine (yaml)` | Y | - | - | - | 10/10 | 10/10 | `tests/fixtures/ecosystems/flux_comprehensive/` |
| [Helm](helm.md) | `DefaultEngine (yaml)` | Y | - | - | Y | 5/5 | 5/5 | `tests/fixtures/ecosystems/helm_comprehensive/` |
| [Kubernetes](kubernetes.md) | `DefaultEngine (yaml)` | Y | - | - | - | 6/6 | 6/6 | `tests/fixtures/ecosystems/kubernetes_comprehensive/` |
| [Kustomize](kustomize.md) | `DefaultEngine (yaml)` | Y | - | - | - | 4/4 | 4/4 | `tests/fixtures/ecosystems/kustomize_comprehensive/` |
| [Terraform](terraform.md) | `DefaultEngine (hcl)` | Y | Y | Y | Y | 7/7 | 7/7 | `tests/fixtures/ecosystems/terraform_comprehensive/` |
| [Terragrunt](terragrunt.md) | `DefaultEngine (hcl)` | Y | - | - | - | 3/3 | 3/3 | `tests/fixtures/ecosystems/terragrunt_comprehensive/` |

## CI/CD & Workflow Parsers

| Parser | Parser Class | Dispatch File | Graph Entities | Governance Edges | Fixture |
|--------|--------------|---------------|----------------|------------------|---------|
| [Atlantis](atlantis.md) | `DefaultEngine (yaml)` | `atlantis.yaml` | `AtlantisProject`, `AtlantisWorkflow` | `MANAGES`, `ATLANTIS_DEPENDS_ON`, `USES_WORKFLOW` | `tests/fixtures/ecosystems/terraform_comprehensive/atlantis.yaml` |
| [GitLab CI](gitlab-ci.md) | `DefaultEngine (yaml)` | `.gitlab-ci.yml`, `.gitlab-ci.yaml` | `GitlabPipeline`, `GitlabJob` | `DEFINES_JOB`, `NEEDS` | `tests/fixtures/ecosystems/terraform_comprehensive/.gitlab-ci.yml` |
