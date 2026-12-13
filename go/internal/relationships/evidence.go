// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// CatalogEntry maps one repository to its known aliases for matching.
type CatalogEntry struct {
	RepoID  string
	Aliases []string
	// RemoteURL is the repositoryidentity.NormalizeRemoteURL-normalized git
	// remote for this repository (issue #5483 C2). It is used ONLY by
	// discoverStructuredFluxEvidence's STRICT equality resolution -- never
	// folded into Aliases, because Aliases feeds the fuzzy token matcher
	// (catalog_matcher.go) and the #3521 alias-drift comparison, and a raw
	// URL would perturb both. Empty when the repository fact carried no
	// remote_url.
	RemoteURL string
}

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

// DiscoveryStats aggregates DiscoverEvidenceWithStats outcomes that are not
// representable as an EvidenceFact row -- the Flux cross-repo URL resolution
// tally (issue #5483 C2), the ApplicationSet template-source tally (issue
// #7767), and the Crossplane package resolution tally (issue #12641). It is additive so future extractors can
// grow their own tally without widening DiscoverEvidence's signature for
// every caller.
type DiscoveryStats struct {
	FluxCrossRepoURLResolution   FluxCrossRepoURLResolutionStats
	ApplicationSetTemplateSource ApplicationSetTemplateSourceStats
	CrossplanePackageResolution  CrossplanePackageResolutionStats
	// TerraformRemoteStateResolution tallies terraform_remote_state reads
	// (issue #12701).
	TerraformRemoteStateResolution TerraformRemoteStateResolutionStats
}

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
	contentIndex := buildEvidenceContentIndex(envelopes)
	matcher := newCatalogMatcher(catalog)

	for i := range envelopes {
		if envelopes[i].IsTombstone {
			continue
		}
		discovered := discoverFromEnvelopeWithIndex(envelopes[i], matcher, seen, contentIndex, &stats)
		evidence = append(evidence, discovered...)
	}
	evidence = append(evidence, discoverRemoteStateAcrossEnvelopes(envelopes, seen, &stats.TerraformRemoteStateResolution)...)

	return evidence, stats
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
	parsedFileData, _ := envelope.Payload["parsed_file_data"].(map[string]any)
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

	if len(parsedFileData) > 0 {
		evidence = append(evidence, discoverStructuredTerraformEvidence(
			sourceRepoID, filePath, parsedFileData, matcher, seen,
		)...)
		evidence = append(evidence, discoverStructuredTerragruntConfigEvidence(
			sourceRepoID, filePath, parsedFileData, matcher, seen,
		)...)
		if !helmKustomizeBlocked {
			evidence = append(evidence, discoverStructuredHelmEvidence(
				sourceRepoID, filePath, parsedFileData, matcher, seen,
			)...)
		}
		evidence = append(evidence, discoverStructuredArgoCDEvidence(
			sourceRepoID, filePath, parsedFileData, matcher, seen, stats,
		)...)
		evidence = append(evidence, discoverStructuredFluxEvidence(
			sourceRepoID, filePath, parsedFileData, matcher, seen, stats,
		)...)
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
	case isPackerArtifact(artifactType, filePath, parsedFileData, content):
		evidence = append(evidence, discoverPackerEvidence(
			sourceRepoID, filePath, content, parsedFileData, matcher, seen,
		)...)
	case isTerraformArtifact(artifactType, filePath):
		evidence = append(evidence, discoverTerraformEvidence(
			sourceRepoID, filePath, content, commitSHA, matcher, seen,
		)...)
	case helmKustomizeBlocked && (isHelmArtifact(artifactType, filePath) || isKustomizeArtifact(filePath)):
		// #12708: no Helm or Kustomize DEPLOYS_FROM under a banned segment,
		// and no fall-through into another extractor for that file.
	case isHelmArtifact(artifactType, filePath):
		evidence = append(evidence, discoverHelmEvidence(
			sourceRepoID, filePath, content, commitSHA, matcher, seen,
		)...)
	// Kustomize reads the parser's kustomize_overlays bucket when the file was
	// parsed, and re-parses raw content only when it was not.
	//
	// Both reads draw from the same fields (resources, components, bases,
	// helmCharts, images) and apply the same local-manifest guard, so they
	// agree on what reaches the catalog matcher. Neither runs a whole-file
	// scalar scan (issue #12696). TestStructuredKustomizeCoversEveryRawValue
	// asserts that everything the structured read produces, the raw read also
	// produces.
	//
	// Preferring the bucket here is about not parsing one file twice for one
	// fact. It does NOT remove the second parse overall: the collector emits a
	// content fact and a file fact per file, and only the file fact carries
	// parsed_file_data, so the content fact still arrives here and takes the
	// raw branch. That is why the two paths have to agree rather than one
	// suppressing the other: they both run, on different facts, and their
	// evidence unions through `seen` (#5609).
	case isKustomizeArtifact(filePath):
		if len(parsedFileData) > 0 {
			evidence = append(evidence, discoverStructuredKustomizeEvidence(
				sourceRepoID, filePath, commitSHA, parsedFileData, matcher, seen,
			)...)
			break
		}
		evidence = append(evidence, discoverKustomizeEvidence(
			sourceRepoID, filePath, content, commitSHA, matcher, seen,
		)...)
	case isArgoCDArtifact(artifactType, content):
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

// envelopeParsedFileData returns the envelope's raw parsed_file_data map, or
// nil. It shares discoverFromEnvelopeWithIndex's deliberate raw read (see the
// comment there) so cross-envelope extractors such as the
// terraform_remote_state pass read the same map the same way.
func envelopeParsedFileData(envelope facts.Envelope) map[string]any {
	parsed, _ := envelope.Payload["parsed_file_data"].(map[string]any)
	return parsed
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
		for _, candidate := range helmChartReferenceStrings(document) {
			evidence = append(evidence, matchCatalogScoped(
				sourceRepoID, candidate, filePath,
				evidenceKind, RelDeploysFrom, confidence, rationale,
				"helm", matcher, seen, extra,
			)...)
		}
	}

	return evidence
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
	var result []string
	for _, source := range gatherStrings(document, "sources") {
		if isURLShapedRef(source) {
			result = append(result, source)
		}
	}
	if home := stringValue(document["home"]); home != "" && isURLShapedRef(home) {
		result = append(result, home)
	}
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
