// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"fmt"
	"strings"
)

type pendingAnsiblePlaybook struct {
	playbook     string
	relativePath string
	dynamic      bool
	roleNorms    []string
}

// IsComposePath reports whether relativePath names a Docker Compose definition
// file whose services must be discovered before scanning references.
func IsComposePath(relativePath string) bool {
	return isComposeFile(relativePath)
}

// StreamAnalyzer incrementally discovers IaC artifacts and scans file bodies
// one batch at a time without retaining file content strings across batches.
type StreamAnalyzer struct {
	opts             Options
	wantTerraform    bool
	wantHelm         bool
	wantAnsible      bool
	wantKustomize    bool
	wantCompose      bool
	seenArtifacts    map[string]struct{}
	artifacts        []artifact
	index            referenceIndex
	ansibleRoleNames map[string]string
	reachedPlaybooks map[string][]string
	ansiblePlaybooks []pendingAnsiblePlaybook
	kustomize        *kustomizeCollector
}

// NewStreamAnalyzer creates a streaming IaC reachability analyzer scoped to opts.
func NewStreamAnalyzer(opts Options) *StreamAnalyzer {
	wantKustomize := familyEnabled(opts.Families, "kustomize")
	var kustomize *kustomizeCollector
	if wantKustomize {
		kustomize = newKustomizeCollector()
	}
	return &StreamAnalyzer{
		opts:          opts,
		wantTerraform: familyEnabled(opts.Families, "terraform"),
		wantHelm:      familyEnabled(opts.Families, "helm"),
		wantAnsible:   familyEnabled(opts.Families, "ansible"),
		wantKustomize: wantKustomize,
		wantCompose:   familyEnabled(opts.Families, "compose"),
		seenArtifacts: map[string]struct{}{},
		index: referenceIndex{
			used:          map[string][]string{},
			ambiguous:     map[string][]string{},
			knownByFamily: make(map[string]map[string]struct{}, 5),
		},
		reachedPlaybooks: map[string][]string{},
		kustomize:        kustomize,
	}
}

// DiscoverPath discovers path-only IaC artifacts (Terraform, Helm, Ansible,
// Kustomize) from relativePath before file bodies are fetched.
func (s *StreamAnalyzer) DiscoverPath(repoID, relativePath string) {
	if s.wantKustomize {
		recordDiscoveredDirs(s.kustomize, repoID, relativePath)
	}
	before := len(s.artifacts)
	s.artifacts = discoverPathArtifacts(
		s.artifacts, s.seenArtifacts, repoID, relativePath,
		s.wantTerraform, s.wantHelm, s.wantAnsible, s.wantKustomize,
	)
	for i := before; i < len(s.artifacts); i++ {
		s.recordKnownArtifact(s.artifacts[i])
	}
}

// DiscoverComposeFile discovers Docker Compose service artifacts from a compose
// file before references are scanned.
func (s *StreamAnalyzer) DiscoverComposeFile(file File) {
	if !s.wantCompose {
		return
	}
	before := len(s.artifacts)
	for _, composeArtifact := range composeServiceArtifacts(file) {
		s.artifacts = appendUniqueArtifact(s.artifacts, s.seenArtifacts, composeArtifact)
	}
	for i := before; i < len(s.artifacts); i++ {
		s.recordKnownArtifact(s.artifacts[i])
	}
}

func (s *StreamAnalyzer) recordKnownArtifact(a artifact) {
	norm := strings.ToLower(strings.TrimSpace(a.name))
	names := s.index.knownByFamily[a.family]
	if names == nil {
		names = map[string]struct{}{}
		s.index.knownByFamily[a.family] = names
	}
	names[norm] = struct{}{}
	if a.family == "ansible" {
		if s.ansibleRoleNames == nil {
			s.ansibleRoleNames = map[string]string{}
		}
		// Keep the path-derived canonical string so pre-extracted playbook
		// refs never pin a substring of a large streamed file.Content.
		if _, exists := s.ansibleRoleNames[norm]; !exists {
			s.ansibleRoleNames[norm] = strings.Clone(norm)
		}
	}
}

// AddFile scans one repository file across all enabled IaC reference families
// without retaining file.Content after returning.
func (s *StreamAnalyzer) AddFile(ctx context.Context, file File) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("index IaC references: %w", err)
	}
	if file.Content == "" {
		return nil
	}

	wantTerraform := s.wantTerraform && len(s.index.knownByFamily["terraform"]) > 0
	wantHelm := s.wantHelm && len(s.index.knownByFamily["helm"]) > 0
	wantAnsible := s.wantAnsible && len(s.index.knownByFamily["ansible"]) > 0
	wantKustomize := s.wantKustomize && len(s.index.knownByFamily["kustomize"]) > 0
	wantCompose := s.wantCompose && len(s.index.knownByFamily["compose"]) > 0
	if !wantTerraform && !wantHelm && !wantAnsible && !wantKustomize && !wantCompose {
		return nil
	}

	tokens := fileTokenCache{content: file.Content}
	if wantTerraform {
		recordTerraformReferences(s.index, file, &tokens)
	}
	if wantHelm {
		recordHelmReferences(s.index, file, &tokens)
	}
	if wantAnsible {
		s.recordAnsibleStream(file, &tokens)
	}
	if wantKustomize {
		collectKustomizeFile(s.kustomize, file, s.index.knownByFamily["kustomize"], &tokens)
	}
	if wantCompose {
		recordComposeReferences(s.index, file, &tokens)
	}
	return nil
}

