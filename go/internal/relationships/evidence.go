// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"strings"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

type defaultEvidenceDiscoverer struct{}

func (defaultEvidenceDiscoverer) DiscoverEvidence(envelopes []facts.Envelope, catalog []CatalogEntry) []EvidenceFact {
	return DiscoverEvidence(envelopes, catalog)
}

func (defaultEvidenceDiscoverer) DiscoverEvidenceWithStats(envelopes []facts.Envelope, catalog []CatalogEntry) ([]EvidenceFact, DiscoveryStats) {
	return DiscoverEvidenceWithStats(envelopes, catalog)
}

func (defaultEvidenceDiscoverer) ResolveArgoCDGeneratorConfigRepos(envelopes []facts.Envelope, catalog []CatalogEntry) []ArgoCDGeneratorConfigRef {
	return ResolveArgoCDGeneratorConfigRepos(envelopes, catalog)
}

func (defaultEvidenceDiscoverer) ResolveGCPRelationshipRepoLinks(envelopes []facts.Envelope, catalog []CatalogEntry) []GCPRelationshipRepoLink {
	return ResolveGCPRelationshipRepoLinks(envelopes, catalog)
}

func init() {
	facts.RegisterRelationshipDiscoverer(defaultEvidenceDiscoverer{})
}

// CatalogEntry aliases the Layer 0 repository catalog entry.
type CatalogEntry = relcontract.CatalogEntry

// DiscoverEvidence scans fact envelopes for IaC relationship evidence
// (Terraform, Helm, ArgoCD, Kustomize, Flux, Crossplane packages) and returns discovered evidence
// facts. It discards the DiscoveryStats tallies DiscoverEvidenceWithStats
// returns; callers that need those tallies (for example, to emit the Flux
// cross-repo URL resolution telemetry) must call DiscoverEvidenceWithStats
// directly.
func DiscoverEvidence(envelopes []facts.Envelope, catalog []CatalogEntry) []EvidenceFact {
	evidence, _ := DiscoverEvidenceWithStats(envelopes, catalog)
	return evidence
}

// DiscoveryStats aliases the Layer 0 relationship discovery stats aggregate.
type DiscoveryStats = relcontract.DiscoveryStats

// DiscoverEvidenceWithStats is DiscoverEvidence plus the DiscoveryStats tally
// for outcomes an extractor intentionally does not turn into an EvidenceFact
// (an unresolved, ambiguous, or same-repo Flux GitRepository url). This is a
// new seam rather than a widened DiscoverEvidence signature (issue #5483 C2
// design note): every existing DiscoverEvidence caller stays untouched, and
// only the Postgres ingestion commit path -- the sole caller that needs the
// tally to emit eshu_dp_flux_cross_repo_url_resolution_total -- calls this
// function directly.
// discoveryEnvelopeEnricher is set only by tests so fixture envelopes that
// still carry raw content can be paired with parser-emitted parsed_file_data.
// Production discovery never parses source; a nil enricher is the live path.
var discoveryEnvelopeEnricher func([]facts.Envelope) []facts.Envelope

func DiscoverEvidenceWithStats(envelopes []facts.Envelope, catalog []CatalogEntry) ([]EvidenceFact, DiscoveryStats) {
	if len(envelopes) == 0 {
		return nil, DiscoveryStats{}
	}
	if discoveryEnvelopeEnricher != nil {
		envelopes = discoveryEnvelopeEnricher(envelopes)
	}

	var evidence []EvidenceFact
	var stats DiscoveryStats
	seen := make(map[evidenceKey]struct{})
	contentIndex, cfnExports, decodedByIndex := buildEvidenceIndexes(envelopes)
	matcher := newCatalogMatcher(catalog)

	for i := range envelopes {
		if envelopes[i].IsTombstone {
			continue
		}
		var decoded *decodedStructuredBuckets
		if d, ok := decodedByIndex[i]; ok {
			decoded = &d
		}
		discovered := discoverFromEnvelopeWithIndex(
			envelopes[i], matcher, seen, contentIndex, cfnExports, decoded, &stats,
		)
		evidence = append(evidence, discovered...)
	}

	return evidence, stats
}

