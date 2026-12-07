// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"io"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/yaml/ansible"

	"gopkg.in/yaml.v3"
)

func discoverAnsibleEvidence(
	sourceRepoID, filePath, content string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(content), "\xef\xbb\xbf"))
	if strings.HasPrefix(trimmed, "$ANSIBLE_VAULT;") {
		return nil
	}
	kind := classifyAnsibleEvidenceSource(filePath, content)
	if kind == ansibleSourceNone {
		return nil
	}
	var evidence []EvidenceFact
	for _, document := range parseAnsibleDocuments(content) {
		if isNonAnsibleYAMLDocument(document) {
			continue
		}
		evidence = append(evidence, discoverAnsibleDocumentEvidence(
			sourceRepoID, filePath, kind, document, matcher, seen,
		)...)
	}
	return evidence
}

type ansibleSourceClass uint8

const (
	ansibleSourceNone ansibleSourceClass = iota
	ansibleSourcePlaybook
	ansibleSourceRole
	ansibleSourceVarsOrInventory
)

func discoverAnsibleDocumentEvidence(
	sourceRepoID, filePath string,
	sourceClass ansibleSourceClass,
	document any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, candidate := range ansibleRoleCandidatesForClass(document, sourceClass) {
		refKind, refName, normalized := normalizeAnsibleReference(candidate)
		evidence = append(evidence, matchCatalog(
			sourceRepoID,
			candidate.value,
			filePath,
			EvidenceKindAnsibleRoleReference,
			RelDependsOn,
			DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindAnsibleRoleReference),
			"Ansible playbook role reference points at the target repository",
			"ansible",
			matcher,
			seen,
			withFirstPartyRefDetails(
				map[string]any{
					"role_name":      candidate.roleName,
					"source_ref":     candidate.value,
					"reference_key":  candidate.key,
					"reference_name": refName,
				},
				refKind,
				refName,
				candidate.value,
				"",
				"",
				normalized,
			),
		)...)
	}
	return evidence
}

type ansibleRoleCandidate struct {
	key      string
	roleName string
	value    string
}

func ansibleRoleCandidatesForClass(document any, sourceClass ansibleSourceClass) []ansibleRoleCandidate {
	var candidates []ansibleRoleCandidate
	switch typed := document.(type) {
	case map[string]any:
		candidates = append(candidates, ansibleRoleCandidatesFromMap(typed, sourceClass)...)
	case []any:
		for _, item := range typed {
			play, ok := item.(map[string]any)
			if !ok {
				continue
			}
			candidates = append(candidates, ansibleRoleCandidatesFromMap(play, sourceClass)...)
		}
	}
	return uniqueAnsibleCandidates(candidates)
}

func ansibleRoleCandidatesFromMap(document map[string]any, sourceClass ansibleSourceClass) []ansibleRoleCandidate {
	var candidates []ansibleRoleCandidate
	if sourceClass == ansibleSourcePlaybook {
		candidates = append(candidates, extractRoleListCandidates(document["roles"], "roles")...)
		if candidate := strings.TrimSpace(stringValue(document["import_playbook"])); candidate != "" {
			candidates = append(candidates, ansibleRoleCandidate{
				key:   "import_playbook",
				value: candidate,
			})
		}
		for _, item := range sliceValue(document["import_playbook"]) {
			if candidate := strings.TrimSpace(stringValue(item)); candidate != "" {
				candidates = append(candidates, ansibleRoleCandidate{
					key:   "import_playbook",
					value: candidate,
				})
			}
		}
		for _, listKey := range []string{"tasks", "pre_tasks", "post_tasks", "handlers"} {
			for _, taskRaw := range sliceValue(document[listKey]) {
				if task, ok := taskRaw.(map[string]any); ok {
					candidates = append(candidates, extractTaskRoleCandidates(task)...)
				}
			}
		}
		return candidates
	}

	if sourceClass == ansibleSourceRole {
		candidates = append(candidates, extractRoleListCandidates(document["dependencies"], "dependencies")...)
		candidates = append(candidates, extractTaskRoleCandidates(document)...)
		return candidates
	}

	// For group_vars/, host_vars/, and inventories/, never treat arbitrary
	// import_playbook variables as playbook imports; only inspect explicit
	// git-sourced role declarations so variable files cannot create false edges.
	if sourceClass == ansibleSourceVarsOrInventory {
		for _, cand := range extractRoleListCandidates(document["ansible_roles"], "ansible_roles") {
			if isExplicitGitRoleRef(cand.value) {
				candidates = append(candidates, cand)
			}
		}
		if allMap, ok := document["all"].(map[string]any); ok {
			if varsMap, ok := allMap["vars"].(map[string]any); ok {
				for _, cand := range extractRoleListCandidates(varsMap["ansible_roles"], "ansible_roles") {
					if isExplicitGitRoleRef(cand.value) {
						candidates = append(candidates, cand)
					}
				}
			}
		}
	}

	return candidates
}

