// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package edgetype

// EdgeType is a Cypher graph relationship (edge) type. Its string value is the
// exact relationship type emitted in Cypher and MUST remain byte-identical to
// the historical literal it replaces.
type EdgeType string

// String returns the raw Cypher relationship type string.
func (e EdgeType) String() string { return string(e) }

const (
	// AffectedBy is the "AFFECTED_BY" graph relationship type (a Repository
	// to the AdvisoryGroup anchor whose qualifying winners cover one of its
	// packages, issue #10411). The edge is existence-only with package_id as
	// its identity property; the reducer advisory_group_projection domain
	// owns every write and retract.
	AffectedBy EdgeType = "AFFECTED_BY"
	// Affects is the "AFFECTS" graph relationship type (a normalized
	// :CloudSecurityFinding node to each correlated :CloudResource node
	// within the same account/scope, #12405).
	Affects EdgeType = "AFFECTS"
	// Aliases is the "ALIASES" graph relationship type.
	Aliases EdgeType = "ALIASES"
	// AllowsEgress is the "ALLOWS_EGRESS" graph relationship type.
	AllowsEgress EdgeType = "ALLOWS_EGRESS"
	// AllowsIngress is the "ALLOWS_INGRESS" graph relationship type.
	AllowsIngress EdgeType = "ALLOWS_INGRESS"
	// AppliedAs is the "APPLIED_AS" graph relationship type associating a
	// TerraformStateResource node with the CloudResource node it applied via
	// exact ARN match.
	AppliedAs EdgeType = "APPLIED_AS"
	// AppliedFromModule is the "APPLIED_FROM_MODULE" graph relationship type
	// bridging a module-prefixed TerraformStateResource node to its owning
	// TerraformModule node.
	AppliedFromModule EdgeType = "APPLIED_FROM_MODULE"
	// AWSLambdaFunctionUsesImage is the "AWS_lambda_function_uses_image" graph
	// relationship type (issue #5450): a Lambda function CloudResource node to
	// the digest-addressed ContainerImage it runs, resolved from the
	// lambda_function_uses_image aws_relationship fact's exact
	// registry+repository@digest resolved_image_uri. Case-preserving (not
	// upper-snake-case like most edge types) because it shares the
	// AWS_<raw relationship_type> Cypher-token convention the sibling
	// CloudResourceEdgeWriter's dynamic per-relationship-type edges already
	// use (issue #805),
	// which this domain's closed single-member vocabulary fixes as a constant
	// rather than deriving it per row.
	AWSLambdaFunctionUsesImage EdgeType = "AWS_lambda_function_uses_image"
	// AtlantisDependsOn is the "ATLANTIS_DEPENDS_ON" graph relationship type (an
	// Atlantis project to a sibling project it declares in depends_on). It is
	// deliberately distinct from DependsOn so Atlantis apply-ordering is not
	// conflated with repository/package dependency edges by label-agnostic
	// DEPENDS_ON traversals.
	AtlantisDependsOn EdgeType = "ATLANTIS_DEPENDS_ON"
	// BuiltFrom is the "BUILT_FROM" graph relationship type (a ContainerImage
	// to the Repository supported as its build source, issue #5457). Canonical
	// relationship identity includes scope_id and evidence_source (#5827), so
	// independent domains can assert the same endpoint pair without collapsing
	// ownership or deleting one another during scoped retraction. Each writer
	// must use a stable, domain-owned evidence source and retract only that
	// identity. The original ci_cd_run_correlation projection was rescinded
	// before this isolation existed; its historical reasoning is recorded in
	// (#5428).
	BuiltFrom EdgeType = "BUILT_FROM"
	// Calls is the "CALLS" graph relationship type.
	Calls EdgeType = "CALLS"
	// CanAssume is the "CAN_ASSUME" graph relationship type.
	CanAssume EdgeType = "CAN_ASSUME"
	// CanEscalateTo is the "CAN_ESCALATE_TO" graph relationship type.
	CanEscalateTo EdgeType = "CAN_ESCALATE_TO"
	// CanPerform is the "CAN_PERFORM" graph relationship type.
	CanPerform EdgeType = "CAN_PERFORM"
	// CanPerformBroad is the "CAN_PERFORM_BROAD" graph relationship type
	// associating an AWS IAM principal :CloudResource node with an
	// :IAMWildcardScope node representing a wildcard, admin, service-full,
	// resource-wildcard, or negated-selector permission (#12305).
	CanPerformBroad EdgeType = "CAN_PERFORM_BROAD"
	// CanReachLaterally is the "CAN_REACH_LATERALLY" graph relationship type
	// projected from evaluated VPC/peering/Transit Gateway/endpoint security
	// group reachability.
	CanReachLaterally EdgeType = "CAN_REACH_LATERALLY"
	// Contains is the "CONTAINS" graph relationship type.
	Contains EdgeType = "CONTAINS"
	// CorrelatesDeployableUnit is the "CORRELATES_DEPLOYABLE_UNIT" graph relationship type.
	CorrelatesDeployableUnit EdgeType = "CORRELATES_DEPLOYABLE_UNIT"
	// DeclaresCodeowner is the "DECLARES_CODEOWNER" graph relationship type (a
	// Repository to the CodeownerTeam a CODEOWNERS rule pattern names as
	// owner, issue #5419 Phase 3).
	DeclaresCodeowner EdgeType = "DECLARES_CODEOWNER"
	// DeclaresRuntime is the "DECLARES_RUNTIME" graph relationship type (a
	// Repository to a RuntimeDeclaration node, one per runtime version a file
	// in that repository declares, issue #8816).
	DeclaresRuntime EdgeType = "DECLARES_RUNTIME"
	// DeclaresDependency is the "DECLARES_DEPENDENCY" graph relationship type.
	DeclaresDependency EdgeType = "DECLARES_DEPENDENCY"
	// Defines is the "DEFINES" graph relationship type.
	Defines EdgeType = "DEFINES"
	// DefinesJob is the "DEFINES_JOB" graph relationship type (a GitLab CI
	// pipeline to a job it declares in .gitlab-ci.yml). It is deliberately
	// distinct from the code-symbol-scoped Defines so a pipeline-to-job edge is
	// never conflated with a code DEFINES traversal.
	DefinesJob EdgeType = "DEFINES_JOB"
	// DependsOn is the "DEPENDS_ON" graph relationship type.
	DependsOn EdgeType = "DEPENDS_ON"
	// DependsOnPackage is the "DEPENDS_ON_PACKAGE" graph relationship type.
	DependsOnPackage EdgeType = "DEPENDS_ON_PACKAGE"
	// DeploymentSource is the "DEPLOYMENT_SOURCE" graph relationship type.
	DeploymentSource EdgeType = "DEPLOYMENT_SOURCE"
	// DeploysFrom is the "DEPLOYS_FROM" graph relationship type.
	DeploysFrom EdgeType = "DEPLOYS_FROM"
	// DerivedFrom is the "DERIVED_FROM" graph relationship type (a built
	// ContainerImage to the base ContainerImage its repository's Dockerfile
	// declared, issue #5460). Both endpoints are matched by digest, so the edge
	// is projected only when the child and the base each resolve to an exact
	// digest, per docs/internal/design/5472-graph-projection-policy.md.
	DerivedFrom EdgeType = "DERIVED_FROM"
	// DerivedOwnedBy is the "DERIVED_OWNED_BY" graph relationship type (issue
	// #12462): a CloudResource or OciRegistryRepository node to the owning
	// Repository inferred through deterministic derived provenance tiers
	// (workflow ECR build/push target, exact OCI BUILT_FROM, Lambda image
	// provenance, IaC declaration, or non-shared GitOps workload bridge).
	// Canonical identity includes scope_id and evidence_source, and every edge
	// stamps source_confidence = 'derived' and provenance_tier =
	// 'derived_ownership' so exact-only readers can fence it cleanly.
	DerivedOwnedBy EdgeType = "DERIVED_OWNED_BY"
	// DiscoversConfigIn is the "DISCOVERS_CONFIG_IN" graph relationship type.
	DiscoversConfigIn EdgeType = "DISCOVERS_CONFIG_IN"
	// Documents is the "DOCUMENTS" graph relationship type.
	Documents EdgeType = "DOCUMENTS"
	// EvidencesRepositoryRelationship is the "EVIDENCES_REPOSITORY_RELATIONSHIP" graph relationship type.
	EvidencesRepositoryRelationship EdgeType = "EVIDENCES_REPOSITORY_RELATIONSHIP"
	// Executes is the "EXECUTES" graph relationship type.
	Executes EdgeType = "EXECUTES"
	// ExecutesShell is the "EXECUTES_SHELL" graph relationship type.
	ExecutesShell EdgeType = "EXECUTES_SHELL"
	// Explains is the "EXPLAINS" graph relationship type.
	Explains EdgeType = "EXPLAINS"
	// ExposedVia is the "EXPOSED_VIA" graph relationship type associating a
	// backend :CloudResource (for example an EC2 instance or ASG-backed node)
	// with the internet-facing entry-point :CloudResource (ALB, NLB,
	// CloudFront, or API Gateway) through which it is indirectly reachable
	// (#12305).
	ExposedVia EdgeType = "EXPOSED_VIA"
	// ExposesEndpoint is the "EXPOSES_ENDPOINT" graph relationship type.
	ExposesEndpoint EdgeType = "EXPOSES_ENDPOINT"
	// ExtendsBase is the "EXTENDS_BASE" graph relationship type (issue #5445
	// slice 3: a Kustomize overlay's KustomizeOverlay node to the
	// KustomizeOverlay node of a local (same-repo, non-remote) base directory
	// it declares via the deprecated `bases:` field or a directory-shaped
	// `resources:` entry). Same-repo only: a remote Kustomize base resolves
	// through the existing cross-repo DEPLOYS_FROM evidence path instead
	// (go/internal/relationships/kustomize_yaml_evidence.go), never this edge.
	// Many-to-many and cycle-tolerant by construction (Kustomize does not
	// forbid a base cycle at parse time), so any future [:EXTENDS_BASE*]
	// variable-length traversal MUST bound its depth explicitly; an
	// unbounded traversal over a cyclic overlay graph does not terminate.
	ExtendsBase EdgeType = "EXTENDS_BASE"
	// FrontedBy is the "FRONTED_BY" graph relationship type (an origin or edge
	// target fronted by a Cloudflare zone, DNS record, or Zero Trust surface,
	// issue #12301).
	FrontedBy EdgeType = "FRONTED_BY"
	// GrantsAccessTo is the "GRANTS_ACCESS_TO" graph relationship type.
	GrantsAccessTo EdgeType = "GRANTS_ACCESS_TO"
	// HandlesRoute is the "HANDLES_ROUTE" graph relationship type.
	HandlesRoute EdgeType = "HANDLES_ROUTE"
	// HasAppliedRouting is the "HAS_APPLIED_ROUTING" graph relationship type.
	HasAppliedRouting EdgeType = "HAS_APPLIED_ROUTING"
	// HasArtifact is the "HAS_ARTIFACT" graph relationship type: a
	// PackageVersion to its published PackageArtifact (#5458).
	HasArtifact EdgeType = "HAS_ARTIFACT"
	// HasColumn is the "HAS_COLUMN" graph relationship type.
	HasColumn EdgeType = "HAS_COLUMN"
	// HasDeploymentEvidence is the "HAS_DEPLOYMENT_EVIDENCE" graph relationship type.
	HasDeploymentEvidence EdgeType = "HAS_DEPLOYMENT_EVIDENCE"
	// HasIntendedRouting is the "HAS_INTENDED_ROUTING" graph relationship type.
	HasIntendedRouting EdgeType = "HAS_INTENDED_ROUTING"
	// HasLiveRouting is the "HAS_LIVE_ROUTING" graph relationship type.
	HasLiveRouting EdgeType = "HAS_LIVE_ROUTING"
	// HasParameter is the "HAS_PARAMETER" graph relationship type.
	HasParameter EdgeType = "HAS_PARAMETER"
	// HasRegistryEvent is the "HAS_REGISTRY_EVENT" graph relationship type: a
	// PackageVersion to one source-reported registry lifecycle event
	// (publish/yank/unyank/deprecate/delete/unlist) scoped to that version
	// (#5458).
	HasRegistryEvent EdgeType = "HAS_REGISTRY_EVENT"
	// HasRole is the "HAS_ROLE" graph relationship type.
	HasRole EdgeType = "HAS_ROLE"
	// HasTaintEvidence is the "HAS_TAINT_EVIDENCE" graph relationship type.
	HasTaintEvidence EdgeType = "HAS_TAINT_EVIDENCE"
	// HasVersion is the "HAS_VERSION" graph relationship type.
	HasVersion EdgeType = "HAS_VERSION"
	// HelmValueReference is the "HELM_VALUE_REFERENCE" graph relationship type:
	// a Helm chart template `.Values.<path>` usage references the matching
	// values.yaml leaf definition. Dedicated (not the shared REFERENCES type) so
	// the full-refresh retract's delete-index stays small (#4476).
	HelmValueReference EdgeType = "HELM_VALUE_REFERENCE"
	// Implements is the "IMPLEMENTS" graph relationship type.
	Implements EdgeType = "IMPLEMENTS"
	// Imports is the "IMPORTS" graph relationship type.
	Imports EdgeType = "IMPORTS"
	// InZone is the "IN_ZONE" graph relationship type (a DNSRecord node in the
	// CloudResource DNS hosted zone / managed zone it belongs to, #12224).
	InZone EdgeType = "IN_ZONE"
	// Indexes is the "INDEXES" graph relationship type.
	Indexes EdgeType = "INDEXES"
	// Inherits is the "INHERITS" graph relationship type.
	Inherits EdgeType = "INHERITS"
	// InstanceOf is the "INSTANCE_OF" graph relationship type.
	InstanceOf EdgeType = "INSTANCE_OF"
	// Instantiates is the "INSTANTIATES" graph relationship type.
	Instantiates EdgeType = "INSTANTIATES"
	// InvokesCloudAction is the "INVOKES_CLOUD_ACTION" graph relationship type.
	InvokesCloudAction EdgeType = "INVOKES_CLOUD_ACTION"
	// InvolvesResource is the "INVOLVES_RESOURCE" graph relationship type
	// associating a Phase 3 :ToxicCombinationFinding node with each participating
	// :CloudResource node (e.g., target host, entry point, IAM role, #12306).
	InvolvesResource EdgeType = "INVOLVES_RESOURCE"
	// LogsTo is the "LOGS_TO" graph relationship type.
	LogsTo EdgeType = "LOGS_TO"
	// Manages is the "MANAGES" graph relationship type (an Atlantis project to the
	// Terraform Directory it plans/applies).
	Manages EdgeType = "MANAGES"
	// MapsToTable is the "MAPS_TO_TABLE" graph relationship type.
	MapsToTable EdgeType = "MAPS_TO_TABLE"
	// MatchesState is the "MATCHES_STATE" graph relationship type (#5443: a
	// config-declared TerraformResource to the TerraformStateResource it
	// matches by exact address equality).
	MatchesState EdgeType = "MATCHES_STATE"
	// Needs is the "NEEDS" graph relationship type (a GitLab CI job to a sibling
	// job it declares in needs/dependencies, resolved within the same
	// .gitlab-ci.yml). It is distinct from DependsOn so CI job ordering is never
	// conflated with repository/package dependency edges.
	Needs EdgeType = "NEEDS"
	// Migrates is the "MIGRATES" graph relationship type.
	Migrates EdgeType = "MIGRATES"
	// Overrides is the "OVERRIDES" graph relationship type.
	Overrides EdgeType = "OVERRIDES"
	// PinsSubmodule is the "PINS_SUBMODULE" graph relationship type (a parent
	// Repository to the Repository it pins as a git submodule at a specific
	// commit SHA, issue #5420).
	PinsSubmodule EdgeType = "PINS_SUBMODULE"
	// ProvisionsDependencyFor is the "PROVISIONS_DEPENDENCY_FOR" graph relationship type.
	ProvisionsDependencyFor EdgeType = "PROVISIONS_DEPENDENCY_FOR"
	// ProvisionsPlatform is the "PROVISIONS_PLATFORM" graph relationship type.
	ProvisionsPlatform EdgeType = "PROVISIONS_PLATFORM"
	// ReportedWith is the "REPORTED_WITH" graph relationship type (an
	// SSMHostApplication observation node to the SSMHostPlatform node admitted
	// for its host in the same generation within the cross-type skew bound,
	// eshu-hq/eshu#9558). Observations, never findings: no vulnerability or
	// supply-chain semantics may be read from this edge.
	ReportedWith EdgeType = "REPORTED_WITH"
	// Publishes is the "PUBLISHES" graph relationship type (a Repository to
	// the Package or PackageVersion its package-ownership or
	// package-publication correlation decision resolved as source, issue
	// #5457). See docs/internal/design/5472-graph-projection-policy.md.
	Publishes EdgeType = "PUBLISHES"
	// QueriesTable is the "QUERIES_TABLE" graph relationship type.
	QueriesTable EdgeType = "QUERIES_TABLE"
	// ReadsCloudResource is the "READS_CLOUD_RESOURCE" graph relationship type
	// associating a Terraform data-source state resource with the live
	// CloudResource node it reads.
	ReadsCloudResource EdgeType = "READS_CLOUD_RESOURCE"
	// ReadsConfigFrom is the "READS_CONFIG_FROM" graph relationship type.
	ReadsConfigFrom EdgeType = "READS_CONFIG_FROM"
	// ReadsFrom is the "READS_FROM" graph relationship type.
	ReadsFrom EdgeType = "READS_FROM"
	// ReadsRemoteState is the "READS_REMOTE_STATE" graph relationship type
	// associating a terraform_remote_state state resource with the target
	// TerraformBackend node whose state outputs it reads.
	ReadsRemoteState EdgeType = "READS_REMOTE_STATE"
	// ReconcilesFrom is the "RECONCILES_FROM" graph relationship type (a Flux
	// Kustomization to the GitRepository/OCIRepository/Bucket source CR its
	// spec.sourceRef resolves to, issue #5360 PR B).
	ReconcilesFrom EdgeType = "RECONCILES_FROM"
	// References is the "REFERENCES" graph relationship type.
	References EdgeType = "REFERENCES"
	// ReferencesTable is the "REFERENCES_TABLE" graph relationship type.
	ReferencesTable EdgeType = "REFERENCES_TABLE"
	// RepoContains is the "REPO_CONTAINS" graph relationship type.
	RepoContains EdgeType = "REPO_CONTAINS"
	// RoutesTo is the "ROUTES_TO" graph relationship type (a DNSRecord node to
	// the exact CloudResource target endpoint it resolves to, #12224).
	RoutesTo EdgeType = "ROUTES_TO"
	// RunsImage is the "RUNS_IMAGE" graph relationship type.
	RunsImage EdgeType = "RUNS_IMAGE"
	// RunsIn is the "RUNS_IN" graph relationship type.
	RunsIn EdgeType = "RUNS_IN"
	// RunsOn is the "RUNS_ON" graph relationship type.
	RunsOn EdgeType = "RUNS_ON"
	// SameName is the "SAME_NAME" graph relationship type (a Workload to
	// the same-named Workload in another repository, issue #5385: the
	// collision edge that keeps split siblings discoverable after the
	// repository-scoped re-key).
	SameName EdgeType = "SAME_NAME"
	// SatisfiedBy is the "SATISFIED_BY" graph relationship type.
	SatisfiedBy EdgeType = "SATISFIED_BY"
	// SecretsIamAssumesIamRole is the "SECRETS_IAM_ASSUMES_IAM_ROLE" graph relationship type.
	SecretsIamAssumesIamRole EdgeType = "SECRETS_IAM_ASSUMES_IAM_ROLE" // #nosec G101 -- graph edge-type label constant, not a credential
	// SecretsIamAuthenticatesToVaultRole is the "SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE" graph relationship type.
	SecretsIamAuthenticatesToVaultRole EdgeType = "SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE" // #nosec G101 -- graph edge-type label constant, not a credential
	// SecretsIamGrantsSecretRead is the "SECRETS_IAM_GRANTS_SECRET_READ" graph relationship type.
	SecretsIamGrantsSecretRead EdgeType = "SECRETS_IAM_GRANTS_SECRET_READ"
	// SecretsIamUsesServiceAccount is the "SECRETS_IAM_USES_SERVICE_ACCOUNT" graph relationship type.
	SecretsIamUsesServiceAccount EdgeType = "SECRETS_IAM_USES_SERVICE_ACCOUNT"
	// SecretsIamUsesVaultPolicy is the "SECRETS_IAM_USES_VAULT_POLICY" graph relationship type.
	SecretsIamUsesVaultPolicy EdgeType = "SECRETS_IAM_USES_VAULT_POLICY"
	// TagCorrelatedWith is the "TAG_CORRELATED_WITH" graph relationship type
	// linking a TerraformStateResource node to a uniquely tag-matched
	// CloudResource node (enforced via per-cloud-intent-scope 1:1 bipartite
	// matching with confidence < 0.80 and explicit candidate provenance).
	TagCorrelatedWith EdgeType = "TAG_CORRELATED_WITH"
	// TaintFlowsTo is the "TAINT_FLOWS_TO" graph relationship type.
	TaintFlowsTo EdgeType = "TAINT_FLOWS_TO"
	// TargetsEnvironment is the "TARGETS_ENVIRONMENT" graph relationship type.
	TargetsEnvironment EdgeType = "TARGETS_ENVIRONMENT"
	// To is the "TO" graph relationship type.
	To EdgeType = "TO"
	// TracksState is the "TRACKS_STATE" graph relationship type (a
	// TerraformBackend block node to the TerraformStateResource nodes whose
	// remote/local state it tracks).
	TracksState EdgeType = "TRACKS_STATE"
	// Triggers is the "TRIGGERS" graph relationship type.
	Triggers EdgeType = "TRIGGERS"
	// TriggersOn is the "TRIGGERS_ON" graph relationship type.
	TriggersOn EdgeType = "TRIGGERS_ON"
	// WritesTo is the "WRITES_TO" graph relationship type.
	WritesTo EdgeType = "WRITES_TO"
	// Uses is the "USES" graph relationship type.
	Uses EdgeType = "USES"
	// UsesMetaclass is the "USES_METACLASS" graph relationship type.
	UsesMetaclass EdgeType = "USES_METACLASS"
	// UsesModule is the "USES_MODULE" graph relationship type.
	UsesModule EdgeType = "USES_MODULE"
	// UsesProfile is the "USES_PROFILE" graph relationship type.
	UsesProfile EdgeType = "USES_PROFILE"
	// UsesWorkflow is the "USES_WORKFLOW" graph relationship type (an Atlantis
	// project to the custom workflow it names).
	UsesWorkflow EdgeType = "USES_WORKFLOW"
)

