// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ifa

import (
	codegraphv1 "github.com/eshu-hq/eshu-sdk/factschema/codegraph/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa/familyodu"
)

// Family-fixture aliases: per-family Odù fixtures moved to go/tools/internal/ifa/familyodu
// when this package hit the directory file cap (#6594 P1). These aliases preserve every
// previously exported ifa name so external callers (cmd/ifa, throughput, materializededges,
// and coverage manifests) observe no API break across the move.

type (
	// Odu is the family-fixture scenario envelope (familyodu.Odu).
	Odu = familyodu.Odu
	// CatalogOdu pairs a cataloged Odu with its human-readable detail line.
	CatalogOdu = familyodu.CatalogOdu
)

// Family Odù names and fact-kind constants re-exported from familyodu for compat callers.
const (
	CloudResourceFamilyOduName                  = familyodu.CloudResourceFamilyOduName
	AssumesIAMRoleFamilyOduName                 = familyodu.AssumesIAMRoleFamilyOduName
	AuthenticatesVaultRoleFamilyOduName         = familyodu.AuthenticatesVaultRoleFamilyOduName
	CodeownersFamilyOduName                     = familyodu.CodeownersFamilyOduName
	CodeCallFamilyOduName                       = familyodu.CodeCallFamilyOduName
	BuiltFromFamilyOduName                      = familyodu.BuiltFromFamilyOduName
	DerivedFromFamilyOduName                    = familyodu.DerivedFromFamilyOduName
	PublishesFamilyOduName                      = familyodu.PublishesFamilyOduName
	RuntimeDeclarationFamilyOduName             = familyodu.RuntimeDeclarationFamilyOduName
	AdvisoryGroupFamilyOduName                  = familyodu.AdvisoryGroupFamilyOduName
	CloudResourceContainerImageFamilyOduName    = familyodu.CloudResourceContainerImageFamilyOduName
	CrossplaneSatisfiedByFamilyOduName          = familyodu.CrossplaneSatisfiedByFamilyOduName
	CodeInterprocEvidenceFamilyOduName          = familyodu.CodeInterprocEvidenceFamilyOduName
	CodeTaintEvidenceFamilyOduName              = familyodu.CodeTaintEvidenceFamilyOduName
	ContentEntityFactKind                       = familyodu.ContentEntityFactKind
	ContentFactKind                             = familyodu.ContentFactKind
	DeployableUnitFamilyOduName                 = familyodu.DeployableUnitFamilyOduName
	DocumentationFamilyCassettePath             = familyodu.DocumentationFamilyCassettePath
	DocumentationFamilyOduName                  = familyodu.DocumentationFamilyOduName
	EC2UsesProfileFamilyOduName                 = familyodu.EC2UsesProfileFamilyOduName
	FileFactKind                                = familyodu.FileFactKind
	IAMCanAssumeFamilyOduName                   = familyodu.IAMCanAssumeFamilyOduName
	IAMCanPerformFamilyOduName                  = familyodu.IAMCanPerformFamilyOduName
	IAMEscalationFamilyOduName                  = familyodu.IAMEscalationFamilyOduName
	IAMInstanceProfileRoleFamilyOduName         = familyodu.IAMInstanceProfileRoleFamilyOduName
	IncidentRoutingEvidenceFamilyOduName        = familyodu.IncidentRoutingEvidenceFamilyOduName
	InheritanceFamilyOduName                    = familyodu.InheritanceFamilyOduName
	ObservabilityCoverageFamilyOduName          = familyodu.ObservabilityCoverageFamilyOduName
	KubernetesCorrelationFamilyOduName          = familyodu.KubernetesCorrelationFamilyOduName
	KubernetesNamespaceEnvironmentFamilyOduName = familyodu.KubernetesNamespaceEnvironmentFamilyOduName
	RationaleFamilyOduName                      = familyodu.RationaleFamilyOduName
	RepoDependencyFamilyOduName                 = familyodu.RepoDependencyFamilyOduName
	RepositoryFactKind                          = familyodu.RepositoryFactKind
	S3ExternalPrincipalGrantFamilyOduName       = familyodu.S3ExternalPrincipalGrantFamilyOduName
	S3LogsToFamilyOduName                       = familyodu.S3LogsToFamilyOduName
	SecurityGroupReachabilityFamilyOduName      = familyodu.SecurityGroupReachabilityFamilyOduName
	SemanticEntityContainmentFamilyOduName      = familyodu.SemanticEntityContainmentFamilyOduName
	SharedFollowupFactKind                      = familyodu.SharedFollowupFactKind
	ShellExecFamilyOduName                      = familyodu.ShellExecFamilyOduName
	SubmodulePinFamilyOduName                   = familyodu.SubmodulePinFamilyOduName
	SymbolRuntimeFamilyOduName                  = familyodu.SymbolRuntimeFamilyOduName
	UsesServiceAccountFamilyOduName             = familyodu.UsesServiceAccountFamilyOduName
	UsesVaultPolicyFamilyOduName                = familyodu.UsesVaultPolicyFamilyOduName
	GrantsSecretReadFamilyOduName               = familyodu.GrantsSecretReadFamilyOduName
	WorkloadCloudRelationshipFamilyOduName      = familyodu.WorkloadCloudRelationshipFamilyOduName
	WorkloadDependencyFamilyOduName             = familyodu.WorkloadDependencyFamilyOduName
)