func extractRoleListCandidates(raw any, key string) []ansibleRoleCandidate {
	var candidates []ansibleRoleCandidate
	for _, item := range sliceValue(raw) {
		switch typed := item.(type) {
		case string:
			roleName := strings.TrimSpace(typed)
			if roleName == "" {
				continue
			}
			candidates = append(candidates, ansibleRoleCandidate{
				key:      key,
				roleName: roleName,
				value:    roleName,
			})
		case map[string]any:
			roleName := strings.TrimSpace(stringValue(typed["role"]))
			if roleName == "" {
				roleName = strings.TrimSpace(stringValue(typed["name"]))
			}
			if roleName == "" {
				continue
			}
			candidateValue := strings.TrimSpace(stringValue(typed["src"]))
			if candidateValue == "" {
				candidateValue = roleName
			}
			candidates = append(candidates, ansibleRoleCandidate{
				key:      key,
				roleName: roleName,
				value:    candidateValue,
			})
		}
	}
	return candidates
}

func extractTaskRoleCandidates(task map[string]any) []ansibleRoleCandidate {
	var candidates []ansibleRoleCandidate
	for _, modKey := range []string{
		"include_role", "ansible.builtin.include_role",
		"import_role", "ansible.builtin.import_role",
	} {
		raw, ok := task[modKey]
		if !ok {
			continue
		}
		switch typed := raw.(type) {
		case map[string]any:
			roleName := strings.TrimSpace(stringValue(typed["name"]))
			if roleName == "" {
				roleName = strings.TrimSpace(stringValue(typed["role"]))
			}
			if roleName != "" {
				candidates = append(candidates, ansibleRoleCandidate{
					key:      modKey,
					roleName: roleName,
					value:    roleName,
				})
			}
		case string:
			roleName := strings.TrimSpace(typed)
			if roleName != "" {
				candidates = append(candidates, ansibleRoleCandidate{
					key:      modKey,
					roleName: roleName,
					value:    roleName,
				})
			}
		}
	}
	return candidates
}

func isExplicitGitRoleRef(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(lower, "git+") || strings.Contains(lower, "github.com/") || strings.Contains(lower, "gitlab.com/") || strings.HasPrefix(lower, "git@")
}

func uniqueAnsibleCandidates(candidates []ansibleRoleCandidate) []ansibleRoleCandidate {
	seen := make(map[string]struct{}, len(candidates))
	result := make([]ansibleRoleCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		key := candidate.key + "|" + candidate.roleName + "|" + candidate.value
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		result = append(result, candidate)
	}
	return result
}

