// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ansible

import (
	"bytes"
	"path/filepath"
	"strings"

	yamlv3 "gopkg.in/yaml.v3"
)

const ansibleVaultHeader = "$ANSIBLE_VAULT;"

// IsVaultFile reports whether source starts with an Ansible Vault file header.
func IsVaultFile(source []byte) bool {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(source, []byte("\xef\xbb\xbf")))
	return bytes.HasPrefix(trimmed, []byte(ansibleVaultHeader))
}

// IsAnsiblePath reports whether path matches standard Ansible YAML layout
// conventions outside excluded Kubernetes, Helm, CI, and dependency filenames.
func IsAnsiblePath(path string) bool {
	slashed := strings.ToLower(filepath.ToSlash(path))
	if slashed == "" || isExcludedYAMLPath(slashed) {
		return false
	}
	if !strings.HasSuffix(slashed, ".yml") && !strings.HasSuffix(slashed, ".yaml") {
		return false
	}
	for _, marker := range []string{
		"/playbooks/", "playbooks/",
		"/roles/", "roles/",
		"/group_vars/", "group_vars/",
		"/host_vars/", "host_vars/",
		"/inventories/", "inventories/",
		"/inventory/", "inventory/",
	} {
		if strings.Contains(slashed, marker) {
			return true
		}
	}
	return false
}

func isExcludedYAMLPath(slashed string) bool {
	base := filepath.Base(slashed)
	switch {
	case base == "chart.yaml", base == "chart.yml":
		return true
	case base == "kustomization.yaml", base == "kustomization.yml":
		return true
	case base == "atlantis.yaml", base == "atlantis.yml":
		return true
	case base == ".gitlab-ci.yml", base == ".gitlab-ci.yaml":
		return true
	case base == "pubspec.yaml", base == "pubspec.yml", base == "pubspec.lock":
		return true
	case base == "stack.yaml":
		return true
	case strings.HasPrefix(base, "values.") && (strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml")):
		return true
	case strings.HasPrefix(base, "values-") && (strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml")):
		return true
	case base == "values.yaml", base == "values.yml":
		return true
	case strings.HasPrefix(base, "docker-compose") && (strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml")):
		return true
	case strings.Contains(slashed, ".github/workflows/"):
		return true
	case strings.Contains(slashed, "/templates/") || strings.HasPrefix(slashed, "templates/"):
		return true
	}
	return false
}

func isAnsibleCandidate(path string, nodes []*yamlv3.Node) bool {
	slashed := strings.ToLower(filepath.ToSlash(path))
	if isExcludedYAMLPath(slashed) {
		return false
	}
	if len(nodes) == 0 {
		return IsAnsiblePath(path)
	}
	if hasNonAnsibleDocument(nodes) {
		return false
	}
	if IsAnsiblePath(path) {
		return true
	}
	for _, root := range nodes {
		if isAnsibleSequenceNode(root) {
			return true
		}
	}
	base := strings.ToLower(filepath.Base(slashed))
	if base == "site.yml" || base == "site.yaml" || base == "playbook.yml" || base == "playbook.yaml" {
		for _, root := range nodes {
			if isAnsiblePlayMapping(root) {
				return true
			}
		}
	}
	return false
}

func hasNonAnsibleDocument(nodes []*yamlv3.Node) bool {
	for _, root := range nodes {
		if root == nil || root.Kind != yamlv3.MappingNode {
			continue
		}
		keys := mappingKeys(root)
		_, hasAPIVersion := keys["apiVersion"]
		_, hasKind := keys["kind"]
		if hasAPIVersion && hasKind {
			return true
		}
		if _, hasCFN := keys["AWSTemplateFormatVersion"]; hasCFN {
			return true
		}
		if _, hasResources := keys["Resources"]; hasResources {
			if _, hasOutputs := keys["Outputs"]; hasOutputs {
				return true
			}
			if _, hasParams := keys["Parameters"]; hasParams {
				return true
			}
		}
		if _, hasServices := keys["services"]; hasServices {
			if _, hasVersion := keys["version"]; hasVersion {
				return true
			}
		}
		if _, hasJobs := keys["jobs"]; hasJobs {
			if _, hasOn := keys["on"]; hasOn {
				return true
			}
		}
	}
	return false
}

func isAnsibleSequenceNode(root *yamlv3.Node) bool {
	if root == nil || root.Kind != yamlv3.SequenceNode || len(root.Content) == 0 {
		return false
	}
	for _, item := range root.Content {
		if isAnsiblePlayMapping(item) || isAnsibleTaskMapping(item) {
			return true
		}
	}
	return false
}

func isAnsiblePlayMapping(node *yamlv3.Node) bool {
	if node == nil || node.Kind != yamlv3.MappingNode {
		return false
	}
	keys := mappingKeys(node)
	if _, hasImport := keys["import_playbook"]; hasImport {
		return true
	}
	if _, hasImportFQ := keys["ansible.builtin.import_playbook"]; hasImportFQ {
		return true
	}
	if _, hasHosts := keys["hosts"]; !hasHosts {
		return false
	}
	for _, playKey := range []string{"tasks", "roles", "pre_tasks", "post_tasks", "handlers", "vars", "vars_files", "become"} {
		if _, ok := keys[playKey]; ok {
			return true
		}
	}
	return false
}

func isAnsibleTaskMapping(node *yamlv3.Node) bool {
	if node == nil || node.Kind != yamlv3.MappingNode {
		return false
	}
	keys := mappingKeys(node)
	for _, moduleKey := range []string{
		"get_url", "ansible.builtin.get_url",
		"unarchive", "ansible.builtin.unarchive",
		"yum", "ansible.builtin.yum",
		"dnf", "ansible.builtin.dnf",
		"apt", "ansible.builtin.apt",
		"package", "ansible.builtin.package",
		"shell", "ansible.builtin.shell",
		"command", "ansible.builtin.command",
		"include_tasks", "ansible.builtin.include_tasks",
		"import_tasks", "ansible.builtin.import_tasks",
		"include_role", "ansible.builtin.include_role",
		"import_role", "ansible.builtin.import_role",
		"template", "ansible.builtin.template",
		"copy", "ansible.builtin.copy",
		"service", "ansible.builtin.service",
		"systemd", "ansible.builtin.systemd",
		"set_fact", "ansible.builtin.set_fact",
		"block",
	} {
		if _, ok := keys[moduleKey]; ok {
			return true
		}
	}
	return false
}

func mappingKeys(node *yamlv3.Node) map[string]*yamlv3.Node {
	keys := make(map[string]*yamlv3.Node, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		keys[node.Content[i].Value] = node.Content[i+1]
	}
	return keys
}
