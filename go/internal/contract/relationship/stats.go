// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

// CatalogEntry maps one repository to its known aliases for matching.
type CatalogEntry struct {
	RepoID    string
	Aliases   []string
	RemoteURL string
}

// ArgoCDGeneratorConfigRef names a config repository an ArgoCD ApplicationSet's
// git file generator targets.
type ArgoCDGeneratorConfigRef struct {
	ConfigRepoID string
}

// GCPRelationshipRepoLink names the source and target repository identities a
// supported gcp_cloud_relationship fact resolves to against a catalog.
type GCPRelationshipRepoLink struct {
	SourceRepoID string
	TargetRepoID string
}

// ApplicationSet template-source outcome labels.
const (
	ApplicationSetTemplateSourceOutcomeDeploySource                = "deploy_source"
	ApplicationSetTemplateSourceOutcomeSelfReference               = "template_source_self_reference"
	ApplicationSetTemplateSourceOutcomeControlConfig               = "template_source_control_config"
	ApplicationSetTemplateSourceOutcomeSkippedControlRepo          = "skipped_control_repo"
	ApplicationSetTemplateSourceOutcomeSkippedTemplatedDestination = "skipped_templated_destination"
)

// ApplicationSetTemplateSourceStats tallies ApplicationSet template-source
// outcomes for one discovery pass.
type ApplicationSetTemplateSourceStats struct {
	DeploySource                int
	SelfReference               int
	ControlConfig               int
	SkippedControlRepo          int
	SkippedTemplatedDestination int
}

// Record increments the counter for outcome.
func (s *ApplicationSetTemplateSourceStats) Record(outcome string) {
	if s == nil {
		return
	}
	switch outcome {
	case ApplicationSetTemplateSourceOutcomeDeploySource:
		s.DeploySource++
	case ApplicationSetTemplateSourceOutcomeSelfReference:
		s.SelfReference++
	case ApplicationSetTemplateSourceOutcomeControlConfig:
		s.ControlConfig++
	case ApplicationSetTemplateSourceOutcomeSkippedControlRepo:
		s.SkippedControlRepo++
	case ApplicationSetTemplateSourceOutcomeSkippedTemplatedDestination:
		s.SkippedTemplatedDestination++
	}
}

// Crossplane package reference resolution outcome labels.
const (
	CrossplanePackageResolutionOutcomeLinked     = "linked"
	CrossplanePackageResolutionOutcomeUnresolved = "unresolved"
	CrossplanePackageResolutionOutcomeAmbiguous  = "ambiguous"
	CrossplanePackageResolutionOutcomeSelf       = "self"
)

// CrossplanePackageResolutionStats tallies Crossplane package resolution
// outcomes for one discovery pass.
type CrossplanePackageResolutionStats struct {
	Linked     int
	Unresolved int
	Ambiguous  int
	Self       int
}

// Record increments the counter for outcome.
func (s *CrossplanePackageResolutionStats) Record(outcome string) {
	if s == nil {
		return
	}
	switch outcome {
	case CrossplanePackageResolutionOutcomeLinked:
		s.Linked++
	case CrossplanePackageResolutionOutcomeUnresolved:
		s.Unresolved++
	case CrossplanePackageResolutionOutcomeAmbiguous:
		s.Ambiguous++
	case CrossplanePackageResolutionOutcomeSelf:
		s.Self++
	}
}

// Flux cross-repo URL resolution outcome labels.
const (
	FluxCrossRepoURLResolutionOutcomeLinked     = "linked"
	FluxCrossRepoURLResolutionOutcomeUnresolved = "unresolved"
	FluxCrossRepoURLResolutionOutcomeAmbiguous  = "ambiguous"
	FluxCrossRepoURLResolutionOutcomeSelf       = "self"
)

// FluxCrossRepoURLResolutionStats tallies strict-URL resolution outcomes for
// one discovery pass.
type FluxCrossRepoURLResolutionStats struct {
	Linked     int
	Unresolved int
	Ambiguous  int
	Self       int
}

// Record increments the counter for outcome.
func (s *FluxCrossRepoURLResolutionStats) Record(outcome string) {
	if s == nil {
		return
	}
	switch outcome {
	case FluxCrossRepoURLResolutionOutcomeLinked:
		s.Linked++
	case FluxCrossRepoURLResolutionOutcomeUnresolved:
		s.Unresolved++
	case FluxCrossRepoURLResolutionOutcomeAmbiguous:
		s.Ambiguous++
	case FluxCrossRepoURLResolutionOutcomeSelf:
		s.Self++
	}
}

