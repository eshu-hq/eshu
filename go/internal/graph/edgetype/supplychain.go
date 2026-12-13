// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package edgetype

// Supply-chain graph relationship types (#12258). They connect the
// SBOMDocument, Attestation, CIRun, CIDeployment, and SecurityAlert node
// labels to ContainerImage, Package, PackageVersion, Repository,
// Environment, and AdvisoryGroup nodes other writers own, and link
// ContainerImage and Workload nodes directly to AdvisoryGroup. Every edge is
// written only from an exact, corroborated join key; ambiguous matches write
// nothing.
const (
	// HasSBOM is the "HAS_SBOM" graph relationship type from a ContainerImage
	// to an SBOMDocument the sbom_attestation_attachment domain attached to
	// its exact digest.
	HasSBOM EdgeType = "HAS_SBOM"
	// HasAttestation is the "HAS_ATTESTATION" graph relationship type from a
	// ContainerImage to an Attestation statement attached to its exact digest.
	HasAttestation EdgeType = "HAS_ATTESTATION"
	// ContainsComponent is the "CONTAINS_COMPONENT" graph relationship type
	// from a ContainerImage to the Package (exact package_id) or the single
	// PackageVersion (exact package_id and version) an attached SBOM lists.
	// The edge identity carries the owning document_id.
	ContainsComponent EdgeType = "CONTAINS_COMPONENT"
	// RunsPipeline is the "RUNS_PIPELINE" graph relationship type from a
	// Repository to a CIRun or CIDeployment the provider reported for it.
	RunsPipeline EdgeType = "RUNS_PIPELINE"
	// ProducesImage is the "PRODUCES_IMAGE" graph relationship type from a
	// CIRun to the ContainerImage an exact ci_cd_run_correlation decision
	// resolved its artifact digest to.
	ProducesImage EdgeType = "PRODUCES_IMAGE"
	// DeployedToEnvironment is the "DEPLOYED_TO_ENVIRONMENT" graph
	// relationship type from a CIDeployment to the Environment node of its
	// exact environment name.
	DeployedToEnvironment EdgeType = "DEPLOYED_TO_ENVIRONMENT"
	// FlagsRepository is the "FLAGS_REPOSITORY" graph relationship type from
	// a metadata-only SecurityAlert to the Repository it flags.
	FlagsRepository EdgeType = "FLAGS_REPOSITORY"
	// ReferencesAdvisory is the "REFERENCES_ADVISORY" graph relationship type
	// from a SecurityAlert to the AdvisoryGroup whose id is one of its exact
	// CVE ids (or, with no CVE, its GHSA ids).
	ReferencesAdvisory EdgeType = "REFERENCES_ADVISORY"
	// AffectedByImage is the "AFFECTED_BY_IMAGE" graph relationship type from
	// a ContainerImage to an AdvisoryGroup whose qualifying canonical winner
	// names the image's exact subject digest.
	AffectedByImage EdgeType = "AFFECTED_BY_IMAGE"
	// AffectedByWorkload is the "AFFECTED_BY_WORKLOAD" graph relationship
	// type from a Workload to an AdvisoryGroup whose qualifying canonical
	// winner names the workload id.
	AffectedByWorkload EdgeType = "AFFECTED_BY_WORKLOAD"
)
