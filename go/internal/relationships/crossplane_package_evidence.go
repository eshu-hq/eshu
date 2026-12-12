// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"sort"
	"strings"
)

// Crossplane package reference resolution outcomes (issue #12641). This is
// the closed, bounded label set discoverCrossplanePackageEvidence tallies
// into CrossplanePackageResolutionStats and the
// eshu_dp_crossplane_package_resolution_total metric's outcome label.
const (
	// CrossplanePackageResolutionOutcomeLinked is the outcome when a package
	// reference resolves to exactly one OTHER catalog repository: an
	// EvidenceFact is emitted.
	CrossplanePackageResolutionOutcomeLinked = "linked"
	// CrossplanePackageResolutionOutcomeUnresolved is the outcome when no
	// catalog repository matches the reference, for example an upstream
	// community package Eshu has not indexed.
	CrossplanePackageResolutionOutcomeUnresolved = "unresolved"
	// CrossplanePackageResolutionOutcomeAmbiguous is the outcome when 2+
	// catalog repositories match the reference. No edge is guessed.
	CrossplanePackageResolutionOutcomeAmbiguous = "ambiguous"
	// CrossplanePackageResolutionOutcomeSelf is the outcome when the sole
	// match is the repository hosting the manifest, such as an example
	// install manifest inside the package's own repository.
	CrossplanePackageResolutionOutcomeSelf = "self"
)

// Crossplane package match modes, recorded in Details["crossplane_match_mode"].
const (
	crossplanePackageMatchModeOwnerSlug      = "owner_slug"
	crossplanePackageMatchModeRepositoryName = "repository_name"
)

// CrossplanePackageResolutionStats tallies discoverCrossplanePackageEvidence's
// outcomes for one discovery pass. Every parseable package reference
// considered lands in exactly one counter, per envelope that carries it, the
// same per-considered-reference granularity as FluxCrossRepoURLResolutionStats.
type CrossplanePackageResolutionStats struct {
	Linked     int
	Unresolved int
	Ambiguous  int
	Self       int
}

func (s *CrossplanePackageResolutionStats) record(outcome string) {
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

// crossplanePackageKinds are the package object kinds whose spec.package (in
// pkg.crossplane.io) or whose metadata (in meta.pkg.crossplane.io) names an
// OCI package. Other pkg.crossplane.io kinds, such as
// DeploymentRuntimeConfig, never name a package source.
var crossplanePackageKinds = map[string]struct{}{
	"Configuration": {},
	"Provider":      {},
	"Function":      {},
}

// crossplaneDependencyKindKeys maps a spec.dependsOn key to the package kind
// it names. Crossplane v1 metadata uses configuration/provider/function; the
// newer form uses package plus an explicit kind.
var crossplaneDependencyKindKeys = [...]struct{ key, kind string }{
	{"configuration", "Configuration"},
	{"provider", "Provider"},
	{"function", "Function"},
}

// isCrossplanePackageCandidate is the cheap gate in front of the YAML parse.
// Every content fact passes through discovery, so only YAML files that
// mention a Crossplane package API group are decoded.
func isCrossplanePackageCandidate(filePath, content string) bool {
	lower := strings.ToLower(filePath)
	if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
		return false
	}
	return strings.Contains(content, "pkg.crossplane.io/")
}

// discoverCrossplanePackageEvidence links Crossplane package references to
// the repositories that build those packages (issue #12641):
//   - a pkg.crossplane.io Configuration/Provider/Function spec.package becomes
//     CROSSPLANE_PACKAGE_INSTALL (DEPLOYS_FROM), and
//   - a meta.pkg.crossplane.io package's spec.dependsOn entry becomes
//     CROSSPLANE_PACKAGE_DEPENDENCY (DEPENDS_ON).
//
// It reads raw YAML documents, like discoverArgoCDEvidence, rather than a
// parser bucket: a typed parsed_file_data bucket would need an eshu-sdk
// factschema release, and the content fact already carries the manifest.
//
// Resolution is exact and fails closed; it never uses the fuzzy token matcher
// (see resolveCrossplanePackage). seen dedupes the content and file facts
// that describe the same path.
func discoverCrossplanePackageEvidence(
	sourceRepoID, filePath, content, commitSHA string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, document := range parseYAMLDocuments(content) {
		apiVersion, _ := document["apiVersion"].(string)
		kind, _ := document["kind"].(string)
		if _, ok := crossplanePackageKinds[kind]; !ok {
			continue
		}
		spec, _ := nestedMap(document, "spec")
		objectName := crossplaneObjectName(document)
		switch {
		case strings.HasPrefix(apiVersion, "pkg.crossplane.io/"):
			pkg, _ := spec["package"].(string)
			evidence = appendCrossplanePackageEvidence(evidence, crossplanePackageReference{
				kind: kind, raw: pkg, objectName: objectName,
				evidenceKind: EvidenceKindCrossplanePackageInstall, relType: RelDeploysFrom,
			}, sourceRepoID, filePath, commitSHA, matcher, seen, stats)
		case strings.HasPrefix(apiVersion, "meta.pkg.crossplane.io/"):
			dependencies, _ := spec["dependsOn"].([]any)
			for _, item := range dependencies {
				dependency, _ := item.(map[string]any)
				depKind, pkg := crossplaneDependencyReference(dependency)
				evidence = appendCrossplanePackageEvidence(evidence, crossplanePackageReference{
					kind: depKind, raw: pkg, objectName: objectName,
					evidenceKind: EvidenceKindCrossplanePackageDependency, relType: RelDependsOn,
				}, sourceRepoID, filePath, commitSHA, matcher, seen, stats)
			}
		}
	}
	return evidence
}