// CloudFormation cross-stack resolution outcome labels.
const (
	CloudFormationCrossStackOutcomeResolved         = "resolved"
	CloudFormationCrossStackOutcomeNoExporter       = "no_exporter"
	CloudFormationCrossStackOutcomeMultiExporter    = "multi_exporter"
	CloudFormationCrossStackOutcomeConditionSkipped = "condition_skipped"
)

// CloudFormationCrossStackStats tallies CloudFormation fail-closed outcomes
// for one discovery pass: imports resolved to exactly one exporting
// repository, imports with no other exporter, imports with several exporters
// (ambiguous), and TemplateURL resources skipped because their evaluated
// condition is false.
type CloudFormationCrossStackStats struct {
	Resolved         int
	NoExporter       int
	MultiExporter    int
	ConditionSkipped int
}

// Record increments the counter for outcome.
func (s *CloudFormationCrossStackStats) Record(outcome string) {
	if s == nil {
		return
	}
	switch outcome {
	case CloudFormationCrossStackOutcomeResolved:
		s.Resolved++
	case CloudFormationCrossStackOutcomeNoExporter:
		s.NoExporter++
	case CloudFormationCrossStackOutcomeMultiExporter:
		s.MultiExporter++
	case CloudFormationCrossStackOutcomeConditionSkipped:
		s.ConditionSkipped++
	}
}

// PackerParseErrorStats counts Packer template parse errors during discovery.
// Core discovery no longer reparses Packer HCL or JSON: malformed templates
// arrive without packer_metadata and emit neither evidence nor a parse-error
// tally. The fields remain so existing stats consumers keep a stable shape;
// both stay zero after the raw-parse retirement.
type PackerParseErrorStats struct {
	HCL  int
	JSON int
}

// TerraformSchemaStats counts Terraform schema registry resolution outcomes.
type TerraformSchemaStats struct {
	Exact         int
	UnionFallback int
	NotFound      int
	LoadFailures  int
	ParseErrors   int
}

// DiscoveryStats aggregates DiscoverEvidenceWithStats outcomes that are not
// representable as an EvidenceFact row.
type DiscoveryStats struct {
	FluxCrossRepoURLResolution   FluxCrossRepoURLResolutionStats
	ApplicationSetTemplateSource ApplicationSetTemplateSourceStats
	CrossplanePackageResolution  CrossplanePackageResolutionStats
	CloudFormationCrossStack     CloudFormationCrossStackStats
	PackerParseErrors            PackerParseErrorStats
	TerraformSchema              TerraformSchemaStats
}

// RecordApplicationSetTemplateSource tallies one ApplicationSet outcome when s is non-nil.
func (s *DiscoveryStats) RecordApplicationSetTemplateSource(outcome string) {
	if s == nil {
		return
	}
	s.ApplicationSetTemplateSource.Record(outcome)
}

// RecordCloudFormationCrossStack tallies one CloudFormation outcome when s is non-nil.
func (s *DiscoveryStats) RecordCloudFormationCrossStack(outcome string) {
	if s == nil {
		return
	}
	s.CloudFormationCrossStack.Record(outcome)
}

// RecordFluxCrossRepoURLResolution tallies one Flux cross-repo URL outcome when s is non-nil.
func (s *DiscoveryStats) RecordFluxCrossRepoURLResolution(outcome string) {
	if s == nil {
		return
	}
	s.FluxCrossRepoURLResolution.Record(outcome)
}

// EvidenceDiscoverer is the parameterized discovery seam implemented by
// go/internal/relationships and consumed by storage/postgres backfill and
// ingestion paths without an upward import.
type EvidenceDiscoverer[E any] interface {
	DiscoverEvidence(envelopes []E, catalog []CatalogEntry) []EvidenceFact
	DiscoverEvidenceWithStats(envelopes []E, catalog []CatalogEntry) ([]EvidenceFact, DiscoveryStats)
	ResolveArgoCDGeneratorConfigRepos(envelopes []E, catalog []CatalogEntry) []ArgoCDGeneratorConfigRef
	ResolveGCPRelationshipRepoLinks(envelopes []E, catalog []CatalogEntry) []GCPRelationshipRepoLink
}