// registered lists every edge type known to the registry. Order is not
// significant; All returns a defensive copy.
var registered = []EdgeType{
	AffectedBy, Affects, AWSLambdaFunctionUsesImage,
	Aliases, AllowsEgress, AllowsIngress, AppliedAs, AppliedFromModule, AtlantisDependsOn, BuiltFrom, Calls,
	CanAssume, CanEscalateTo, CanPerform, CanPerformBroad, CanReachLaterally, Contains,
	CorrelatesDeployableUnit, DeclaresCodeowner, DeclaresDependency, DeclaresRuntime, Defines, DefinesJob, DependsOn,
	DependsOnPackage, DeploymentSource, DeploysFrom, DerivedFrom, DerivedOwnedBy, DiscoversConfigIn,
	Documents, EvidencesRepositoryRelationship, Executes, ExecutesShell,
	Explains, ExposedVia, ExposesEndpoint, ExtendsBase, FrontedBy, GrantsAccessTo, HandlesRoute,
	HasAppliedRouting, HasArtifact, HasColumn, HasDeploymentEvidence, HasIntendedRouting,
	HasLiveRouting, HasParameter, HasRegistryEvent, HasRole, HasTaintEvidence,
	HasVersion, HelmValueReference, Implements, Imports, InZone, Indexes,
	Inherits, InstanceOf, Instantiates, InvokesCloudAction, InvolvesResource,
	LogsTo, Manages, MapsToTable, MatchesState, Migrates, Needs, Overrides,
	PinsSubmodule,
	ProvisionsDependencyFor, ProvisionsPlatform, Publishes, QueriesTable, ReadsCloudResource, ReadsConfigFrom,
	ReadsFrom, ReadsRemoteState, ReconcilesFrom, References, ReferencesTable, RepoContains, ReportedWith,
	RoutesTo, RunsImage, RunsIn, RunsOn, SameName, SatisfiedBy,
	SecretsIamAssumesIamRole, SecretsIamAuthenticatesToVaultRole, SecretsIamGrantsSecretRead, SecretsIamUsesServiceAccount,
	SecretsIamUsesVaultPolicy, TagCorrelatedWith, TaintFlowsTo, TargetsEnvironment, To, TracksState,
	Triggers, TriggersOn, WritesTo, Uses, UsesMetaclass,
	UsesModule, UsesProfile, UsesWorkflow,
	// Live Kubernetes topology and bridges (#12231); see kubernetes.go.
	BackedBy, BindsLiveWorkload, MaterializesSecret, MountsPVC, OwnsWorkload, ReadsRemoteSecret,
	RoutesToService, ScheduledOn, SelectsPod, SyncsResource, UsesSecretRef,
	// Observability and PagerDuty topology (#12236); see observability.go.
	AffectsService, CorrelatedChange, DependsOnService, DocumentedIn, EscalatesVia, LogsFor,
	MonitorsCloudResource, MonitorsWorkload, ObservesNamespace, ObservesWorkload, ObservedCalls,
	OwnedByRepo, PagesService, QueriesDatasource, RoutesToSchedule, SupportsWorkload,
	TracesWorkload, TriggeredByFinding, TriggeredByRule,
	// Supply-chain graph (#12258); see supplychain.go.
	AffectedByImage, AffectedByWorkload, ContainsComponent, DeployedToEnvironment,
	FlagsRepository, HasAttestation, HasSBOM, ProducesImage, ReferencesAdvisory,
	RunsPipeline,
	// Work item and documentation graph (#12263); see workitem.go.
	Blocks, ChildOf, DocumentsRepo, LinkedToRepo, ReferencesWorkItem, RelatesTo, TrackedBy,
}

// set indexes registered edge-type strings for O(1) membership checks.
var set = func() map[string]struct{} {
	m := make(map[string]struct{}, len(registered))
	for _, e := range registered {
		m[string(e)] = struct{}{}
	}
	return m
}()

// All returns a defensive copy of every registered edge type.
func All() []EdgeType {
	out := make([]EdgeType, len(registered))
	copy(out, registered)
	return out
}

// IsRegistered reports whether s is a known graph edge-type string.
func IsRegistered(s string) bool {
	_, ok := set[s]
	return ok
}
