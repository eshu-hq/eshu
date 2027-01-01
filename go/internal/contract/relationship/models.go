// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package relationships implements evidence-backed relationship resolution
// for cross-repository and cross-entity dependency discovery.
package relationship

import (
	"crypto/sha1" // #nosec G505 -- non-cryptographic 16-char node-identity fingerprint, not a security primitive
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

// EvidenceKind classifies the origin of one piece of relationship evidence.
type EvidenceKind string

const (
	// EvidenceKindTerraformAppRepo is a Terraform app_repo reference.
	EvidenceKindTerraformAppRepo EvidenceKind = "TERRAFORM_APP_REPO"
	// EvidenceKindTerraformAppName is a Terraform app_name reference.
	EvidenceKindTerraformAppName EvidenceKind = "TERRAFORM_APP_NAME"
	// EvidenceKindTerraformGitHubRepo is a Terraform GitHub repository reference.
	EvidenceKindTerraformGitHubRepo EvidenceKind = "TERRAFORM_GITHUB_REPOSITORY"
	// EvidenceKindTerraformGitHubActions is a Terraform GitHub Actions subject reference.
	EvidenceKindTerraformGitHubActions EvidenceKind = "TERRAFORM_GITHUB_ACTIONS_REPOSITORY"
	// EvidenceKindTerraformConfigPath is a Terraform config path reference.
	EvidenceKindTerraformConfigPath EvidenceKind = "TERRAFORM_CONFIG_PATH"
	// EvidenceKindTerraformIAMPermission is a Terraform IAM permission reference.
	EvidenceKindTerraformIAMPermission EvidenceKind = "TERRAFORM_IAM_PERMISSION"
	// EvidenceKindTerraformRemoteState is a `data "terraform_remote_state"`
	// read resolved to the repository whose backend block owns that state
	// (issue #12701).
	EvidenceKindTerraformRemoteState EvidenceKind = "TERRAFORM_REMOTE_STATE"
	// EvidenceKindTerraformModuleSource is a Terraform or Terragrunt module source reference.
	EvidenceKindTerraformModuleSource EvidenceKind = "TERRAFORM_MODULE_SOURCE"
	// EvidenceKindTerragruntDependencyConfigPath is a Terragrunt dependency config_path reference.
	EvidenceKindTerragruntDependencyConfigPath EvidenceKind = "TERRAGRUNT_DEPENDENCY_CONFIG_PATH"
	// EvidenceKindTerragruntConfigAssetPath is a Terragrunt helper or local config asset reference.
	EvidenceKindTerragruntConfigAssetPath EvidenceKind = "TERRAGRUNT_CONFIG_ASSET_PATH"
	// EvidenceKindHelmChart is a Helm Chart.yaml reference.
	EvidenceKindHelmChart EvidenceKind = "HELM_CHART_REFERENCE"
	// EvidenceKindHelmValues is a Helm values reference.
	EvidenceKindHelmValues EvidenceKind = "HELM_VALUES_REFERENCE"
	// EvidenceKindArgoCDAppSource is an ArgoCD Application source reference.
	EvidenceKindArgoCDAppSource EvidenceKind = "ARGOCD_APPLICATION_SOURCE"
	// EvidenceKindArgoCDApplicationSetDiscovery is an ApplicationSet discovery reference.
	EvidenceKindArgoCDApplicationSetDiscovery EvidenceKind = "ARGOCD_APPLICATIONSET_DISCOVERY"
	// EvidenceKindArgoCDApplicationSetDeploySource is an ApplicationSet deploy-source reference.
	EvidenceKindArgoCDApplicationSetDeploySource EvidenceKind = "ARGOCD_APPLICATIONSET_DEPLOY_SOURCE"
	// EvidenceKindArgoCDApplicationSetTemplateSource is an ApplicationSet
	// template source recorded from the control repository to the deployed
	// repository. It covers the self-reference (the template source is the
	// generator's own config repository, where a deploy-source fact would be
	// a self-loop) and the control-config case (issue #7778: the generator
	// reads config from the control repository itself, so the fact names the
	// control repository as the config repository and carries no
	// self_reference flag).
	EvidenceKindArgoCDApplicationSetTemplateSource EvidenceKind = "ARGOCD_APPLICATIONSET_TEMPLATE_SOURCE"
	// EvidenceKindArgoCDDestinationPlatform is an ApplicationSet destination-platform reference.
	EvidenceKindArgoCDDestinationPlatform EvidenceKind = "ARGOCD_DESTINATION_PLATFORM"
	// EvidenceKindGitHubActionsReusableWorkflow is a reusable workflow repo reference.
	EvidenceKindGitHubActionsReusableWorkflow EvidenceKind = "GITHUB_ACTIONS_REUSABLE_WORKFLOW"
	// EvidenceKindGitHubActionsCheckoutRepository is an explicit checkout repo reference.
	EvidenceKindGitHubActionsCheckoutRepository EvidenceKind = "GITHUB_ACTIONS_CHECKOUT_REPOSITORY"
	// EvidenceKindGitHubActionsWorkflowInputRepository is an explicit repo-bearing workflow input reference.
	EvidenceKindGitHubActionsWorkflowInputRepository EvidenceKind = "GITHUB_ACTIONS_WORKFLOW_INPUT_REPOSITORY"
	// EvidenceKindGitHubActionsActionRepository is a step-level GitHub Action repository reference.
	EvidenceKindGitHubActionsActionRepository EvidenceKind = "GITHUB_ACTIONS_ACTION_REPOSITORY"
	// EvidenceKindGitHubActionsLocalReusableWorkflow is a repo-local reusable workflow reference.
	EvidenceKindGitHubActionsLocalReusableWorkflow EvidenceKind = "GITHUB_ACTIONS_LOCAL_REUSABLE_WORKFLOW"
	// EvidenceKindJenkinsSharedLibrary is a Jenkins shared library reference.
	EvidenceKindJenkinsSharedLibrary EvidenceKind = "JENKINS_SHARED_LIBRARY"
	// EvidenceKindJenkinsGitHubRepository is an explicit GitHub repo URL inside Jenkins automation.
	EvidenceKindJenkinsGitHubRepository EvidenceKind = "JENKINS_GITHUB_REPOSITORY"
	// EvidenceKindDockerComposeBuildContext is a Compose build context repo reference.
	EvidenceKindDockerComposeBuildContext EvidenceKind = "DOCKER_COMPOSE_BUILD_CONTEXT"
	// EvidenceKindDockerComposeImage is a Compose image repo reference.
	EvidenceKindDockerComposeImage EvidenceKind = "DOCKER_COMPOSE_IMAGE"
	// EvidenceKindDockerComposeDependsOn is a Compose service dependency reference.
	EvidenceKindDockerComposeDependsOn EvidenceKind = "DOCKER_COMPOSE_DEPENDS_ON"
	// EvidenceKindDockerfileSourceLabel is an explicit repo-bearing Dockerfile source label reference.
	EvidenceKindDockerfileSourceLabel EvidenceKind = "DOCKERFILE_SOURCE_LABEL"
	// EvidenceKindKustomizeResource is a Kustomize resource reference.
	EvidenceKindKustomizeResource EvidenceKind = "KUSTOMIZE_RESOURCE_REFERENCE"
	// EvidenceKindKustomizeHelmChart is a Kustomize Helm chart reference.
	EvidenceKindKustomizeHelmChart EvidenceKind = "KUSTOMIZE_HELM_CHART_REFERENCE"
	// EvidenceKindKustomizeImage is a Kustomize image reference.
	EvidenceKindKustomizeImage EvidenceKind = "KUSTOMIZE_IMAGE_REFERENCE"
	// EvidenceKindAnsibleRoleReference is an Ansible playbook role reference.
	EvidenceKindAnsibleRoleReference EvidenceKind = "ANSIBLE_ROLE_REFERENCE"
	// EvidenceKindCloudFormationTemplateURL is a CloudFormation resource
	// TemplateURL reference (for example AWS::CloudFormation::Stack or
	// AWS::Serverless::Application) pointing at a template-owning repository.
	EvidenceKindCloudFormationTemplateURL EvidenceKind = "CLOUDFORMATION_TEMPLATE_URL"
	// EvidenceKindCloudFormationCrossStackImport is a CloudFormation
	// Fn::ImportValue cross-stack import resolved to the unique exporting
	// repository via cloudformation_cross_stack_exports.
	EvidenceKindCloudFormationCrossStackImport EvidenceKind = "CLOUDFORMATION_CROSS_STACK_IMPORT"
	// EvidenceKindPackerAnsiblePlaybook is a Packer ansible provisioner
	// playbook_file or role_paths reference pointing at an Ansible repository.
	EvidenceKindPackerAnsiblePlaybook EvidenceKind = "PACKER_ANSIBLE_PLAYBOOK"
	// EvidenceKindPackerBaseAMI is a Packer source_ami or source_ami_filter
	// reference linking an AMI build repository to a base AMI repository.
	EvidenceKindPackerBaseAMI EvidenceKind = "PACKER_BASE_AMI"
	// EvidenceKindPuppetModuleReference is a Puppetfile module git-source
	// reference; the named module is owned by the target repository.
	EvidenceKindPuppetModuleReference EvidenceKind = "PUPPET_MODULE_REFERENCE"
	// EvidenceKindChefCookbookDependency is a Berksfile cookbook git-source
	// dependency; the named cookbook is owned by the target repository.
	EvidenceKindChefCookbookDependency EvidenceKind = "CHEF_COOKBOOK_DEPENDENCY"
	// EvidenceKindSaltFormulaReference is a Salt gitfs_remotes formula git-source
	// reference; the named formula repository is owned by the target repository.
	EvidenceKindSaltFormulaReference EvidenceKind = "SALT_FORMULA_REFERENCE"
	// EvidenceKindGCPCloudRelationship is a supported GCP provider relationship
	// whose source and target resource identities each resolve to one catalog
	// repository.
	EvidenceKindGCPCloudRelationship EvidenceKind = "GCP_CLOUD_RELATIONSHIP"
	// EvidenceKindHelmTemplateValueReference is a Helm chart template `.Values.<path>`
	// reference: a `{{ .Values.<dotted.path> }}` usage in a templates/*.yaml
	// manifest resolves to the matching leaf key defined in the chart's
	// values.yaml. It isolates the intra-chart usage->definition REFERENCES edge
	// from the code-symbol REFERENCES edges that share the edge type.
	EvidenceKindHelmTemplateValueReference EvidenceKind = "HELM_TEMPLATE_VALUE_REFERENCE"
	// EvidenceKindFluxGitRepositorySource is a cross-repository DEPLOYS_FROM
	// edge from a Flux GitRepository's spec.url resolving, by STRICT
	// repositoryidentity.NormalizeRemoteURL equality against the target
	// repository's catalog RemoteURL, to exactly one repository (issue #5483
	// C2). Never a fuzzy match: an unresolved or ambiguous url produces no
	// evidence, only an honest tally.
	EvidenceKindFluxGitRepositorySource EvidenceKind = "FLUX_GIT_REPOSITORY_SOURCE"
	// EvidenceKindCrossplanePackageInstall is a cross-repository DEPLOYS_FROM
	// edge from a pkg.crossplane.io Configuration, Provider, or Function
	// object's spec.package OCI reference to the repository that builds the
	// package (issue #12641). The reference resolves only by exact
	// owner/name repo_slug equality, or by exact repository-name equality for
	// a host-less single-segment or ECR reference, to exactly one catalog
	// repository; an unresolved or ambiguous reference produces no evidence.
	EvidenceKindCrossplanePackageInstall EvidenceKind = "CROSSPLANE_PACKAGE_INSTALL"
	// EvidenceKindCrossplanePackageDependency is a cross-repository DEPENDS_ON
	// edge from a Crossplane package's meta.pkg.crossplane.io metadata
	// (crossplane.yaml) spec.dependsOn entry to the repository that builds the
	// depended-on package (issue #12641), resolved under the same fail-closed
	// rules as EvidenceKindCrossplanePackageInstall.
	EvidenceKindCrossplanePackageDependency EvidenceKind = "CROSSPLANE_PACKAGE_DEPENDENCY"
	// EvidenceKindNpmManifestDependency is a cross-repository DEPENDS_ON edge
	// from a package.json dependency entry resolved to a unique in-tree npm
	// package owner repository (issue #12707).
	EvidenceKindNpmManifestDependency EvidenceKind = "NPM_MANIFEST_DEPENDENCY"
	// EvidenceKindMavenManifestDependency is a cross-repository DEPENDS_ON edge
	// from a pom.xml dependency entry resolved to a unique in-tree Maven
	// coordinate owner repository (issue #12707).
	EvidenceKindMavenManifestDependency EvidenceKind = "MAVEN_MANIFEST_DEPENDENCY"
	// EvidenceKindComposerManifestDependency is a cross-repository DEPENDS_ON
	// edge from a composer.json require/require-dev entry resolved to a unique
	// in-tree Composer package owner repository (issue #12707).
	EvidenceKindComposerManifestDependency EvidenceKind = "COMPOSER_MANIFEST_DEPENDENCY"
	// EvidenceKindPyPIManifestDependency is a cross-repository DEPENDS_ON edge
	// from a pyproject.toml dependency entry resolved to a unique in-tree PyPI
	// PEP 503 package owner repository (issue #12707).
	EvidenceKindPyPIManifestDependency EvidenceKind = "PYPI_MANIFEST_DEPENDENCY"
)

// RelationshipType classifies the kind of link between two entities.
type RelationshipType string

// These resolution relationship types delegate to the central edge-type
// registry so the resolver and the graph write/read paths share one source of
// truth for each relationship-type string. The string values stay byte-identical
// to the graph-wire contract.
const (
	// RelDeploysFrom indicates the source deploys artifacts from the target.
	RelDeploysFrom RelationshipType = RelationshipType(edgetype.DeploysFrom)
	// RelDiscoversConfigIn indicates the source discovers config in the target.
	RelDiscoversConfigIn RelationshipType = RelationshipType(edgetype.DiscoversConfigIn)
	// RelRunsOn indicates the source runs on the target platform.
	RelRunsOn RelationshipType = RelationshipType(edgetype.RunsOn)
	// RelProvisionsDependencyFor indicates the source provisions infra for the target.
	RelProvisionsDependencyFor RelationshipType = RelationshipType(edgetype.ProvisionsDependencyFor)
	// RelDependsOn is a generic dependency relationship.
	RelDependsOn RelationshipType = RelationshipType(edgetype.DependsOn)
	// RelUsesModule indicates the source consumes a target module repository.
	RelUsesModule RelationshipType = RelationshipType(edgetype.UsesModule)
	// RelReadsConfigFrom indicates the source is granted read access to target config.
	RelReadsConfigFrom RelationshipType = RelationshipType(edgetype.ReadsConfigFrom)
)

// ResolutionSource classifies how a resolved relationship was determined.
type ResolutionSource string

const (
	// ResolutionSourceInferred means the relationship was resolved from evidence.
	ResolutionSourceInferred ResolutionSource = "inferred"
	// ResolutionSourceAssertion means the relationship was explicitly asserted.
	ResolutionSourceAssertion ResolutionSource = "assertion"
)

// EvidenceFact is one raw observed fact supporting a relationship candidate.
type EvidenceFact struct {
	EvidenceKind     EvidenceKind
	RelationshipType RelationshipType
	SourceRepoID     string
	TargetRepoID     string
	SourceEntityID   string
	TargetEntityID   string
	Confidence       float64
	Rationale        string
	Details          map[string]any
}

// Assertion is one explicit human or control-plane assertion about a relationship.
type Assertion struct {
	SourceRepoID     string
	TargetRepoID     string
	SourceEntityID   string
	TargetEntityID   string
	RelationshipType RelationshipType
	Decision         string // "assert" or "reject"
	Reason           string
	Actor            string
}

// Candidate is one machine-generated relationship candidate built from evidence.
type Candidate struct {
	SourceRepoID     string
	TargetRepoID     string
	SourceEntityID   string
	TargetEntityID   string
	RelationshipType RelationshipType
	Confidence       float64
	EvidenceCount    int
	Rationale        string
	Details          map[string]any
	// SourceRevision and FirstPartyRefVersion (#5441) are typed accessors for
	// two specific EvidenceFact.Details values, aggregated across the
	// candidate's evidence facts by aggregateCandidate (resolver.go) and
	// evidenceFactSourceRevision/evidenceFactFirstPartyRefVersion
	// (evidence_edge_fields.go). They are typed struct fields rather than
	// nested map keys deliberately: the untyped-map version of this data
	// (ResolvedRelationship.Details, which carries only "evidence_kinds" and
	// "evidence_preview" — see aggregateCandidate) let a wrong assumption
	// about which Details map held this data ship uncaught, because nothing
	// compile-checked the read site. Empty when no evidence fact in this
	// candidate carries a value for that field.
	//
	// A third field, DestinationNamespace, was deliberately removed before
	// merge (#5441): its only evidence producer
	// (yaml_iac_evidence.go's appendDestinationPlatformEvidence) attaches
	// destination_namespace to a RelRunsOn fact targeting a Platform entity,
	// never to a fact of one of the five widened relationship types, so it
	// would have shipped as a permanently-empty property with no producer.
	// Fixing it needs a real cross-candidate join
	// (DEPLOYS_FROM.TargetRepoID == RUNS_ON.SourceRepoID, proven by a
	// from-scratch DiscoverEvidence -> Resolve probe), which is out of scope
	// here; tracked as a follow-up rather than shipped as a lie.
	SourceRevision       string
	FirstPartyRefVersion string
}

// ResolvedRelationship is one canonical relationship emitted by the resolver.
type ResolvedRelationship struct {
	SourceRepoID     string
	TargetRepoID     string
	SourceEntityID   string
	TargetEntityID   string
	RelationshipType RelationshipType
	Confidence       float64
	EvidenceCount    int
	Rationale        string
	ResolutionSource ResolutionSource
	Details          map[string]any
	// SourceRevision and FirstPartyRefVersion (#5441) mirror the
	// identically-named Candidate fields; candidateToResolved (resolver.go)
	// copies them straight through. Assertion-sourced resolved relationships
	// (applyExplicitAssertions) never populate them — an explicit
	// human/control-plane assertion carries no evidence-derived
	// revision/ref, so they stay "". See the Candidate doc comment for why
	// there is no DestinationNamespace field here.
	SourceRevision       string
	FirstPartyRefVersion string
}

// ResolvedRelationshipID builds the durable Postgres identity for a resolved
// relationship in a generation. The digest inputs are exactly the unique-index
// identity enforced by resolved_relationships_identity_idx
// (generation_id, COALESCE(source_entity_id, source_repo_id),
// COALESCE(target_entity_id, target_repo_id), relationship_type), so the id is
// a pure function of that identity: a re-run that assigns different slice
// ordinals to the same identities computes the same ids, and a new identity
// cannot reuse a stored id (#8299). There is deliberately no ordinal input.
// Stored rows are never rewritten: insertResolvedSQL is ON CONFLICT on the
// identity with DO NOTHING and nothing UPDATEs resolved_relationships, so rows
// written by the pre-#8299 ordinal digest keep their stored ids and the #8283
// fingerprint (a hash of stored resolved_id sets) cannot change for an
// existing identity.
func ResolvedRelationshipID(generationID string, r ResolvedRelationship) string {
	return relationshipDigest(
		"resolved", generationID,
		entityIdentity(r.SourceEntityID, r.SourceRepoID),
		entityIdentity(r.TargetEntityID, r.TargetRepoID),
		string(r.RelationshipType),
	)
}

// Generation tracks one resolution generation lifecycle.
type Generation struct {
	GenerationID string
	Scope        string
	RunID        string
	Status       string
}

// entityIdentity returns an entity identity from entity ID or repository ID.
func entityIdentity(entityID, repoID string) string {
	if entityID != "" {
		return entityID
	}
	return repoID
}

// relationshipDigest mirrors the storage-layer digest contract for relationship
// identifiers that need to be generated before persistence.
func relationshipDigest(prefix string, parts ...string) string {
	normalized := make([]string, len(parts))
	for i, part := range parts {
		if part == "" {
			normalized[i] = "<none>"
		} else {
			normalized[i] = part
		}
	}
	h := sha1.New() // #nosec G401 -- non-cryptographic node-identity fingerprint digest, not a security primitive
	h.Write([]byte(strings.Join(normalized, "\n")))
	digest := hex.EncodeToString(h.Sum(nil))[:16]
	return fmt.Sprintf("%s_%s", prefix, digest)
}
