// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"io"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu-sdk/parsercontract/pathrule"
	"gopkg.in/yaml.v3"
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
// relationship evidence from parser-emitted parsed_file_data buckets
// (ansible_role_references, ansible_roles, ansible_playbook_imports, and
// ansible_metadata). When a file fact carries any of those structured buckets,
// structuredFileCoverage suppresses the raw YAML fallback for that
// (repository, path); when only v0.4.0 variables/iac_runtime_evidence are
// present, discoverAnsibleEvidence handles the sibling content fact.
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
	return emitAnsibleCandidateEvidence(sourceRepoID, filePath, candidates, matcher, seen)
}

// discoverAnsibleEvidence is the legacy raw YAML fallback for Ansible files
// when no file fact carries structured Ansible role/playbook buckets (current
// eshu-parser v0.4.0 emits variables and iac_runtime_evidence only). It stays
// active until eshu-parser emits structured Ansible role/playbook buckets.
func discoverAnsibleEvidence(
	sourceRepoID, filePath, content string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	if isAnsibleVaultContent(content) {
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
		candidates := ansibleRoleCandidatesForClass(document, kind)
		evidence = append(evidence, emitAnsibleCandidateEvidence(
			sourceRepoID, filePath, candidates, matcher, seen,
		)...)
	}
	return evidence
}

func emitAnsibleCandidateEvidence(
	sourceRepoID, filePath string,
	candidates []ansibleRoleCandidate,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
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

// hasStructuredAnsibleBucket reports whether parsed_file_data carries any
// structured Ansible role, playbook-import, metadata, or vault bucket.
// eshu-parser v0.4.0 emits only variables and iac_runtime_evidence for Ansible
// files, so this returns false for v0.4.0 file facts and keeps raw YAML
// fallback active until the parser emits structured Ansible buckets.
func hasStructuredAnsibleBucket(parsedFileData map[string]any) bool {
	if len(parsedFileData) == 0 {
		return false
	}
	if vault, _ := parsedFileData["ansible_vault"].(bool); vault {
		return true
	}
	if len(ansibleAnyMapSlice(parsedFileData["ansible_role_references"])) > 0 {
		return true
	}
	if len(extractStructuredAnsibleRoleRows(parsedFileData["ansible_roles"], "roles")) > 0 {
		return true
	}
	if len(extractStructuredAnsiblePlaybookImports(parsedFileData["ansible_playbook_imports"])) > 0 {
		return true
	}
	if meta, ok := parsedFileData["ansible_metadata"].(map[string]any); ok && len(meta) > 0 {
		return true
	}
	return false
}

func isAnsibleVaultContent(content string) bool {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(content), "\xef\xbb\xbf"))
	return strings.HasPrefix(trimmed, "$ANSIBLE_VAULT;")
}

func isAnsibleVaultPayload(content string, parsedFileData map[string]any) bool {
	if isAnsibleVaultContent(content) {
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

func classifyAnsibleEvidenceSource(filePath, content string) ansibleSourceClass {
	if class := classifyAnsiblePath(filePath); class != ansibleSourceNone {
		return class
	}
	if ansiblePlaybookLikeContent(content) {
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
			if roleName := strings.TrimSpace(item); roleName != "" {
				candidates = append(candidates, ansibleRoleCandidate{key: key, roleName: roleName, value: roleName})
			}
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
				if roleName := strings.TrimSpace(elem); roleName != "" {
					candidates = append(candidates, ansibleRoleCandidate{key: key, roleName: roleName, value: roleName})
				}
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
				candidates = append(candidates, ansibleRoleCandidate{key: "import_playbook", value: val})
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
				candidates = append(candidates, ansibleRoleCandidate{key: "import_playbook", value: val})
			}
		}
	case []any:
		for _, item := range typed {
			switch elem := item.(type) {
			case string:
				if val := strings.TrimSpace(elem); val != "" {
					candidates = append(candidates, ansibleRoleCandidate{key: "import_playbook", value: val})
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
					candidates = append(candidates, ansibleRoleCandidate{key: "import_playbook", value: val})
				}
			}
		}
	}
	return candidates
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
			roleName := firstNonEmptyString(stringValue(typed["role"]), stringValue(typed["name"]))
			if roleName == "" {
				continue
			}
			candidateValue := firstNonEmptyString(stringValue(typed["src"]), roleName)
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
			roleName := firstNonEmptyString(stringValue(typed["name"]), stringValue(typed["role"]))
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
		if err == io.EOF || err != nil {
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