func classifyAnsibleEvidenceSource(filePath, content string) ansibleSourceClass {
	lower := strings.ToLower(filepath.ToSlash(filePath))
	if lower == "" {
		return ansibleSourceNone
	}

	switch {
	case strings.Contains(lower, "/inventories/"),
		strings.Contains(lower, "/inventory/"),
		strings.HasPrefix(lower, "inventories/"),
		strings.HasPrefix(lower, "inventory/"),
		strings.Contains(lower, "/group_vars/"),
		strings.Contains(lower, "/host_vars/"),
		strings.HasPrefix(lower, "group_vars/"),
		strings.HasPrefix(lower, "host_vars/"):
		return ansibleSourceVarsOrInventory
	case strings.Contains(lower, "/roles/"), strings.HasPrefix(lower, "roles/"):
		return ansibleSourceRole
	case strings.Contains(lower, "/playbooks/"), strings.HasPrefix(lower, "playbooks/"):
		return ansibleSourcePlaybook
	}

	lowerBase := strings.ToLower(filepath.Base(lower))
	if lowerBase == "site.yml" || lowerBase == "site.yaml" {
		return ansibleSourcePlaybook
	}
	if ansiblePlaybookLikeContent(content) {
		return ansibleSourcePlaybook
	}
	return ansibleSourceNone
}

func isAnsibleArtifact(artifactType, filePath string) bool {
	lower := strings.ToLower(filepath.ToSlash(filePath))
	if !strings.HasSuffix(lower, ".yml") && !strings.HasSuffix(lower, ".yaml") {
		return false
	}
	if ansible.IsExcludedYAMLPath(lower) {
		return false
	}
	if artifactType == "ansible" || strings.HasPrefix(artifactType, "ansible_") {
		return true
	}
	for _, part := range []string{"playbooks/", "/playbooks/", "roles/", "/roles/", "group_vars/", "/group_vars/", "host_vars/", "/host_vars/", "inventories/", "/inventories/", "inventory/", "/inventory/"} {
		if strings.Contains(lower, part) {
			return true
		}
	}
	return false
}

func isNonAnsibleYAMLDocument(document any) bool {
	doc, ok := document.(map[string]any)
	if !ok {
		return false
	}
	if _, hasCFN := doc["AWSTemplateFormatVersion"]; hasCFN {
		return true
	}
	if _, hasResources := doc["Resources"]; hasResources {
		if _, hasTransform := doc["Transform"]; hasTransform {
			return true
		}
		if _, hasOutputs := doc["Outputs"]; hasOutputs {
			return true
		}
		if _, hasParams := doc["Parameters"]; hasParams {
			return true
		}
	}
	if apiVersion, hasAPI := doc["apiVersion"]; hasAPI {
		if apiStr, ok := apiVersion.(string); ok && strings.HasPrefix(strings.TrimSpace(apiStr), "kustomize.config.k8s.io/") {
			return true
		}
		if _, hasKind := doc["kind"]; hasKind {
			return true
		}
	}
	if kind, _ := doc["kind"].(string); strings.EqualFold(strings.TrimSpace(kind), "Kustomization") {
		return true
	}
	if services, hasServices := doc["services"].(map[string]any); hasServices {
		if _, hasVersion := doc["version"]; hasVersion {
			return true
		}
		for _, svcRaw := range services {
			svc, ok := svcRaw.(map[string]any)
			if !ok {
				continue
			}
			for _, k := range []string{"image", "build", "ports", "volumes", "environment", "depends_on", "command", "entrypoint", "container_name", "restart", "networks", "deploy", "env_file", "expose", "profiles"} {
				if _, ok := svc[k]; ok {
					return true
				}
			}
		}
	}
	return false
}

func parseAnsibleDocuments(content string) []any {
	decoder := yaml.NewDecoder(strings.NewReader(content))
	documents := make([]any, 0)
	for {
		var document any
		err := decoder.Decode(&document)
		if err == io.EOF {
			return documents
		}
		if err != nil {
			return documents
		}
		if document == nil {
			continue
		}
		documents = append(documents, document)
	}
}

func ansiblePlaybookLikeContent(content string) bool {
	lowered := strings.ToLower(content)
	return strings.Contains(lowered, "hosts:") ||
		strings.Contains(lowered, "roles:") ||
		strings.Contains(lowered, "tasks:") ||
		strings.Contains(lowered, "import_playbook:")
}
