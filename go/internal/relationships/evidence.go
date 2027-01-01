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
func DiscoverEvidenceWithStats(envelopes []facts.Envelope, catalog []CatalogEntry) ([]EvidenceFact, DiscoveryStats) {
	if len(envelopes) == 0 {
		return nil, DiscoveryStats{}
	}

	var evidence []EvidenceFact
	var stats DiscoveryStats
	seen := make(map[evidenceKey]struct{})
	contentIndex, structuredCoverage, cfnExports, decodedByIndex := buildEvidenceIndexes(envelopes)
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
			envelopes[i], matcher, seen, contentIndex, structuredCoverage, cfnExports, decoded, &stats,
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
	cfnExports cloudFormationExportIndex,
	decoded *decodedStructuredBuckets,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) ([]EvidenceFact, bool) {
	evidence, terraformResourcesParsed := discoverStructuredTerraformEvidence(
		sourceRepoID, filePath, parsedFileData, matcher, seen, stats,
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
			sourceRepoID, filePath, parsedFileData, decoded, matcher, seen, stats,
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
	structuredCoverage structuredFileCoverage,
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
	terraformResourcesParsed := false
	if len(parsedFileData) > 0 {
		var structured []EvidenceFact
		structured, terraformResourcesParsed = discoverStructuredParsedFileEvidence(
			sourceRepoID, filePath, content, commitSHA, helmKustomizeBlocked,
			parsedFileData, cfnExports, decoded, matcher, seen, stats,
		)
		evidence = append(evidence, structured...)
	}

	// Crossplane package references (issue #12641) run outside the
	// artifact-type switch below: a crossplane.yaml or an install manifest
	// can share a file with any other YAML family, and the switch stops at
	// the first matching case.
	if isCrossplanePackageCandidate(filePath, content) {
		evidence = append(evidence, discoverCrossplanePackageEvidence(
			sourceRepoID, filePath, content, commitSHA, matcher, seen, stats,
		)...)
	}

	switch {
	case isPackerArtifact(artifactType, filePath, parsedFileData, content, stats):
		evidence = append(evidence, discoverPackerEvidence(
			sourceRepoID, filePath, parsedFileData, matcher, seen,
		)...)
	case isTerraformArtifact(artifactType, filePath):
		evidence = append(evidence, discoverTerraformEvidence(
			sourceRepoID, filePath, content, commitSHA, terraformResourcesParsed, matcher, seen, stats,
		)...)
	case helmKustomizeBlocked && (isHelmArtifact(artifactType, filePath) || isKustomizeArtifact(filePath)):
		// #12708: no Helm or Kustomize DEPLOYS_FROM under a banned segment,
		// and no fall-through into another extractor for that file.
	case isHelmArtifact(artifactType, filePath):
		if structuredCoverage.coversHelm(sourceRepoID, filePath) {
			break
		}
		if structuredCoverage.coversHelmDependencies(sourceRepoID, filePath) {
			evidence = append(evidence, discoverHelmChartHomeAndSourcesEvidence(
				sourceRepoID, filePath, content, commitSHA, matcher, seen,
			)...)
			break
		}
		evidence = append(evidence, discoverHelmEvidence(
			sourceRepoID, filePath, content, commitSHA, matcher, seen,
		)...)
	// Kustomize reads the parser's kustomize_overlays bucket when a file fact
	// carries structured data for this (repo, path), and skips the raw YAML
	// fallback on both the file fact and any sibling content fact (#13751).
	case isKustomizeArtifact(filePath):
		if len(parsedFileData) > 0 {
			if decoded != nil && len(decoded.kustomizeOverlays) > 0 {
				evidence = append(evidence, discoverStructuredKustomizeEvidence(
					sourceRepoID, filePath, commitSHA, parsedFileData, decoded, matcher, seen,
				)...)
			}
			break
		}
		if structuredCoverage.coversKustomize(sourceRepoID, filePath) {
			break
		}
		evidence = append(evidence, discoverKustomizeEvidence(
			sourceRepoID, filePath, content, commitSHA, matcher, seen,
		)...)
	case isArgoCDArtifact(artifactType, content):
		if structuredCoverage.coversArgoCD(sourceRepoID, filePath) {
			break
		}
		evidence = append(evidence, discoverArgoCDEvidence(
			sourceRepoID, filePath, content, matcher, seen, contentIndex, stats,
		)...)
	case isJenkinsArtifact(filePath):
		evidence = append(evidence, discoverJenkinsEvidence(
			sourceRepoID, filePath, content, commitSHA, parsedFileData, matcher, seen,
		)...)
	case isPuppetArtifact(filePath):
		evidence = append(evidence, discoverPuppetEvidence(
			sourceRepoID, filePath, content, matcher, seen,
		)...)
	case isChefArtifact(filePath):
		evidence = append(evidence, discoverChefEvidence(
			sourceRepoID, filePath, content, matcher, seen,
		)...)
	case isDockerfileArtifact(artifactType, filePath):
		evidence = append(evidence, discoverDockerfileEvidence(
			sourceRepoID, filePath, commitSHA, parsedFileData, matcher, seen,
		)...)
	case artifactType == "docker_compose":
		evidence = append(evidence, discoverDockerComposeEvidence(
			sourceRepoID, filePath, content, matcher, seen,
		)...)
	case artifactType == "github_actions_workflow":
		evidence = append(evidence, discoverGitHubActionsEvidence(
			sourceRepoID, filePath, content, matcher, seen,
		)...)
	case isAnsibleArtifact(artifactType, filePath):
		if structuredCoverage.coversAnsible(sourceRepoID, filePath) {
			break
		}
		evidence = append(evidence, discoverAnsibleEvidence(
			sourceRepoID, filePath, content, matcher, seen,
		)...)
	case isSaltGitfsArtifact(content):
		// Content-based fallback: runs only after every artifact-type-specific
		// case above, so a known YAML artifact (Compose, GitHub Actions, …) is
		// never preempted by a file that merely contains a top-level
		// gitfs_remotes key. A genuine Salt config matches no other case.
		evidence = append(evidence, discoverSaltEvidence(
			sourceRepoID, filePath, content, matcher, seen,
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

// discoverHelmEvidence extracts DEPLOYS_FROM evidence from Helm Chart.yaml
// content. commitSHA is forwarded from the fact envelope's commit_sha payload
// field and stored in Details so Canonical() can project a typed byte-level
// citation.
//
// Neither Chart.yaml nor values files run a raw YAML scalar scan (issues
// #12640 and #12696): every `key: value` scalar was matched against the
// catalog, so generic words such as `install`, `report`, or `s3` in a chart
// description, keyword, or maintainer field became bogus DEPLOYS_FROM edges.
// Chart.yaml evidence comes only from the fields that name a deployment
// source (helmChartReferenceStrings). Values evidence comes exclusively from
// the structured helm_values.image_repositories bucket in
// discoverStructuredHelmEvidence; when parsed data is absent, no evidence is
// emitted. Accuracy beats recall.
func discoverHelmEvidence(
	sourceRepoID, filePath, content, commitSHA string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	return discoverHelmChartEvidence(sourceRepoID, filePath, content, commitSHA, true, matcher, seen)
}

// discoverHelmChartHomeAndSourcesEvidence extracts only URL-shaped `home` and
// `sources` from Chart.yaml when a sibling file fact already covered
// `dependencies` via structured helm_charts (eshu-parser v0.4.0 emits
// dependencies/dependency_repositories only, not home/sources).
func discoverHelmChartHomeAndSourcesEvidence(
	sourceRepoID, filePath, content, commitSHA string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	return discoverHelmChartEvidence(sourceRepoID, filePath, content, commitSHA, false, matcher, seen)
}

func discoverHelmChartEvidence(
	sourceRepoID, filePath, content, commitSHA string,
	includeDependencies bool,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	lowerName := strings.ToLower(fileBaseName(filePath))
	if _, ok := helmChartFilenames[lowerName]; !ok {
		return nil
	}
	evidenceKind := EvidenceKindHelmChart
	rationale := "Helm chart metadata references the target repository"
	confidence := DefaultConfidenceRegistry.ConfidenceFor(evidenceKind)

	// The document walk does not track byte positions; we pass only the
	// commit_sha so Canonical() at least gets a version pin. Line/byte offsets
	// remain zero (safe degradation) for this code path.
	extra := mergeCommitSHA(nil, commitSHA)

	var evidence []EvidenceFact
	for _, document := range parseYAMLDocuments(content) {
		var candidates []string
		if includeDependencies {
			candidates = helmChartReferenceStrings(document)
		} else {
			candidates = helmChartHomeAndSourcesStrings(document)
		}
		for _, candidate := range candidates {
			evidence = append(evidence, matchCatalogScoped(
				sourceRepoID, candidate, filePath,
				evidenceKind, RelDeploysFrom, confidence, rationale,
				"helm", matcher, seen, extra,
			)...)
		}
	}

	return evidence
}

func helmChartHomeAndSourcesStrings(document map[string]any) []string {
	var result []string
	for _, source := range gatherStrings(document, "sources") {
		if isURLShapedRef(source) {
			result = append(result, source)
		}
	}
	if home := stringValue(document["home"]); home != "" && isURLShapedRef(home) {
		result = append(result, home)
	}
	return uniqueStrings(result)
}

// helmChartReferenceStrings returns the Chart.yaml values that name a
// deployment source: URL-shaped `home` and `sources` entries, plus each
// dependency `name` and `repository`. The chart's own `name` is never a
// candidate: a shared chart library defining a chart named after a
// downstream service must not gain an inverted edge to that service (issue
// #12708). Bare non-URL `home` or `sources` words are also ignored.
// Free-text fields (description, keywords, maintainers, annotations,
// appVersion) are deliberately not read. Dependency repositories are
// normalized the same way the structured path normalizes them, so a
// `file://../checkout` dependency matches the same value on both paths and
// dedupes through `seen`.
func helmChartReferenceStrings(document map[string]any) []string {
	result := helmChartHomeAndSourcesStrings(document)
	result = append(result, gatherObjectStrings(document, "dependencies", "name")...)
	for _, repository := range gatherObjectStrings(document, "dependencies", "repository") {
		if normalized := normalizeHelmRefValue(repository); normalized != "" {
			result = append(result, normalized)
		}
	}
	return uniqueStrings(result)
}

// discoverKustomizeEvidence extracts DEPLOYS_FROM evidence from Kustomize overlays.
// commitSHA is forwarded from the fact envelope's commit_sha payload field and
// stored in Details so Canonical() can project a typed version pin.
//
// Evidence comes only from the parsed document's resources, components, bases,
// helmCharts, and images fields (issue #12696). An earlier version also ran a
// regex over the whole file and offered every `key: value` scalar to the
// catalog, so inline IAM policy patches (`Action: s3:GetObject`) and
// annotation values became bogus KUSTOMIZE_RESOURCE_REFERENCE edges.
func discoverKustomizeEvidence(
	sourceRepoID, filePath, content, commitSHA string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, document := range parseYAMLDocuments(content) {
		evidence = append(evidence, discoverKustomizeDocumentEvidence(
			sourceRepoID, filePath, document, matcher, seen, commitSHA,
		)...)
	}

	return evidence
}

// discoverArgoCDEvidence extracts ArgoCD Application source references.
func discoverArgoCDEvidence(
	sourceRepoID, filePath, content string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	contentIndex evidenceContentIndex,
	stats *DiscoveryStats,
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, document := range parseYAMLDocuments(content) {
		evidence = append(evidence, discoverArgoCDDocumentEvidence(
			sourceRepoID, filePath, document, matcher, seen, contentIndex, stats,
		)...)
	}

	return evidence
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