// discoverStructuredParsedFileEvidence runs all structured parsed_file_data
// extractors for one file envelope, reusing pre-decoded Helm/Argo CD slices.
func discoverStructuredParsedFileEvidence(
	sourceRepoID, filePath, content, commitSHA string,
	helmKustomizeBlocked bool,
	parsedFileData map[string]any,
	contentIndex evidenceContentIndex,
	cfnExports cloudFormationExportIndex,
	decoded *decodedStructuredBuckets,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) ([]EvidenceFact, bool) {
	evidence, terraformResourcesParsed := discoverStructuredTerraformEvidence(
		sourceRepoID, filePath, commitSHA, parsedFileData, matcher, seen, stats,
	)
	evidence = append(evidence, discoverStructuredTerragruntConfigEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen,
	)...)
	if !helmKustomizeBlocked && decoded != nil && (len(decoded.helmCharts) > 0 || len(decoded.helmValues) > 0) {
		evidence = append(evidence, discoverStructuredHelmEvidence(
			sourceRepoID, filePath, commitSHA, parsedFileData, decoded, matcher, seen,
		)...)
	}
	if decoded != nil && (len(decoded.argoApplications) > 0 || len(decoded.argoAppSets) > 0) {
		evidence = append(evidence, discoverStructuredArgoCDEvidence(
			sourceRepoID, filePath, parsedFileData, decoded, matcher, seen, stats, contentIndex,
		)...)
	}
	evidence = append(evidence, discoverStructuredFluxEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen, stats,
	)...)
	evidence = append(evidence, discoverStructuredAnsibleEvidence(
		sourceRepoID, filePath, content, parsedFileData, matcher, seen,
	)...)
	evidence = append(evidence, discoverStructuredCloudFormationEvidence(
		sourceRepoID, filePath, commitSHA, parsedFileData, cfnExports, matcher, seen, stats,
	)...)
	evidence = append(evidence, discoverCrossplanePackageEvidence(
		sourceRepoID, filePath, commitSHA, parsedFileData, matcher, seen, stats,
	)...)
	evidence = append(evidence, discoverDockerComposeEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen,
	)...)
	evidence = append(evidence, discoverGitHubActionsEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen,
	)...)
	evidence = append(evidence, discoverPuppetEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen,
	)...)
	evidence = append(evidence, discoverChefEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen,
	)...)
	evidence = append(evidence, discoverSaltEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen,
	)...)
	return evidence, terraformResourcesParsed
}

// evidenceKey deduplicates evidence within a single discovery pass.
type evidenceKey struct {
	EvidenceKind   EvidenceKind
	SourceRepoID   string
	TargetRepoID   string
	SourceEntityID string
	TargetEntityID string
	Path           string
	MatchedValue   string
}

// helmChartFilenames are the recognized Helm chart metadata files.
var helmChartFilenames = map[string]struct{}{
	"chart.yaml": {},
	"chart.yml":  {},
}

// kustomizationFilenames are the recognized Kustomize files.
var kustomizationFilenames = map[string]struct{}{
	"kustomization.yaml": {},
	"kustomization.yml":  {},
}

func discoverFromEnvelopeWithIndex(
	envelope facts.Envelope,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	contentIndex evidenceContentIndex,
	cfnExports cloudFormationExportIndex,
	decoded *decodedStructuredBuckets,
	stats *DiscoveryStats,
) []EvidenceFact {
	if envelope.IsTombstone {
		return nil
	}
	if envelope.FactKind == cloud.GCPCloudRelationshipFactKind {
		return discoverGCPCloudRelationshipEvidence(envelope, matcher, seen)
	}

	// TODO(#4783 W1): fact kind "content" has no typed struct yet (producer
	// go/internal/collector/git/content/envelopes.go emits artifact_type,
	// content_path/content_body, etc.); route through the decode seam once the
	// content family lands in sdk/go/factschema.
	artifactType, _ := envelope.Payload["artifact_type"].(string)
	// This raw read of parsed_file_data itself is DELIBERATE, not a pending
	// migration (issue #5445 slice 1 review): routing it through
	// factschema.DecodeCodegraphFile would newly impose the "file" fact
	// kind's required-field dead-lettering (repo_id, relative_path,
	// parsed_file_data) on a pipeline that today tolerates a missing or
	// malformed parsed_file_data by producing no structured evidence -- a
	// much bigger behavior change than typing the INNER keys warrants. The
	// inner keys this map feeds ARE typed: discoverStructuredTerraformEvidence,
	// discoverStructuredHelmEvidence, discoverStructuredArgoCDEvidence, and
	// discoverStructuredFluxEvidence below each decode their own bucket
	// through a factschema.DecodeParsedFileData* accessor.
	parsedFileData := envelopeParsedFileData(envelope)
	sourceRepoID, filePath, content := envelopeContentIdentity(envelope)
	commitSHA := envelopeCommitSHA(envelope.Payload)

	if filePath == "" {
		return nil
	}
	if content == "" && len(parsedFileData) == 0 {
		return nil
	}

	var evidence []EvidenceFact

	// Issue #12708: Helm and Kustomize DEPLOYS_FROM discovery is skipped
	// under test, fixture, example, and template directories. The gate is
	// scoped to those two legs only, so other families and the parser's own
	// EXTENDS_BASE and template-value signals stay intact.
	helmKustomizeBlocked := hasHelmKustomizeBannedSegment(filePath)

	// Issue #13418: a file fact whose parser emitted terraform_resources
	// already carries the resource view, so its raw content is not re-parsed.
	if len(parsedFileData) > 0 {
		structured, _ := discoverStructuredParsedFileEvidence(
			sourceRepoID, filePath, content, commitSHA, helmKustomizeBlocked,
			parsedFileData, contentIndex, cfnExports, decoded, matcher, seen, stats,
		)
		evidence = append(evidence, structured...)
	}

	switch {
	case isPackerArtifact(artifactType, filePath, parsedFileData, content, stats):
		evidence = append(evidence, discoverPackerEvidence(
			sourceRepoID, filePath, parsedFileData, matcher, seen,
		)...)
	case helmKustomizeBlocked && (isHelmArtifact(artifactType, filePath) || isKustomizeArtifact(filePath)):
		// #12708: no Helm or Kustomize DEPLOYS_FROM under a banned segment,
		// and no fall-through into another extractor for that file.
	case isKustomizeArtifact(filePath):
		if decoded != nil && len(decoded.kustomizeOverlays) > 0 {
			evidence = append(evidence, discoverStructuredKustomizeEvidence(
				sourceRepoID, filePath, commitSHA, parsedFileData, decoded, matcher, seen,
			)...)
		}
	case isJenkinsArtifact(filePath):
		evidence = append(evidence, discoverJenkinsEvidence(
			sourceRepoID, filePath, commitSHA, parsedFileData, matcher, seen,
		)...)
	case isDockerfileArtifact(artifactType, filePath):
		evidence = append(evidence, discoverDockerfileEvidence(
			sourceRepoID, filePath, commitSHA, parsedFileData, matcher, seen,
		)...)
	}

	return evidence
}