// CodeCallFamilyCassetteFullPath resolves the code-call cassette path under repoRoot.
func CodeCallFamilyCassetteFullPath(repoRoot string) string {
	return familyodu.CodeCallFamilyCassetteFullPath(repoRoot)
}

// CodeownersFamilyCassetteFullPath resolves the codeowners cassette path under repoRoot.
func CodeownersFamilyCassetteFullPath(repoRoot string) string {
	return familyodu.CodeownersFamilyCassetteFullPath(repoRoot)
}

// DeployableUnitFamilyCassetteFullPath resolves the deployable-unit cassette path under repoRoot.
func DeployableUnitFamilyCassetteFullPath(repoRoot string) string {
	return familyodu.DeployableUnitFamilyCassetteFullPath(repoRoot)
}

// DocumentationFamilyCassetteFullPath resolves the documentation cassette path under repoRoot.
func DocumentationFamilyCassetteFullPath(repoRoot string) string {
	return familyodu.DocumentationFamilyCassetteFullPath(repoRoot)
}

// HandlesRouteFamilyExpectedEdgesPath resolves the handles-route expected-edges path under repoRoot.
func HandlesRouteFamilyExpectedEdgesPath(repoRoot string) string {
	return familyodu.HandlesRouteFamilyExpectedEdgesPath(repoRoot)
}

// InvokesCloudActionFamilyExpectedEdgesPath resolves the invokes-cloud-action expected-edges path under repoRoot.
func InvokesCloudActionFamilyExpectedEdgesPath(repoRoot string) string {
	return familyodu.InvokesCloudActionFamilyExpectedEdgesPath(repoRoot)
}

// LoadCassetteEnvelopes decodes the cassette at path into fact envelopes.
func LoadCassetteEnvelopes(path string) ([]facts.Envelope, error) {
	return familyodu.LoadCassetteEnvelopes(path) //nolint:wrapcheck // passthrough compat alias: preserve the original error unchanged across the move (no added context).
}

// RationaleFamilyFileFact builds the rationale family file fact for file.
func RationaleFamilyFileFact(file codegraphv1.File) facts.Envelope {
	return familyodu.RationaleFamilyFileFact(file)
}

// ShellExecFamilyRepositoryFact builds the shell-exec family repository fact for repository.
func ShellExecFamilyRepositoryFact(repository codegraphv1.Repository) facts.Envelope {
	return familyodu.ShellExecFamilyRepositoryFact(repository)
}

// ShellExecFamilyFileFact builds the shell-exec family file fact for file.
func ShellExecFamilyFileFact(file codegraphv1.File) facts.Envelope {
	return familyodu.ShellExecFamilyFileFact(file)
}

// RationaleFamilyRepositoryFact builds the rationale family repository fact for repository.
func RationaleFamilyRepositoryFact(repository codegraphv1.Repository) facts.Envelope {
	return familyodu.RationaleFamilyRepositoryFact(repository)
}

