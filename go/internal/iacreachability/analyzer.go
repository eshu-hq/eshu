// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
)

// Reachability identifies whether modeled content references reach an IaC
// artifact.
type Reachability string

const (
	// ReachabilityUsed means the artifact has a modeled reference.
	ReachabilityUsed Reachability = "used"
	// ReachabilityUnused means no modeled reference reaches the artifact.
	ReachabilityUnused Reachability = "unused"
	// ReachabilityAmbiguous means dynamic content prevents a safe cleanup
	// conclusion.
	ReachabilityAmbiguous Reachability = "ambiguous"
)

// Finding classifies the operator-facing cleanup result for an IaC artifact.
type Finding string

const (
	// FindingInUse marks artifacts that must not be cleanup candidates.
	FindingInUse Finding = "in_use"
	// FindingCandidateDead marks unreferenced artifacts as cleanup candidates.
	FindingCandidateDead Finding = "candidate_dead_iac"
	// FindingAmbiguousDynamic marks dynamic references that need renderer or
	// runtime evidence.
	FindingAmbiguousDynamic Finding = "ambiguous_dynamic_reference"
)

// File is the bounded content input consumed by the reachability analyzer.
type File struct {
	RepoID       string
	RelativePath string
	Content      string
}

// RepoMetadata carries optional repository identity metadata used to resolve
// cross-repository references (such as ArgoCD repoURL values) to repository IDs
// in the analyzed corpus.
type RepoMetadata struct {
	Name      string
	RepoSlug  string
	RemoteURL string
}

// Options controls analyzer scope, optional repository identity metadata, and
// whether ambiguous rows are returned.
type Options struct {
	Families         map[string]bool
	IncludeAmbiguous bool
	Repos            map[string]RepoMetadata
}

// Row is one IaC artifact reachability classification.
type Row struct {
	ID           string
	Family       string
	RepoID       string
	ArtifactPath string
	ArtifactName string
	Reachability Reachability
	Finding      Finding
	Confidence   float64
	Evidence     []string
	Limitations  []string
}

type artifact struct {
	family   string
	repoID   string
	path     string
	name     string
	evidence []string
}

type referenceIndex struct {
	used          map[string][]string
	ambiguous     map[string][]string
	knownByFamily map[string]map[string]struct{}
}

type fileTokenCache struct {
	content string
	tokens  []string
	ready   bool
}

func (c *fileTokenCache) get() []string {
	if !c.ready {
		c.tokens = referenceTokens(c.content)
		c.ready = true
	}
	return c.tokens
}

// AnalyzeContext classifies IaC artifacts from the provided repository files,
// stopping promptly with ctx.Err() if ctx is canceled or its deadline expires.
func AnalyzeContext(ctx context.Context, filesByRepo map[string][]File, opts Options) ([]Row, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("analyze IaC reachability: %w", err)
	}
	artifacts, err := discoverArtifacts(ctx, filesByRepo, opts.Families)
	if err != nil {
		return nil, err
	}
	if len(artifacts) == 0 {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("analyze IaC reachability: %w", err)
		}
		return []Row{}, nil
	}
	refs, err := buildReferenceIndex(ctx, filesByRepo, opts.Families, opts.Repos, artifacts)
	if err != nil {
		return nil, err
	}
	return classifyArtifacts(ctx, artifacts, refs, opts.IncludeAmbiguous)
}

func classifyArtifacts(ctx context.Context, artifacts []artifact, refs referenceIndex, includeAmbiguous bool) ([]Row, error) {
	rows := make([]Row, 0, len(artifacts))
	for i, artifact := range artifacts {
		if i&63 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("classify IaC artifacts: %w", err)
			}
		}
		key := artifactLookupKey(artifact)
		if evidence := refs.used[key]; len(evidence) > 0 {
			rows = append(rows, newRow(artifact, ReachabilityUsed, FindingInUse, 0.99, evidence))
			continue
		}
		if evidence := refs.ambiguous[key]; len(evidence) > 0 {
			if includeAmbiguous {
				rows = append(rows, newRow(artifact, ReachabilityAmbiguous, FindingAmbiguousDynamic, 0.40, evidence))
			}
			continue
		}
		rows = append(rows, newRow(artifact, ReachabilityUnused, FindingCandidateDead, 0.75, artifact.evidence))
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("classify IaC artifacts: %w", err)
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].ID < rows[j].ID
	})
	return rows, nil
}

