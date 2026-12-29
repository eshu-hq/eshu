// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"

// EvidenceKind aliases the Layer 0 relationship contract type.
type EvidenceKind = relcontract.EvidenceKind

// RelationshipType aliases the Layer 0 relationship contract type.
type RelationshipType = relcontract.RelationshipType

// ResolutionSource aliases the Layer 0 relationship contract type.
type ResolutionSource = relcontract.ResolutionSource

// EvidenceFact aliases the Layer 0 relationship contract type.
type EvidenceFact = relcontract.EvidenceFact

// Assertion aliases the Layer 0 relationship contract type.
type Assertion = relcontract.Assertion

// Candidate aliases the Layer 0 relationship contract type.
type Candidate = relcontract.Candidate

// ResolvedRelationship aliases the Layer 0 relationship contract type.
type ResolvedRelationship = relcontract.ResolvedRelationship

// Generation aliases the Layer 0 relationship contract type.
type Generation = relcontract.Generation

// Relationship contract constants aliasing Layer 0 definitions.
const (
	EvidenceKindTerraformAppRepo                     = relcontract.EvidenceKindTerraformAppRepo
	EvidenceKindTerraformAppName                     = relcontract.EvidenceKindTerraformAppName
	EvidenceKindTerraformGitHubRepo                  = relcontract.EvidenceKindTerraformGitHubRepo
	EvidenceKindTerraformGitHubActions               = relcontract.EvidenceKindTerraformGitHubActions
	EvidenceKindTerraformConfigPath                  = relcontract.EvidenceKindTerraformConfigPath
	EvidenceKindTerraformIAMPermission               = relcontract.EvidenceKindTerraformIAMPermission
	EvidenceKindTerraformRemoteState                 = relcontract.EvidenceKindTerraformRemoteState
	EvidenceKindTerraformModuleSource                = relcontract.EvidenceKindTerraformModuleSource
	EvidenceKindTerragruntDependencyConfigPath       = relcontract.EvidenceKindTerragruntDependencyConfigPath
	EvidenceKindTerragruntConfigAssetPath            = relcontract.EvidenceKindTerragruntConfigAssetPath
	EvidenceKindHelmChart                            = relcontract.EvidenceKindHelmChart
	EvidenceKindHelmValues                           = relcontract.EvidenceKindHelmValues
	EvidenceKindArgoCDAppSource                      = relcontract.EvidenceKindArgoCDAppSource
	EvidenceKindArgoCDApplicationSetDiscovery        = relcontract.EvidenceKindArgoCDApplicationSetDiscovery
	EvidenceKindArgoCDApplicationSetDeploySource     = relcontract.EvidenceKindArgoCDApplicationSetDeploySource
	EvidenceKindArgoCDApplicationSetTemplateSource   = relcontract.EvidenceKindArgoCDApplicationSetTemplateSource
	EvidenceKindArgoCDDestinationPlatform            = relcontract.EvidenceKindArgoCDDestinationPlatform
	EvidenceKindGitHubActionsReusableWorkflow        = relcontract.EvidenceKindGitHubActionsReusableWorkflow
	EvidenceKindGitHubActionsCheckoutRepository      = relcontract.EvidenceKindGitHubActionsCheckoutRepository
	EvidenceKindGitHubActionsWorkflowInputRepository = relcontract.EvidenceKindGitHubActionsWorkflowInputRepository
	EvidenceKindGitHubActionsActionRepository        = relcontract.EvidenceKindGitHubActionsActionRepository
	EvidenceKindGitHubActionsLocalReusableWorkflow   = relcontract.EvidenceKindGitHubActionsLocalReusableWorkflow
	EvidenceKindJenkinsSharedLibrary                 = relcontract.EvidenceKindJenkinsSharedLibrary
	EvidenceKindJenkinsGitHubRepository              = relcontract.EvidenceKindJenkinsGitHubRepository
	EvidenceKindDockerComposeBuildContext            = relcontract.EvidenceKindDockerComposeBuildContext
	EvidenceKindDockerComposeImage                   = relcontract.EvidenceKindDockerComposeImage
	EvidenceKindDockerComposeDependsOn               = relcontract.EvidenceKindDockerComposeDependsOn
	EvidenceKindDockerfileSourceLabel                = relcontract.EvidenceKindDockerfileSourceLabel
	EvidenceKindKustomizeResource                    = relcontract.EvidenceKindKustomizeResource
	EvidenceKindKustomizeHelmChart                   = relcontract.EvidenceKindKustomizeHelmChart
	EvidenceKindKustomizeImage                       = relcontract.EvidenceKindKustomizeImage
	EvidenceKindAnsibleRoleReference                 = relcontract.EvidenceKindAnsibleRoleReference
	EvidenceKindPackerAnsiblePlaybook                = relcontract.EvidenceKindPackerAnsiblePlaybook
	EvidenceKindPackerBaseAMI                        = relcontract.EvidenceKindPackerBaseAMI
	EvidenceKindPuppetModuleReference                = relcontract.EvidenceKindPuppetModuleReference
	EvidenceKindChefCookbookDependency               = relcontract.EvidenceKindChefCookbookDependency
	EvidenceKindSaltFormulaReference                 = relcontract.EvidenceKindSaltFormulaReference
	EvidenceKindGCPCloudRelationship                 = relcontract.EvidenceKindGCPCloudRelationship
	EvidenceKindHelmTemplateValueReference           = relcontract.EvidenceKindHelmTemplateValueReference
	EvidenceKindFluxGitRepositorySource              = relcontract.EvidenceKindFluxGitRepositorySource
	EvidenceKindCrossplanePackageInstall             = relcontract.EvidenceKindCrossplanePackageInstall
	EvidenceKindCrossplanePackageDependency          = relcontract.EvidenceKindCrossplanePackageDependency
	EvidenceKindNpmManifestDependency                = relcontract.EvidenceKindNpmManifestDependency
	EvidenceKindMavenManifestDependency              = relcontract.EvidenceKindMavenManifestDependency
	EvidenceKindComposerManifestDependency           = relcontract.EvidenceKindComposerManifestDependency
	EvidenceKindPyPIManifestDependency               = relcontract.EvidenceKindPyPIManifestDependency
	RelDeploysFrom                                   = relcontract.RelDeploysFrom
	RelDiscoversConfigIn                             = relcontract.RelDiscoversConfigIn
	RelRunsOn                                        = relcontract.RelRunsOn
	RelProvisionsDependencyFor                       = relcontract.RelProvisionsDependencyFor
	RelDependsOn                                     = relcontract.RelDependsOn
	RelUsesModule                                    = relcontract.RelUsesModule
	RelReadsConfigFrom                               = relcontract.RelReadsConfigFrom
	ResolutionSourceInferred                         = relcontract.ResolutionSourceInferred
	ResolutionSourceAssertion                        = relcontract.ResolutionSourceAssertion
)

// ResolvedRelationshipID aliases the Layer 0 relationship contract function.
var ResolvedRelationshipID = relcontract.ResolvedRelationshipID
