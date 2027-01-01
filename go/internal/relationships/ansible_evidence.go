// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu-sdk/parsercontract/pathrule"
)

type ansibleSourceClass uint8

const (
	ansibleSourceNone ansibleSourceClass = iota
	ansibleSourcePlaybook
	ansibleSourceRole
	ansibleSourceVarsOrInventory
)

type ansibleRoleCandidate struct {
	key      string
	roleName string
	value    string
}

// discoverStructuredAnsibleEvidence extracts Ansible role and playbook
// relationship evidence exclusively from parser-emitted parsed_file_data
// buckets (ansible_role_references, ansible_roles, ansible_playbook_imports,
// and ansible_metadata). Core never re-parses raw Ansible YAML documents.
func discoverStructuredAnsibleEvidence(
	sourceRepoID, filePath, content string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	if len(parsedFileData) == 0 {
		return nil
	}
	if isAnsibleVaultPayload(content, parsedFileData) {
		return nil
	}
	lower := strings.ToLower(filepath.ToSlash(filePath))
	if lower == "" || pathrule.IsExcludedYAMLPath(lower) {
		return nil
	}

	sourceClass := classifyAnsiblePath(filePath)
	candidates := extractStructuredAnsibleCandidates(parsedFileData, sourceClass)
	if len(candidates) == 0 {
		return nil
	}

	var evidence []EvidenceFact
	for _, candidate := range candidates {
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

func isAnsibleVaultPayload(content string, parsedFileData map[string]any) bool {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(content), "\xef\xbb\xbf"))
	if strings.HasPrefix(trimmed, "$ANSIBLE_VAULT;") {
		return true
	}
	if vault, _ := parsedFileData["ansible_vault"].(bool); vault {
		return true
	}
	if meta, ok := parsedFileData["ansible_metadata"].(map[string]any); ok {
		if vault, _ := meta["is_vault"].(bool); vault {
			return true
		}
	}
	return false
}

func classifyAnsiblePath(filePath string) ansibleSourceClass {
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
	if lowerBase == "site.yml" || lowerBase == "site.yaml" || lowerBase == "playbook.yml" || lowerBase == "playbook.yaml" {
		return ansibleSourcePlaybook
	}
	return ansibleSourceNone
}

func extractStructuredAnsibleCandidates(
	parsedFileData map[string]any,
	pathClass ansibleSourceClass,
) []ansibleRoleCandidate {
	sourceClass := pathClass
	if meta, ok := parsedFileData["ansible_metadata"].(map[string]any); ok && sourceClass == ansibleSourceNone {
		sourceClass = parseAnsibleSourceClass(stringValue(meta["source_class"]))
	}

	var raw []ansibleRoleCandidate
	raw = append(raw, extractStructuredAnsibleReferenceRows(parsedFileData["ansible_role_references"], sourceClass)...)
	raw = append(raw, extractStructuredAnsibleRoleRows(parsedFileData["ansible_roles"], defaultStructuredRoleKey(sourceClass))...)
	raw = append(raw, extractStructuredAnsiblePlaybookImports(parsedFileData["ansible_playbook_imports"])...)

	if meta, ok := parsedFileData["ansible_metadata"].(map[string]any); ok {
		raw = append(raw, extractStructuredAnsibleReferenceRows(meta["role_references"], sourceClass)...)
		raw = append(raw, extractStructuredAnsibleRoleRows(meta["roles"], "roles")...)
		raw = append(raw, extractStructuredAnsibleRoleRows(meta["dependencies"], "dependencies")...)
		raw = append(raw, extractStructuredAnsibleRoleRows(meta["ansible_roles"], "ansible_roles")...)
		raw = append(raw, extractStructuredAnsibleReferenceRows(meta["task_roles"], sourceClass)...)
		raw = append(raw, extractStructuredAnsiblePlaybookImports(meta["import_playbooks"])...)
	}

	filtered := make([]ansibleRoleCandidate, 0, len(raw))
	for _, cand := range raw {
		if cand.value == "" {
			continue
		}
		// For group_vars/, host_vars/, and inventories/, never treat
		// import_playbook variables as playbook imports; only accept explicit
		// git-sourced role declarations so variable files cannot create false edges.
		if sourceClass == ansibleSourceVarsOrInventory {
			if cand.key == "import_playbook" {
				continue
			}
			if !isExplicitGitRoleRef(cand.value) {
				continue
			}
		}
		filtered = append(filtered, cand)
	}
	return uniqueAnsibleCandidates(filtered)
}

func parseAnsibleSourceClass(raw string) ansibleSourceClass {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "playbook":
		return ansibleSourcePlaybook
	case "role":
		return ansibleSourceRole
	case "vars", "inventory", "vars_or_inventory":
		return ansibleSourceVarsOrInventory
	default:
		return ansibleSourceNone
	}
}

func defaultStructuredRoleKey(sourceClass ansibleSourceClass) string {
	switch sourceClass {
	case ansibleSourceVarsOrInventory:
		return "ansible_roles"
	case ansibleSourceRole:
		return "dependencies"
	default:
		return "roles"
	}
}