// CleanupRows filters analyzer rows down to rows that operators may need to
// inspect for cleanup.
func CleanupRows(rows []Row, includeAmbiguous bool) []Row {
	findings := make([]Row, 0, len(rows))
	for _, row := range rows {
		switch row.Reachability {
		case ReachabilityUnused:
			findings = append(findings, row)
		case ReachabilityAmbiguous:
			if includeAmbiguous {
				findings = append(findings, row)
			}
		}
	}
	sort.Slice(findings, func(i, j int) bool {
		return findings[i].ID < findings[j].ID
	})
	return findings
}

// FamilyFilter normalizes request family names for analyzer options.
func FamilyFilter(families []string) map[string]bool {
	if len(families) == 0 {
		return nil
	}
	filter := map[string]bool{}
	for _, family := range families {
		family = strings.ToLower(strings.TrimSpace(family))
		if family != "" {
			filter[family] = true
		}
	}
	return filter
}

// RelevantFile reports whether a content path can define or reference the
// supported IaC families.
func RelevantFile(relativePath string) bool {
	lower := strings.ToLower(relativePath)
	return strings.HasSuffix(lower, ".tf") ||
		strings.HasSuffix(lower, ".hcl") ||
		strings.HasSuffix(lower, ".yaml") ||
		strings.HasSuffix(lower, ".yml") ||
		strings.Contains(lower, "jenkinsfile")
}

func discoverArtifacts(ctx context.Context, filesByRepo map[string][]File, families map[string]bool) ([]artifact, error) {
	wantTerraform := familyEnabled(families, "terraform")
	wantHelm := familyEnabled(families, "helm")
	wantAnsible := familyEnabled(families, "ansible")
	wantKustomize := familyEnabled(families, "kustomize")
	wantCompose := familyEnabled(families, "compose")
	if !wantTerraform && !wantHelm && !wantAnsible && !wantKustomize && !wantCompose {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("discover IaC artifacts: %w", err)
		}
		return nil, nil
	}

	seen := map[string]struct{}{}
	var artifacts []artifact
	for repoID, files := range filesByRepo {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("discover IaC artifacts: %w", err)
		}
		for i, file := range files {
			if i&63 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, fmt.Errorf("discover IaC artifacts: %w", err)
				}
			}
			artifacts = discoverPathArtifacts(
				artifacts, seen, repoID, file.RelativePath,
				wantTerraform, wantHelm, wantAnsible, wantKustomize,
			)
			if wantCompose {
				for _, composeArtifact := range composeServiceArtifacts(file) {
					artifacts = appendUniqueArtifact(artifacts, seen, composeArtifact)
				}
			}
		}
	}
	return artifacts, nil
}

func discoverPathArtifacts(
	artifacts []artifact,
	seen map[string]struct{},
	repoID, relativePath string,
	wantTerraform, wantHelm, wantAnsible, wantKustomize bool,
) []artifact {
	if wantTerraform {
		if modulePath, name, ok := terraformModuleArtifact(relativePath); ok {
			artifacts = appendUniqueArtifact(artifacts, seen, artifact{
				family: "terraform", repoID: repoID, path: modulePath, name: name,
				evidence: []string{relativePath + ": module directory exists"},
			})
		}
	}
	if wantHelm {
		if chartPath, name, ok := helmChartArtifact(relativePath); ok {
			artifacts = appendUniqueArtifact(artifacts, seen, artifact{
				family: "helm", repoID: repoID, path: chartPath, name: name,
				evidence: []string{relativePath + ": chart metadata exists"},
			})
		}
	}
	if wantAnsible {
		if rolePath, name, ok := ansibleRoleArtifact(relativePath); ok {
			artifacts = appendUniqueArtifact(artifacts, seen, artifact{
				family: "ansible", repoID: repoID, path: rolePath, name: name,
				evidence: []string{relativePath + ": role task entrypoint exists"},
			})
		}
	}
	if wantKustomize {
		if kustomizePath, name, ok := kustomizeArtifact(relativePath); ok {
			artifacts = appendUniqueArtifact(artifacts, seen, artifact{
				family: "kustomize", repoID: repoID, path: kustomizePath, name: name,
				evidence: []string{relativePath + ": kustomization entrypoint exists"},
			})
		}
	}
	return artifacts
}

func appendUniqueArtifact(artifacts []artifact, seen map[string]struct{}, artifact artifact) []artifact {
	key := artifact.family + ":" + artifact.repoID + ":" + artifact.path
	if _, ok := seen[key]; ok {
		return artifacts
	}
	seen[key] = struct{}{}
	return append(artifacts, artifact)
}