// RepoDependencyFamilyCassetteFullPath resolves the repo-dependency cassette path under repoRoot.
func RepoDependencyFamilyCassetteFullPath(repoRoot string) string {
	return familyodu.RepoDependencyFamilyCassetteFullPath(repoRoot)
}

// RepoDependencyFamilySourceCoordinates extracts the source coordinates from odu.
func RepoDependencyFamilySourceCoordinates(odu Odu) (string, string, error) {
	return familyodu.RepoDependencyFamilySourceCoordinates(odu) //nolint:wrapcheck // passthrough compat alias: preserve the original error unchanged across the move (no added context).
}

// RunsInFamilyExpectedEdgesPath resolves the runs-in expected-edges path under repoRoot.
func RunsInFamilyExpectedEdgesPath(repoRoot string) string {
	return familyodu.RunsInFamilyExpectedEdgesPath(repoRoot)
}

// ShellExecFamilyCassetteFullPath resolves the shell-exec cassette path under repoRoot.
func ShellExecFamilyCassetteFullPath(repoRoot string) string {
	return familyodu.ShellExecFamilyCassetteFullPath(repoRoot)
}

// ShellExecFamilyExpectedEdgesPath resolves the shell-exec expected-edges path under repoRoot.
func ShellExecFamilyExpectedEdgesPath(repoRoot string) string {
	return familyodu.ShellExecFamilyExpectedEdgesPath(repoRoot)
}

// SubmodulePinFamilyCassetteFullPath resolves the submodule-pin cassette path under repoRoot.
func SubmodulePinFamilyCassetteFullPath(repoRoot string) string {
	return familyodu.SubmodulePinFamilyCassetteFullPath(repoRoot)
}

// SymbolRuntimeFamilyCassetteFullPath resolves the symbol-runtime cassette path under repoRoot.
func SymbolRuntimeFamilyCassetteFullPath(repoRoot string) string {
	return familyodu.SymbolRuntimeFamilyCassetteFullPath(repoRoot)
}

// WorkloadDependencyFamilyCassetteFullPath resolves the workload-dependency cassette path under repoRoot.
func WorkloadDependencyFamilyCassetteFullPath(repoRoot string) string {
	return familyodu.WorkloadDependencyFamilyCassetteFullPath(repoRoot)
}

// IAMCanAssumeFamilyOdu returns the cataloged IAM can-assume family Odù.
func IAMCanAssumeFamilyOdu() CatalogOdu { return familyodu.IAMCanAssumeFamilyOdu() }

// AssumesIAMRoleFamilyOdu returns the cataloged assumes IAM role family
// Odù.
func AssumesIAMRoleFamilyOdu() CatalogOdu {
	return familyodu.AssumesIAMRoleFamilyOdu()
}

// AuthenticatesVaultRoleFamilyOdu returns the cataloged authenticates vault
// role family Odù.
func AuthenticatesVaultRoleFamilyOdu() CatalogOdu {
	return familyodu.AuthenticatesVaultRoleFamilyOdu()
}

// UsesVaultPolicyFamilyOdu returns the cataloged uses vault policy family
// Odù.
func UsesVaultPolicyFamilyOdu() CatalogOdu {
	return familyodu.UsesVaultPolicyFamilyOdu()
}

// GrantsSecretReadFamilyOdu returns the cataloged grants secret read family
// Odù.
func GrantsSecretReadFamilyOdu() CatalogOdu {
	return familyodu.GrantsSecretReadFamilyOdu()
}

// IAMCanPerformFamilyOdu returns the cataloged IAM can-perform family Odù.
func IAMCanPerformFamilyOdu() CatalogOdu { return familyodu.IAMCanPerformFamilyOdu() }

// IAMEscalationFamilyOdu returns the cataloged IAM escalation family Odù.
func IAMEscalationFamilyOdu() CatalogOdu { return familyodu.IAMEscalationFamilyOdu() }

// EC2UsesProfileFamilyOdu returns the cataloged EC2 uses-profile family Odù.
func EC2UsesProfileFamilyOdu() CatalogOdu { return familyodu.EC2UsesProfileFamilyOdu() }

