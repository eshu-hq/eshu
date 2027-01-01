// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"strings"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
)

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
	EvidenceKindCloudFormationTemplateURL            = relcontract.EvidenceKindCloudFormationTemplateURL
	EvidenceKindCloudFormationCrossStackImport       = relcontract.EvidenceKindCloudFormationCrossStackImport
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

// byteCitation computes the byte-level citation fields for one regex match
// located at [start, end) bytes inside content. It returns a Details fragment
// containing start_line, end_line, byte_offset, and byte_length using 1-based
// inclusive line numbers. Callers must merge the returned map into the Details
// map they pass to matchCatalog via extraDetails.
//
// start and end are byte indices as returned by regexp.(*Regexp).FindAllIndex /
// FindAllStringIndex. start is inclusive, end is exclusive.
//
// When start < 0 or end <= start the function returns nil so callers that lack
// a known byte window can pass -1 without fabricating a citation.
func byteCitation(content string, start, end int) map[string]any {
	if start < 0 || end <= start || end > len(content) {
		return nil
	}
	startLine := 1 + strings.Count(content[:start], "\n")
	endLine := startLine + strings.Count(content[start:end], "\n")
	return map[string]any{
		"start_line":  startLine,
		"end_line":    endLine,
		"byte_offset": start,
		"byte_length": end - start,
	}
}

// mergeCommitSHA adds commit_sha to the given map when sha is non-empty. The
// map is returned for chaining. If m is nil a new map is allocated.
//
// mergeCommitSHA is the single point that writes commit_sha into a Details
// fragment so no caller fabricates a value.
func mergeCommitSHA(m map[string]any, sha string) map[string]any {
	if sha == "" {
		return m
	}
	if m == nil {
		m = make(map[string]any)
	}
	m["commit_sha"] = sha
	return m
}

// envelopeCommitSHA returns the commit_sha payload field from an evidence
// envelope, or an empty string when the field is absent or blank. This is the
// single extraction point so all discover helpers use the same key name.
func envelopeCommitSHA(payload map[string]any) string {
	sha, _ := payload["commit_sha"].(string)
	return strings.TrimSpace(sha)
}
