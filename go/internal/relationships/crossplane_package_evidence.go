// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"sort"
	"strings"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
)

const (
	CrossplanePackageResolutionOutcomeLinked     = relcontract.CrossplanePackageResolutionOutcomeLinked
	CrossplanePackageResolutionOutcomeUnresolved = relcontract.CrossplanePackageResolutionOutcomeUnresolved
	CrossplanePackageResolutionOutcomeAmbiguous  = relcontract.CrossplanePackageResolutionOutcomeAmbiguous
	CrossplanePackageResolutionOutcomeSelf       = relcontract.CrossplanePackageResolutionOutcomeSelf
)

const (
	crossplanePackageMatchModeOwnerSlug      = "owner_slug"
	crossplanePackageMatchModeRepositoryName = "repository_name"
)

type CrossplanePackageResolutionStats = relcontract.CrossplanePackageResolutionStats

// discoverCrossplanePackageEvidence links Crossplane package references from
// parsed_file_data.crossplane_packages to the repositories that build those
// packages. A content-only fact with no structured bucket emits nothing.
func discoverCrossplanePackageEvidence(
	sourceRepoID, filePath, commitSHA string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, row := range payloadAnyMapSlice(parsedFileData["crossplane_packages"]) {
		refKind := strings.TrimSpace(stringValue(row["ref_kind"]))
		pkg := strings.TrimSpace(firstNonEmptyString(stringValue(row["package"]), stringValue(row["name"])))
		kind := strings.TrimSpace(firstNonEmptyString(stringValue(row["package_kind"]), stringValue(row["kind"])))
		objectName := strings.TrimSpace(stringValue(row["object_name"]))
		switch refKind {
		case "crossplane_package_install":
			evidence = appendCrossplanePackageEvidence(evidence, crossplanePackageReference{
				kind: kind, raw: pkg, objectName: objectName,
				evidenceKind: EvidenceKindCrossplanePackageInstall, relType: RelDeploysFrom,
			}, sourceRepoID, filePath, commitSHA, matcher, seen, stats)
		case "crossplane_package_dependency":
			evidence = appendCrossplanePackageEvidence(evidence, crossplanePackageReference{
				kind: kind, raw: pkg, objectName: objectName,
				evidenceKind: EvidenceKindCrossplanePackageDependency, relType: RelDependsOn,
			}, sourceRepoID, filePath, commitSHA, matcher, seen, stats)
		}
	}
	return evidence
}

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
		stats.CrossplanePackageResolution.Record(outcome)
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
		"matched_value":               identity,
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

type crossplanePackageRef struct {
	host string
	path []string
}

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
	if last < 0 {
		return crossplanePackageRef{}, false
	}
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

func isECRRegistryHost(host string) bool {
	return strings.Contains(host, ".dkr.ecr.") &&
		(strings.HasSuffix(host, ".amazonaws.com") || strings.HasSuffix(host, ".amazonaws.com.cn"))
}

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

type crossplanePackageIdentityIndex struct {
	bySlug map[string][]string
	byName map[string][]string
}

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