// S3LogsToFamilyOdu returns the cataloged S3 logs-to family Odù.
func S3LogsToFamilyOdu() CatalogOdu { return familyodu.S3LogsToFamilyOdu() }

// CloudResourceFamilyOdu returns the cataloged cloud_resource family Odù.
func CloudResourceFamilyOdu() CatalogOdu { return familyodu.CloudResourceFamilyOdu() }

// S3ExternalPrincipalGrantFamilyOdu returns the cataloged S3
// external-principal-grant family Odù.
func S3ExternalPrincipalGrantFamilyOdu() CatalogOdu {
	return familyodu.S3ExternalPrincipalGrantFamilyOdu()
}

// SecurityGroupReachabilityFamilyOdu returns the cataloged security-group
// reachability family Odù shared by the SG-rule and rule-endpoint families.
func SecurityGroupReachabilityFamilyOdu() CatalogOdu {
	return familyodu.SecurityGroupReachabilityFamilyOdu()
}

// CodeTaintEvidenceFamilyOdu returns the cataloged code-taint-evidence
// family Odù.
func CodeTaintEvidenceFamilyOdu() CatalogOdu { return familyodu.CodeTaintEvidenceFamilyOdu() }

// RuntimeDeclarationFamilyOdu returns the cataloged runtime_declaration
// family Odù (#8816).
func RuntimeDeclarationFamilyOdu() CatalogOdu { return familyodu.RuntimeDeclarationFamilyOdu() }

// AdvisoryGroupFamilyOdu returns the cataloged advisory-group family Odù.
func AdvisoryGroupFamilyOdu() CatalogOdu { return familyodu.AdvisoryGroupFamilyOdu() }

// CodeInterprocEvidenceFamilyOdu returns the cataloged
// code-interproc-evidence family Odù.
func CodeInterprocEvidenceFamilyOdu() CatalogOdu { return familyodu.CodeInterprocEvidenceFamilyOdu() }

// ObservabilityCoverageFamilyOdu returns the cataloged
// observability-coverage family Odù.
func ObservabilityCoverageFamilyOdu() CatalogOdu { return familyodu.ObservabilityCoverageFamilyOdu() }

// KubernetesCorrelationFamilyOdu returns the cataloged Kubernetes
// correlation family Odù.
func KubernetesCorrelationFamilyOdu() CatalogOdu { return familyodu.KubernetesCorrelationFamilyOdu() }

// SemanticEntityContainmentFamilyOdu returns the cataloged semantic
// entity containment family Odù.
func SemanticEntityContainmentFamilyOdu() CatalogOdu {
	return familyodu.SemanticEntityContainmentFamilyOdu()
}

// IAMInstanceProfileRoleFamilyOdu returns the cataloged instance-profile-role family Odù.
func IAMInstanceProfileRoleFamilyOdu() CatalogOdu {
	return familyodu.IAMInstanceProfileRoleFamilyOdu()
}

// IncidentRoutingEvidenceFamilyOdu returns the cataloged incident-routing-evidence family Odù.
func IncidentRoutingEvidenceFamilyOdu() CatalogOdu {
	return familyodu.IncidentRoutingEvidenceFamilyOdu()
}

// InheritanceFamilyOdu returns the cataloged inheritance family Odù.
func InheritanceFamilyOdu() CatalogOdu { return familyodu.InheritanceFamilyOdu() }

// KubernetesNamespaceEnvironmentFamilyOdu returns the cataloged namespace-environment family Odù.
func KubernetesNamespaceEnvironmentFamilyOdu() CatalogOdu {
	return familyodu.KubernetesNamespaceEnvironmentFamilyOdu()
}

// RationaleFamilyOdu returns the cataloged rationale family Odù.
func RationaleFamilyOdu() CatalogOdu { return familyodu.RationaleFamilyOdu() }

// ShellExecFamilyOdu returns the cataloged shell-exec family Odù.
func ShellExecFamilyOdu() CatalogOdu { return familyodu.ShellExecFamilyOdu() }

// SymbolRuntimeFamilyOdu returns the cataloged symbol-runtime family Odù.
func SymbolRuntimeFamilyOdu() CatalogOdu { return familyodu.SymbolRuntimeFamilyOdu() }