func extractStructuredAnsibleReferenceRows(raw any, defaultClass ansibleSourceClass) []ansibleRoleCandidate {
	var candidates []ansibleRoleCandidate
	for _, row := range ansibleAnyMapSlice(raw) {
		key := strings.TrimSpace(firstNonEmptyString(
			stringValue(row["reference_key"]),
			stringValue(row["key"]),
		))
		if key == "" {
			key = defaultStructuredRoleKey(defaultClass)
		}
		roleName := strings.TrimSpace(firstNonEmptyString(
			stringValue(row["role_name"]),
			stringValue(row["role"]),
			stringValue(row["name"]),
		))
		value := strings.TrimSpace(firstNonEmptyString(
			stringValue(row["source_ref"]),
			stringValue(row["src"]),
			stringValue(row["value"]),
			stringValue(row["path"]),
		))
		if value == "" {
			value = roleName
		}
		if value == "" {
			continue
		}
		if key == "import_playbook" {
			roleName = ""
		}
		candidates = append(candidates, ansibleRoleCandidate{
			key:      key,
			roleName: roleName,
			value:    value,
		})
	}
	return candidates
}

func extractStructuredAnsibleRoleRows(raw any, key string) []ansibleRoleCandidate {
	var candidates []ansibleRoleCandidate
	switch typed := raw.(type) {
	case []string:
		for _, item := range typed {
			roleName := strings.TrimSpace(item)
			if roleName == "" {
				continue
			}
			candidates = append(candidates, ansibleRoleCandidate{
				key:      key,
				roleName: roleName,
				value:    roleName,
			})
		}
	case []map[string]any:
		for _, row := range typed {
			if cand, ok := structuredRoleRowCandidate(row, key); ok {
				candidates = append(candidates, cand)
			}
		}
	case []any:
		for _, item := range typed {
			switch elem := item.(type) {
			case string:
				roleName := strings.TrimSpace(elem)
				if roleName == "" {
					continue
				}
				candidates = append(candidates, ansibleRoleCandidate{
					key:      key,
					roleName: roleName,
					value:    roleName,
				})
			case map[string]any:
				if cand, ok := structuredRoleRowCandidate(elem, key); ok {
					candidates = append(candidates, cand)
				}
			}
		}
	}
	return candidates
}

func structuredRoleRowCandidate(row map[string]any, defaultKey string) (ansibleRoleCandidate, bool) {
	key := strings.TrimSpace(firstNonEmptyString(
		stringValue(row["reference_key"]),
		stringValue(row["key"]),
		defaultKey,
	))
	roleName := strings.TrimSpace(firstNonEmptyString(
		stringValue(row["role_name"]),
		stringValue(row["role"]),
		stringValue(row["name"]),
	))
	value := strings.TrimSpace(firstNonEmptyString(
		stringValue(row["source_ref"]),
		stringValue(row["src"]),
		stringValue(row["value"]),
	))
	if value == "" {
		value = roleName
	}
	if value == "" {
		return ansibleRoleCandidate{}, false
	}
	return ansibleRoleCandidate{
		key:      key,
		roleName: roleName,
		value:    value,
	}, true
}

func extractStructuredAnsiblePlaybookImports(raw any) []ansibleRoleCandidate {
	var candidates []ansibleRoleCandidate
	switch typed := raw.(type) {
	case []string:
		for _, item := range typed {
			if val := strings.TrimSpace(item); val != "" {
				candidates = append(candidates, ansibleRoleCandidate{
					key:   "import_playbook",
					value: val,
				})
			}
		}
	case []map[string]any:
		for _, row := range typed {
			val := strings.TrimSpace(firstNonEmptyString(
				stringValue(row["import_playbook"]),
				stringValue(row["source_ref"]),
				stringValue(row["path"]),
				stringValue(row["value"]),
				stringValue(row["name"]),
			))
			if val != "" {
				candidates = append(candidates, ansibleRoleCandidate{
					key:   "import_playbook",
					value: val,
				})
			}
		}
	case []any:
		for _, item := range typed {
			switch elem := item.(type) {
			case string:
				if val := strings.TrimSpace(elem); val != "" {
					candidates = append(candidates, ansibleRoleCandidate{
						key:   "import_playbook",
						value: val,
					})
				}
			case map[string]any:
				val := strings.TrimSpace(firstNonEmptyString(
					stringValue(elem["import_playbook"]),
					stringValue(elem["source_ref"]),
					stringValue(elem["path"]),
					stringValue(elem["value"]),
					stringValue(elem["name"]),
				))
				if val != "" {
					candidates = append(candidates, ansibleRoleCandidate{
						key:   "import_playbook",
						value: val,
					})
				}
			}
		}
	}
	return candidates
}

func ansibleAnyMapSlice(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if row, ok := item.(map[string]any); ok {
				out = append(out, row)
			}
		}
		return out
	default:
		return nil
	}
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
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

func isAnsibleArtifact(artifactType, filePath string) bool {
	lower := strings.ToLower(filepath.ToSlash(filePath))
	if !strings.HasSuffix(lower, ".yml") && !strings.HasSuffix(lower, ".yaml") {
		return false
	}
	if pathrule.IsExcludedYAMLPath(lower) {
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