func buildReferenceIndex(
	ctx context.Context,
	filesByRepo map[string][]File,
	families map[string]bool,
	repos map[string]RepoMetadata,
	artifacts []artifact,
) (referenceIndex, error) {
	knownByFamily := make(map[string]map[string]struct{}, 5)
	for _, a := range artifacts {
		names := knownByFamily[a.family]
		if names == nil {
			names = map[string]struct{}{}
			knownByFamily[a.family] = names
		}
		names[strings.ToLower(strings.TrimSpace(a.name))] = struct{}{}
	}
	wantTerraform := len(knownByFamily["terraform"]) > 0 && familyEnabled(families, "terraform")
	wantHelm := len(knownByFamily["helm"]) > 0 && familyEnabled(families, "helm")
	wantAnsible := len(knownByFamily["ansible"]) > 0 && familyEnabled(families, "ansible")
	wantKustomize := len(knownByFamily["kustomize"]) > 0 && familyEnabled(families, "kustomize")
	wantCompose := len(knownByFamily["compose"]) > 0 && familyEnabled(families, "compose")

	index := referenceIndex{
		used:          map[string][]string{},
		ambiguous:     map[string][]string{},
		knownByFamily: knownByFamily,
	}
	var reachedPlaybooks map[string][]string
	if wantAnsible {
		var err error
		reachedPlaybooks, err = collectReachedAnsiblePlaybooks(ctx, filesByRepo)
		if err != nil {
			return referenceIndex{}, err
		}
	}
	wantAnsibleRefs := wantAnsible && len(reachedPlaybooks) > 0
	if !wantTerraform && !wantHelm && !wantAnsibleRefs && !wantKustomize && !wantCompose {
		if err := ctx.Err(); err != nil {
			return referenceIndex{}, fmt.Errorf("index IaC references: %w", err)
		}
		return index, nil
	}

	var kustomize *kustomizeCollector
	if wantKustomize {
		kustomize = newKustomizeCollector()
	}

	for repoID, files := range filesByRepo {
		if err := ctx.Err(); err != nil {
			return referenceIndex{}, fmt.Errorf("index IaC references: %w", err)
		}
		for i, file := range files {
			if i&63 == 0 {
				if err := ctx.Err(); err != nil {
					return referenceIndex{}, fmt.Errorf("index IaC references: %w", err)
				}
			}
			if wantKustomize {
				recordDiscoveredDirs(kustomize, repoID, file.RelativePath)
			}
			if file.Content == "" {
				continue
			}
			tokens := fileTokenCache{content: file.Content}
			if wantTerraform {
				recordTerraformReferences(index, file, &tokens)
			}
			if wantHelm {
				recordHelmReferences(index, file, &tokens)
			}
			if wantAnsibleRefs {
				recordAnsibleReferences(index, file, reachedPlaybooks, &tokens)
			}
			if wantKustomize {
				collectKustomizeFile(kustomize, file, knownByFamily["kustomize"], &tokens)
			}
			if wantCompose {
				recordComposeReferences(index, file, &tokens)
			}
		}
	}
	if wantKustomize {
		if err := resolveKustomizeReachability(ctx, artifacts, kustomize, repos, index); err != nil {
			return referenceIndex{}, err
		}
	}
	return index, nil
}

func newRow(artifact artifact, reachability Reachability, finding Finding, confidence float64, evidence []string) Row {
	limitations := []string(nil)
	if reachability == ReachabilityAmbiguous {
		limitations = []string{"dynamic reference requires renderer or runtime evidence before cleanup"}
	}
	return Row{
		ID:           artifact.family + ":" + artifact.repoID + ":" + artifact.path,
		Family:       artifact.family,
		RepoID:       artifact.repoID,
		ArtifactPath: artifact.path,
		ArtifactName: artifact.name,
		Reachability: reachability,
		Finding:      finding,
		Confidence:   confidence,
		Evidence:     append([]string(nil), evidence...),
		Limitations:  limitations,
	}
}

func familyEnabled(filter map[string]bool, family string) bool {
	return len(filter) == 0 || filter[family]
}

func artifactLookupKey(a artifact) string {
	if a.family == "kustomize" {
		return kustomizeArtifactKey(a.repoID, a.path)
	}
	return artifactKey(a.family, a.name)
}

func artifactKey(family, name string) string {
	return family + ":" + strings.ToLower(strings.TrimSpace(name))
}

func (r referenceIndex) addReference(dst map[string][]string, family, name string, evidence ...string) {
	norm, ok := normalizeReferenceName(name)
	if !ok {
		return
	}
	if r.knownByFamily != nil {
		if _, ok := r.knownByFamily[family][norm]; !ok {
			return
		}
	}
	key := family + ":" + norm
	dst[key] = append(dst[key], evidence...)
}

func normalizeReferenceName(raw string) (string, bool) {
	name := strings.Trim(strings.TrimSpace(raw), `"'`)
	if name == "" {
		return "", false
	}
	return strings.ToLower(strings.TrimSpace(path.Base(name))), true
}