func envelopeParsedFileData(envelope facts.Envelope) map[string]any {
	parsedFileData, _ := envelope.Payload["parsed_file_data"].(map[string]any)
	return parsedFileData
}

func sourceRepositoryIDFromEnvelope(envelope facts.Envelope) string {
	// TODO(#4783 W1): this reads repo_id raw because it is fact-kind-agnostic —
	// it serves the typed "file" kind (codegraphv1.File) AND the untyped
	// "content" kind, which has no typed struct yet (producer
	// go/internal/collector/git/content/envelopes.go). Route each caller
	// through its kind's decode seam once the content family lands.
	if repoID, _ := envelope.Payload["repo_id"].(string); strings.TrimSpace(repoID) != "" {
		return strings.TrimSpace(repoID)
	}
	return normalizeRepositoryIdentifier(envelope.ScopeID)
}

func normalizeRepositoryIdentifier(value string) string {
	value = strings.TrimSpace(value)
	if idx := strings.Index(value, "repository:"); idx > 0 {
		prefix := value[:idx]
		if strings.HasSuffix(prefix, "scope:") {
			return value[idx:]
		}
	}
	return value
}

// isHelmArtifact checks if a file is a Helm chart file.
func isHelmArtifact(artifactType, filePath string) bool {
	if artifactType == "helm" {
		return true
	}
	lowerName := strings.ToLower(fileBaseName(filePath))
	if _, ok := helmChartFilenames[lowerName]; ok {
		return true
	}
	if !strings.HasSuffix(lowerName, ".yaml") && !strings.HasSuffix(lowerName, ".yml") {
		return false
	}
	return lowerName == "values.yaml" ||
		lowerName == "values.yml" ||
		strings.HasPrefix(lowerName, "values.") ||
		strings.HasPrefix(lowerName, "values-")
}

// isKustomizeArtifact checks if a file is a Kustomize file.
func isKustomizeArtifact(filePath string) bool {
	lowerName := strings.ToLower(fileBaseName(filePath))
	_, ok := kustomizationFilenames[lowerName]
	return ok
}

// isArgoCDArtifact checks if content appears to be an ArgoCD Application spec.
func isArgoCDArtifact(artifactType, content string) bool {
	if artifactType == "argocd" {
		return true
	}
	return strings.Contains(content, "kind: Application") ||
		strings.Contains(content, "kind: ApplicationSet")
}

func isDockerfileArtifact(artifactType, filePath string) bool {
	if strings.EqualFold(artifactType, "dockerfile") {
		return true
	}
	lowerName := strings.ToLower(fileBaseName(filePath))
	return lowerName == "dockerfile" || strings.HasPrefix(lowerName, "dockerfile.")
}

func isJenkinsArtifact(filePath string) bool {
	base := strings.ToLower(fileBaseName(filePath))
	return base == "jenkinsfile" || strings.HasPrefix(base, "jenkinsfile.")
}

// fileBaseName returns the last path component of a file path.
func fileBaseName(path string) string {
	idx := strings.LastIndex(path, "/")
	if idx < 0 {
		return path
	}
	return path[idx+1:]
}