// crossplanePackageReference is one package reference found in a manifest.
type crossplanePackageReference struct {
	kind         string
	raw          string
	objectName   string
	evidenceKind EvidenceKind
	relType      RelationshipType
}

func appendCrossplanePackageEvidence(
	evidence []EvidenceFact,
	reference crossplanePackageReference,
	sourceRepoID, filePath, commitSHA string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) []EvidenceFact {
	ref, ok := parseCrossplanePackageRef(reference.raw)
	if !ok {
		return evidence
	}
	targets, mode, identity := resolveCrossplanePackage(ref, matcher)
	outcome := crossplanePackageOutcome(targets, sourceRepoID)
	if stats != nil {
		stats.CrossplanePackageResolution.record(outcome)
	}
	if outcome != CrossplanePackageResolutionOutcomeLinked {
		return evidence
	}

	key := evidenceKey{
		EvidenceKind: reference.evidenceKind,
		SourceRepoID: sourceRepoID,
		TargetRepoID: targets[0],
		Path:         filePath,
		MatchedValue: identity,
	}
	if _, exists := seen[key]; exists {
		return evidence
	}
	seen[key] = struct{}{}

	details := mergeCommitSHA(map[string]any{
		"path":                        filePath,
		"extractor":                   "crossplane",
		"crossplane_package":          strings.TrimSpace(reference.raw),
		"crossplane_package_kind":     reference.kind,
		"crossplane_object_name":      reference.objectName,
		"crossplane_match_mode":       mode,
		"crossplane_package_identity": identity,
		// matched_value is the key the cross-repo artifact builder reads, and
		// the EvidenceArtifact id hashes it. Without it two references in one
		// file that reach one repository through different identities share
		// an id and overwrite each other's artifact node.
		"matched_value": identity,
	}, commitSHA)
	rationale := "a Crossplane package spec.package path exactly names one package-building repository"
	if reference.evidenceKind == EvidenceKindCrossplanePackageDependency {
		rationale = "a Crossplane package dependsOn path exactly names one depended-on package repository"
	}
	return append(evidence, EvidenceFact{
		EvidenceKind:     reference.evidenceKind,
		RelationshipType: reference.relType,
		SourceRepoID:     sourceRepoID,
		TargetRepoID:     targets[0],
		Confidence:       DefaultConfidenceRegistry.ConfidenceFor(reference.evidenceKind),
		Rationale:        rationale,
		Details:          details,
	})
}

func crossplanePackageOutcome(targets []string, sourceRepoID string) string {
	switch {
	case len(targets) == 0:
		return CrossplanePackageResolutionOutcomeUnresolved
	case len(targets) > 1:
		return CrossplanePackageResolutionOutcomeAmbiguous
	case targets[0] == sourceRepoID:
		return CrossplanePackageResolutionOutcomeSelf
	default:
		return CrossplanePackageResolutionOutcomeLinked
	}
}

func crossplaneObjectName(document map[string]any) string {
	metadata, _ := nestedMap(document, "metadata")
	name, _ := metadata["name"].(string)
	return strings.TrimSpace(name)
}

// crossplaneDependencyReference returns the package kind and reference of one
// spec.dependsOn entry, or empty strings when the entry names no package.
func crossplaneDependencyReference(dependency map[string]any) (string, string) {
	for _, candidate := range crossplaneDependencyKindKeys {
		if pkg, _ := dependency[candidate.key].(string); strings.TrimSpace(pkg) != "" {
			return candidate.kind, pkg
		}
	}
	pkg, _ := dependency["package"].(string)
	kind, _ := dependency["kind"].(string)
	return strings.TrimSpace(kind), pkg
}

// crossplanePackageRef is a parsed OCI package reference with its tag and
// digest removed. path holds the lowercased repository path segments.
type crossplanePackageRef struct {
	host string
	path []string
}

