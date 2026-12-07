// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ansible

import (
	"bytes"
	"path/filepath"
	"strings"
	"unicode"

	yamlv3 "gopkg.in/yaml.v3"
)

const ansibleVaultHeader = "$ANSIBLE_VAULT;"

// IsVaultFile reports whether source starts with an Ansible Vault file header.
func IsVaultFile(source []byte) bool {
	trimmed := bytes.TrimLeftFunc(bytes.TrimPrefix(source, []byte("\xef\xbb\xbf")), unicode.IsSpace)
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

// IsExcludedYAMLPath reports whether path matches a non-Ansible YAML file
// convention (Helm charts/values, Kustomize, Compose, CI, Pubspec, Stack).
func IsExcludedYAMLPath(path string) bool {
	slashed := strings.ToLower(filepath.ToSlash(path))
	return isExcludedYAMLPath(slashed)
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
	case base == "pnpm-lock.yaml", base == "pnpm-lock.yml", base == ".yarnrc.yml":
		return true
	case base == "stack.yaml":
		return true
	case strings.HasPrefix(base, "values.") && (strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml")):
		return true
	case strings.HasPrefix(base, "values-") && (strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml")):
		return true
	case base == "values.yaml", base == "values.yml":
		return true
	case base == "compose.yaml", base == "compose.yml",
		(strings.HasPrefix(base, "compose.") || strings.HasPrefix(base, "docker-compose")) &&
			(strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml")):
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
		apiVersionNode, hasAPIVersion := keys["apiVersion"]
		kindNode, hasKind := keys["kind"]
		if hasAPIVersion && hasKind {
			return true
		}
		if hasAPIVersion && strings.HasPrefix(strings.TrimSpace(apiVersionNode.Value), "kustomize.config.k8s.io/") {
			return true
		}
		if hasKind && strings.EqualFold(strings.TrimSpace(kindNode.Value), "Kustomization") {
			return true
		}
		if _, hasCFN := keys["AWSTemplateFormatVersion"]; hasCFN {
			return true
		}
		if transformNode, hasTransform := keys["Transform"]; hasTransform && isSAMTransformNode(transformNode) {
			if _, hasResources := keys["Resources"]; hasResources {
				return true
			}
		}
		if resNode, hasResources := keys["Resources"]; hasResources {
			if _, hasOutputs := keys["Outputs"]; hasOutputs {
				return true
			}
			if _, hasParams := keys["Parameters"]; hasParams {
				return true
			}
			if hasCloudFormationResourceTypes(resNode) {
				return true
			}
		}
		if servicesNode, hasServices := keys["services"]; hasServices {
			if _, hasVersion := keys["version"]; hasVersion {
				return true
			}
			if isComposeServicesMapping(servicesNode) {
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

func isSAMTransformNode(node *yamlv3.Node) bool {
	if node == nil {
		return false
	}
	if node.Kind == yamlv3.ScalarNode {
		return strings.HasPrefix(strings.TrimSpace(node.Value), "AWS::Serverless")
	}
	if node.Kind == yamlv3.SequenceNode {
		for _, item := range node.Content {
			if item != nil && item.Kind == yamlv3.ScalarNode && strings.HasPrefix(strings.TrimSpace(item.Value), "AWS::Serverless") {
				return true
			}
		}
	}
	return false
}

func hasCloudFormationResourceTypes(node *yamlv3.Node) bool {
	if node == nil || node.Kind != yamlv3.MappingNode {
		return false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		res := node.Content[i+1]
		if res == nil || res.Kind != yamlv3.MappingNode {
			continue
		}
		resKeys := mappingKeys(res)
		if typeNode, ok := resKeys["Type"]; ok && typeNode.Kind == yamlv3.ScalarNode {
			t := strings.TrimSpace(typeNode.Value)
			if strings.HasPrefix(t, "AWS::") || strings.HasPrefix(t, "Alexa::") {
				return true
			}
		}
	}
	return false
}

func isComposeServicesMapping(node *yamlv3.Node) bool {
	if node == nil || node.Kind != yamlv3.MappingNode || len(node.Content) < 2 {
		return false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		svc := node.Content[i+1]
		if svc == nil || svc.Kind != yamlv3.MappingNode {
			continue
		}
		svcKeys := mappingKeys(svc)
		for _, k := range []string{"image", "build", "ports", "volumes", "environment", "depends_on", "command", "entrypoint", "container_name", "restart", "networks", "deploy", "env_file", "expose", "profiles"} {
			if _, ok := svcKeys[k]; ok {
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