func (s *StreamAnalyzer) recordAnsibleStream(file File, tokens *fileTokenCache) {
	if strings.Contains(file.Content, "ansible-playbook") {
		for _, match := range ansiblePlaybookPattern.FindAllStringSubmatch(file.Content, -1) {
			playbook := strings.Clone(normalizeAnsiblePlaybookPath(match[1]))
			s.reachedPlaybooks[playbook] = append(s.reachedPlaybooks[playbook], file.RelativePath+": ansible-playbook "+match[1])
		}
	}

	if len(s.ansibleRoleNames) == 0 {
		return
	}
	if strings.Contains(file.Content, "{{") {
		roleNorms := s.matchingDynamicAnsibleRoles(file.Content, tokens)
		if len(roleNorms) > 0 {
			s.ansiblePlaybooks = append(s.ansiblePlaybooks, pendingAnsiblePlaybook{
				playbook:     normalizeAnsiblePlaybookPath(file.RelativePath),
				relativePath: file.RelativePath,
				dynamic:      true,
				roleNorms:    roleNorms,
			})
		}
		return
	}
	if !strings.Contains(file.Content, "- ") {
		return
	}
	var roleNorms []string
	for rest := file.Content; ; {
		line, after, hasNewline := strings.Cut(rest, "\n")
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") {
			if norm, ok := normalizeReferenceName(strings.TrimPrefix(line, "- ")); ok {
				if canonical, known := s.ansibleRoleNames[norm]; known {
					roleNorms = append(roleNorms, canonical)
				}
			}
		}
		if !hasNewline {
			break
		}
		rest = after
	}
	if len(roleNorms) > 0 {
		s.ansiblePlaybooks = append(s.ansiblePlaybooks, pendingAnsiblePlaybook{
			playbook:     normalizeAnsiblePlaybookPath(file.RelativePath),
			relativePath: file.RelativePath,
			roleNorms:    roleNorms,
		})
	}
}

func (s *StreamAnalyzer) matchingDynamicAnsibleRoles(content string, tokens *fileTokenCache) []string {
	var roleNorms []string
	if tokens.ready {
		for _, token := range tokens.tokens {
			if norm, ok := normalizeReferenceName(token); ok {
				if canonical, known := s.ansibleRoleNames[norm]; known {
					roleNorms = append(roleNorms, canonical)
				}
			}
		}
		return roleNorms
	}

	var seenExact map[string]struct{}
	i := 0
	n := len(content)
	for i < n {
		if !isReferenceTokenByte(content[i]) {
			i++
			continue
		}
		start := i
		i++
		for i < n && isReferenceTokenByte(content[i]) {
			i++
		}
		token := content[start:i]
		norm, ok := normalizeReferenceName(token)
		if !ok {
			continue
		}
		canonical, known := s.ansibleRoleNames[norm]
		if !known {
			continue
		}
		if seenExact == nil {
			seenExact = map[string]struct{}{}
		}
		if _, dup := seenExact[token]; dup {
			continue
		}
		seenExact[token] = struct{}{}
		roleNorms = append(roleNorms, canonical)
	}
	return roleNorms
}

// Finalize joins reached Ansible playbooks with their pre-extracted role
// references, classifies every discovered artifact, and returns rows sorted by ID.
func (s *StreamAnalyzer) Finalize(ctx context.Context) ([]Row, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("analyze IaC reachability: %w", err)
	}
	if len(s.artifacts) == 0 {
		return []Row{}, nil
	}
	if err := s.joinReachedAnsiblePlaybooks(ctx); err != nil {
		return nil, err
	}
	if s.wantKustomize && len(s.index.knownByFamily["kustomize"]) > 0 {
		if err := resolveKustomizeReachability(ctx, s.artifacts, s.kustomize, s.opts.Repos, s.index); err != nil {
			return nil, err
		}
	}
	return classifyArtifacts(ctx, s.artifacts, s.index, s.opts.IncludeAmbiguous)
}

func (s *StreamAnalyzer) joinReachedAnsiblePlaybooks(ctx context.Context) error {
	for i, pb := range s.ansiblePlaybooks {
		if i&63 == 0 {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("index IaC references: %w", err)
			}
		}
		controllerEvidence := s.reachedPlaybooks[pb.playbook]
		if len(controllerEvidence) == 0 {
			continue
		}
		suffix := ": role reference"
		dst := s.index.used
		if pb.dynamic {
			suffix = ": dynamic role reference"
			dst = s.index.ambiguous
		}
		evidence := make([]string, 0, len(controllerEvidence)+1)
		evidence = append(evidence, controllerEvidence...)
		evidence = append(evidence, pb.relativePath+suffix)
		for _, norm := range pb.roleNorms {
			key := "ansible:" + norm
			dst[key] = append(dst[key], evidence...)
		}
	}
	s.ansiblePlaybooks = nil
	return nil
}