// UsesServiceAccountFamilyOdu returns the cataloged uses-service-account
// family Odù.
func UsesServiceAccountFamilyOdu() CatalogOdu { return familyodu.UsesServiceAccountFamilyOdu() }

// WorkloadCloudRelationshipFamilyOdu returns the cataloged workload-cloud-relationship family Odù.
func WorkloadCloudRelationshipFamilyOdu() CatalogOdu {
	return familyodu.WorkloadCloudRelationshipFamilyOdu()
}

// CrossplaneSatisfiedByFamilyOdu returns the cataloged crossplane-satisfied-by family Odù.
func CrossplaneSatisfiedByFamilyOdu() CatalogOdu {
	return familyodu.CrossplaneSatisfiedByFamilyOdu()
}

// CloudResourceContainerImageFamilyOdu returns the cataloged cloud-resource-container-image family Odù.
func CloudResourceContainerImageFamilyOdu() CatalogOdu {
	return familyodu.CloudResourceContainerImageFamilyOdu()
}

// BuiltFromFamilyOdu returns the cataloged built-from family Odù.
func BuiltFromFamilyOdu() CatalogOdu { return familyodu.BuiltFromFamilyOdu() }

// DerivedFromFamilyOdu returns the cataloged derived-from family Odù.
func DerivedFromFamilyOdu() CatalogOdu { return familyodu.DerivedFromFamilyOdu() }

// PublishesFamilyOdu returns the cataloged publishes family Odù.
func PublishesFamilyOdu() CatalogOdu { return familyodu.PublishesFamilyOdu() }

// LoadCodeCallFamilyOdu loads the code-call family Odù from cassettePath.
func LoadCodeCallFamilyOdu(cassettePath string) (Odu, error) {
	return familyodu.LoadCodeCallFamilyOdu(cassettePath) //nolint:wrapcheck // passthrough compat alias: preserve the original error unchanged across the move (no added context).
}

// LoadCodeownersFamilyOdu loads the codeowners family Odù from cassettePath.
func LoadCodeownersFamilyOdu(cassettePath string) (Odu, error) {
	return familyodu.LoadCodeownersFamilyOdu(cassettePath) //nolint:wrapcheck // passthrough compat alias: preserve the original error unchanged across the move (no added context).
}

// LoadDeployableUnitFamilyOdu loads the deployable-unit family Odù from cassettePath.
func LoadDeployableUnitFamilyOdu(cassettePath string) (Odu, error) {
	return familyodu.LoadDeployableUnitFamilyOdu(cassettePath) //nolint:wrapcheck // passthrough compat alias: preserve the original error unchanged across the move (no added context).
}

// LoadDocumentationFamilyOdu loads the documentation family Odù from cassettePath.
func LoadDocumentationFamilyOdu(cassettePath string) (Odu, error) {
	return familyodu.LoadDocumentationFamilyOdu(cassettePath) //nolint:wrapcheck // passthrough compat alias: preserve the original error unchanged across the move (no added context).
}

// LoadRepoDependencyFamilyOdu loads the repo-dependency family Odù from cassettePath.
func LoadRepoDependencyFamilyOdu(cassettePath string) (Odu, error) {
	return familyodu.LoadRepoDependencyFamilyOdu(cassettePath) //nolint:wrapcheck // passthrough compat alias: preserve the original error unchanged across the move (no added context).
}

// LoadSubmodulePinFamilyOdu loads the submodule-pin family Odù from cassettePath.
func LoadSubmodulePinFamilyOdu(cassettePath string) (Odu, error) {
	return familyodu.LoadSubmodulePinFamilyOdu(cassettePath) //nolint:wrapcheck // passthrough compat alias: preserve the original error unchanged across the move (no added context).
}

// LoadWorkloadDependencyFamilyOdu loads the workload-dependency family Odù from cassettePath.
func LoadWorkloadDependencyFamilyOdu(cassettePath string) (Odu, error) {
	return familyodu.LoadWorkloadDependencyFamilyOdu(cassettePath) //nolint:wrapcheck // passthrough compat alias: preserve the original error unchanged across the move (no added context).
}