// parseCrossplanePackageRef parses an OCI reference such as
// ghcr.io/org/name:v1, org/name@sha256:..., or registry:5000/org/name. The
// first segment is a registry host only when it contains "." or ":" or is
// "localhost", the Docker reference rule, so a host-less org/name keeps its
// owner. ok is false when no repository path remains.
func parseCrossplanePackageRef(raw string) (crossplanePackageRef, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if index := strings.Index(value, "://"); index >= 0 {
		value = value[index+3:]
	}
	if index := strings.Index(value, "@"); index >= 0 {
		value = value[:index]
	}
	segments := strings.Split(value, "/")
	var ref crossplanePackageRef
	if len(segments) > 1 && isOCIRegistryHost(segments[0]) {
		ref.host = segments[0]
		segments = segments[1:]
	}
	last := len(segments) - 1
	if index := strings.Index(segments[last], ":"); index >= 0 {
		segments[last] = segments[last][:index]
	}
	for _, segment := range segments {
		if segment == "" {
			return crossplanePackageRef{}, false
		}
	}
	ref.path = segments
	return ref, true
}

func isOCIRegistryHost(segment string) bool {
	return segment == "localhost" || strings.ContainsAny(segment, ".:")
}

// isECRRegistryHost reports an Amazon ECR registry host. ECR repository
// paths are free-form namespaces chosen per account, not a Git owner, so an
// ECR reference resolves by repository name rather than by owner slug.
func isECRRegistryHost(host string) bool {
	return strings.Contains(host, ".dkr.ecr.") &&
		(strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".amazonaws.com.cn"))
}

// resolveCrossplanePackage returns the sorted distinct catalog RepoIDs a
// package reference names, the match mode, and the matched identity:
//   - an owner-qualified path (2+ segments, not ECR) matches only a repository
//     whose owner/name slug equals the path's last two segments, so an
//     upstream crossplane-contrib/provider-aws never reaches an
//     example-org/provider-aws fork;
//   - a single-segment path, or any ECR path, matches only a repository whose
//     whole name equals the last segment.
func resolveCrossplanePackage(ref crossplanePackageRef, matcher *catalogMatcher) ([]string, string, string) {
	if matcher == nil {
		return nil, "", ""
	}
	index := matcher.crossplanePackageIndex()
	last := len(ref.path) - 1
	if len(ref.path) >= 2 && !isECRRegistryHost(ref.host) {
		slug := ref.path[last-1] + "/" + ref.path[last]
		return index.bySlug[slug], crossplanePackageMatchModeOwnerSlug, slug
	}
	name := ref.path[last]
	return index.byName[name], crossplanePackageMatchModeRepositoryName, name
}

// crossplanePackageIdentityIndex maps lowercased owner/name slugs and
// repository names to the sorted distinct RepoIDs that carry them.
type crossplanePackageIdentityIndex struct {
	bySlug map[string][]string
	byName map[string][]string
}

// crossplanePackageIndex builds the identity index once per matcher. A
// repository's slugs come from its single-slash aliases (repo_slug) and the
// last two segments of its normalized RemoteURL; its names come from its
// slash-free aliases and the last segment of each slug.
func (matcher *catalogMatcher) crossplanePackageIndex() *crossplanePackageIdentityIndex {
	matcher.packageIndexOnce.Do(func() {
		bySlug := map[string]map[string]struct{}{}
		byName := map[string]map[string]struct{}{}
		add := func(index map[string]map[string]struct{}, key, repoID string) {
			if key == "" {
				return
			}
			if index[key] == nil {
				index[key] = map[string]struct{}{}
			}
			index[key][repoID] = struct{}{}
		}
		addSlug := func(slug, repoID string) {
			owner, name, ok := strings.Cut(slug, "/")
			if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
				return
			}
			add(bySlug, slug, repoID)
			add(byName, name, repoID)
		}
		for _, entry := range matcher.entries {
			for _, alias := range entry.Aliases {
				alias = strings.ToLower(strings.TrimSpace(alias))
				switch strings.Count(alias, "/") {
				case 0:
					add(byName, alias, entry.RepoID)
				case 1:
					addSlug(alias, entry.RepoID)
				}
			}
			if segments := strings.Split(strings.TrimPrefix(entry.RemoteURL, "https://"), "/"); len(segments) >= 3 {
				last := len(segments) - 1
				addSlug(strings.ToLower(segments[last-1]+"/"+segments[last]), entry.RepoID)
			}
		}
		matcher.packageIndex = &crossplanePackageIdentityIndex{
			bySlug: sortedRepoIDSets(bySlug),
			byName: sortedRepoIDSets(byName),
		}
	})
	return matcher.packageIndex
}

func sortedRepoIDSets(index map[string]map[string]struct{}) map[string][]string {
	result := make(map[string][]string, len(index))
	for key, set := range index {
		ids := make([]string, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		result[key] = ids
	}
	return result
}