// Family cassette path and rationale fixture constants re-exported from
// familyodu for compat callers.
const (
	CodeCallFamilyCassettePath             = familyodu.CodeCallFamilyCassettePath
	InheritanceFamilyCassetteRelPath       = familyodu.InheritanceFamilyCassetteRelPath
	InheritanceFamilyRepoID                = familyodu.InheritanceFamilyRepoID
	RationaleFamilyCassetteRelPath         = familyodu.RationaleFamilyCassetteRelPath
	RationaleFamilyChargeLine              = familyodu.RationaleFamilyChargeLine
	RationaleFamilyChargeName              = familyodu.RationaleFamilyChargeName
	RationaleFamilyChargePath              = familyodu.RationaleFamilyChargePath
	RationaleFamilyDeltaCassetteRelPath    = familyodu.RationaleFamilyDeltaCassetteRelPath
	RationaleFamilyDeltaGenerationID       = familyodu.RationaleFamilyDeltaGenerationID
	RationaleFamilyGenerationID            = familyodu.RationaleFamilyGenerationID
	RationaleFamilyHealthcheckPath         = familyodu.RationaleFamilyHealthcheckPath
	RationaleFamilyInvoiceLine             = familyodu.RationaleFamilyInvoiceLine
	RationaleFamilyInvoiceName             = familyodu.RationaleFamilyInvoiceName
	RationaleFamilyInvoicePath             = familyodu.RationaleFamilyInvoicePath
	RationaleFamilyLocalPath               = familyodu.RationaleFamilyLocalPath
	RationaleFamilyReconcilePath           = familyodu.RationaleFamilyReconcilePath
	RationaleFamilyRefundPath              = familyodu.RationaleFamilyRefundPath
	RationaleFamilyRepoID                  = familyodu.RationaleFamilyRepoID
	RationaleFamilyScopeID                 = familyodu.RationaleFamilyScopeID
	RationaleFamilySourceRunID             = familyodu.RationaleFamilySourceRunID
	ShellExecFamilyCleanupFunctionLine     = familyodu.ShellExecFamilyCleanupFunctionLine
	ShellExecFamilyCleanupFunctionName     = familyodu.ShellExecFamilyCleanupFunctionName
	ShellExecFamilyCleanupFunctionUID      = familyodu.ShellExecFamilyCleanupFunctionUID
	ShellExecFamilyCleanupPath             = familyodu.ShellExecFamilyCleanupPath
	ShellExecFamilyDeployFunctionLine      = familyodu.ShellExecFamilyDeployFunctionLine
	ShellExecFamilyDeployFunctionName      = familyodu.ShellExecFamilyDeployFunctionName
	ShellExecFamilyDeployFunctionUID       = familyodu.ShellExecFamilyDeployFunctionUID
	ShellExecFamilyDeployPath              = familyodu.ShellExecFamilyDeployPath
	ShellExecFamilyDeployTarget1           = familyodu.ShellExecFamilyDeployTarget1
	ShellExecFamilyDeployTarget2           = familyodu.ShellExecFamilyDeployTarget2
	ShellExecFamilyLocalPath               = familyodu.ShellExecFamilyLocalPath
	ShellExecFamilyOrphanFunctionLine      = familyodu.ShellExecFamilyOrphanFunctionLine
	ShellExecFamilyOrphanFunctionName      = familyodu.ShellExecFamilyOrphanFunctionName
	ShellExecFamilyOrphanFunctionUID       = familyodu.ShellExecFamilyOrphanFunctionUID
	ShellExecFamilyOrphanPath              = familyodu.ShellExecFamilyOrphanPath
	ShellExecFamilyRepoID                  = familyodu.ShellExecFamilyRepoID
	ShellExecFamilySilentFunctionLine      = familyodu.ShellExecFamilySilentFunctionLine
	ShellExecFamilySilentFunctionName      = familyodu.ShellExecFamilySilentFunctionName
	ShellExecFamilySilentFunctionUID       = familyodu.ShellExecFamilySilentFunctionUID
	ShellExecFamilySilentPath              = familyodu.ShellExecFamilySilentPath
	SymbolRuntimeFamilyActionID            = familyodu.SymbolRuntimeFamilyActionID
	SymbolRuntimeFamilyCallerFunctionEnd   = familyodu.SymbolRuntimeFamilyCallerFunctionEnd
	SymbolRuntimeFamilyCallerFunctionLine  = familyodu.SymbolRuntimeFamilyCallerFunctionLine
	SymbolRuntimeFamilyCallerFunctionName  = familyodu.SymbolRuntimeFamilyCallerFunctionName
	SymbolRuntimeFamilyCallerFunctionUID   = familyodu.SymbolRuntimeFamilyCallerFunctionUID
	SymbolRuntimeFamilyCloudAction         = familyodu.SymbolRuntimeFamilyCloudAction
	SymbolRuntimeFamilyCloudActionCallLine = familyodu.SymbolRuntimeFamilyCloudActionCallLine
	SymbolRuntimeFamilyCloudActionMethod   = familyodu.SymbolRuntimeFamilyCloudActionMethod
	SymbolRuntimeFamilyCloudActionService  = familyodu.SymbolRuntimeFamilyCloudActionService
	SymbolRuntimeFamilyDockerfilePath      = familyodu.SymbolRuntimeFamilyDockerfilePath
	SymbolRuntimeFamilyEndpointID          = familyodu.SymbolRuntimeFamilyEndpointID
	SymbolRuntimeFamilyHandlerFunctionEnd  = familyodu.SymbolRuntimeFamilyHandlerFunctionEnd
	SymbolRuntimeFamilyHandlerFunctionLine = familyodu.SymbolRuntimeFamilyHandlerFunctionLine
	SymbolRuntimeFamilyHandlerFunctionName = familyodu.SymbolRuntimeFamilyHandlerFunctionName
	SymbolRuntimeFamilyHandlerFunctionUID  = familyodu.SymbolRuntimeFamilyHandlerFunctionUID
	SymbolRuntimeFamilyHealthEndpointID    = familyodu.SymbolRuntimeFamilyHealthEndpointID
	SymbolRuntimeFamilyHealthFunctionEnd   = familyodu.SymbolRuntimeFamilyHealthFunctionEnd
	SymbolRuntimeFamilyHealthFunctionLine  = familyodu.SymbolRuntimeFamilyHealthFunctionLine
	SymbolRuntimeFamilyHealthFunctionName  = familyodu.SymbolRuntimeFamilyHealthFunctionName
	SymbolRuntimeFamilyHealthFunctionUID   = familyodu.SymbolRuntimeFamilyHealthFunctionUID
	SymbolRuntimeFamilyHealthMethod        = familyodu.SymbolRuntimeFamilyHealthMethod
	SymbolRuntimeFamilyHealthRoutePath     = familyodu.SymbolRuntimeFamilyHealthRoutePath
	SymbolRuntimeFamilyJenkinsfilePath     = familyodu.SymbolRuntimeFamilyJenkinsfilePath
	SymbolRuntimeFamilyLocalPath           = familyodu.SymbolRuntimeFamilyLocalPath
	SymbolRuntimeFamilyNonCatalogCallLine  = familyodu.SymbolRuntimeFamilyNonCatalogCallLine
	SymbolRuntimeFamilyNonCatalogMethod    = familyodu.SymbolRuntimeFamilyNonCatalogMethod
	SymbolRuntimeFamilyNonCatalogService   = familyodu.SymbolRuntimeFamilyNonCatalogService
	SymbolRuntimeFamilyRepoID              = familyodu.SymbolRuntimeFamilyRepoID
	SymbolRuntimeFamilyRouteFramework      = familyodu.SymbolRuntimeFamilyRouteFramework
	SymbolRuntimeFamilyRouteMethod         = familyodu.SymbolRuntimeFamilyRouteMethod
	SymbolRuntimeFamilyRouteMethodPost     = familyodu.SymbolRuntimeFamilyRouteMethodPost
	SymbolRuntimeFamilyRoutePath           = familyodu.SymbolRuntimeFamilyRoutePath
	SymbolRuntimeFamilyServerPath          = familyodu.SymbolRuntimeFamilyServerPath
	SymbolRuntimeFamilyWorkloadID          = familyodu.SymbolRuntimeFamilyWorkloadID
)
