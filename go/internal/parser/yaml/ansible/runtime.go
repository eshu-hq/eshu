// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ansible

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"

	yamlv3 "gopkg.in/yaml.v3"
)

const (
	sourceKindAnsibleTaskRuntime = "ansible_task_runtime"
	sourceKindAnsibleVarRuntime  = "ansible_var_runtime"
)

type runtimeVarSpec struct {
	runtime      string
	distribution string
	packageName  string
}

var allowedRuntimeVersionVars = map[string]runtimeVarSpec{
	"tomcat_version":          {runtime: "tomcat", packageName: "apache-tomcat"},
	"apache_tomcat_version":   {runtime: "tomcat", packageName: "apache-tomcat"},
	"java_version":            {runtime: "java", packageName: "java"},
	"jdk_version":             {runtime: "java", packageName: "jdk"},
	"corretto_version":        {runtime: "java", distribution: "corretto", packageName: "amazon-corretto"},
	"amazon_corretto_version": {runtime: "java", distribution: "corretto", packageName: "amazon-corretto"},
	"openjdk_version":         {runtime: "java", distribution: "openjdk", packageName: "openjdk"},
	"temurin_version":         {runtime: "java", distribution: "temurin", packageName: "temurin"},
	"zulu_version":            {runtime: "java", distribution: "zulu", packageName: "zulu"},
	"node_version":            {runtime: "node", packageName: "nodejs"},
	"nodejs_version":          {runtime: "node", packageName: "nodejs"},
	"python_version":          {runtime: "python", packageName: "python"},
	"go_version":              {runtime: "go", packageName: "go"},
	"golang_version":          {runtime: "go", packageName: "go"},
	"ruby_version":            {runtime: "ruby", packageName: "ruby"},
	"php_version":             {runtime: "php", packageName: "php"},
	"dotnet_version":          {runtime: "dotnet", packageName: "dotnet"},
}

type runtimeDepEmitter struct {
	evidence    *shared.RuntimeEvidence
	deps        []map[string]any
	seenRuntime map[string]struct{}
	seenDep     map[string]struct{}
}

func newRuntimeDepEmitter(ev *shared.RuntimeEvidence) *runtimeDepEmitter {
	return &runtimeDepEmitter{
		evidence:    ev,
		seenRuntime: make(map[string]struct{}),
		seenDep:     make(map[string]struct{}),
	}
}

func (e *runtimeDepEmitter) addRuntime(sourceKind, runtime, version, dist string, line int) {
	version = strings.TrimSpace(version)
	if runtime == "" || version == "" || line < 1 {
		return
	}
	if !shared.SafeVersionSpec(version) {
		return
	}
	key := fmt.Sprintf("%d|%s|%s|%s|%s", line, sourceKind, runtime, version, dist)
	if _, ok := e.seenRuntime[key]; ok {
		return
	}
	e.seenRuntime[key] = struct{}{}
	e.evidence.AddWithDistribution(sourceKind, runtime, version, dist, line)
}

func (e *runtimeDepEmitter) addDependency(name, version, manager, section string, line int, unresolved bool) {
	name = strings.TrimSpace(name)
	version = strings.TrimSpace(version)
	manager = strings.TrimSpace(manager)
	if name == "" || manager == "" || line < 1 {
		return
	}
	if !shared.IsValidOSPackageName(name) || shared.IsSecretDependencyName(name) {
		return
	}
	if version != "" && !shared.SafeVersionSpec(version) {
		return
	}
	key := fmt.Sprintf("%s|%s|%s|%s", manager, section, name, version)
	if _, ok := e.seenDep[key]; ok {
		return
	}
	e.seenDep[key] = struct{}{}

	row := map[string]any{
		"name":                  name,
		"value":                 version,
		"section":               section,
		"config_kind":           "dependency",
		"package_manager":       manager,
		"line_number":           line,
		"source_cache_withheld": true,
		"lang":                  "yaml",
	}
	if unresolved || version == "" {
		row["dependency_resolution_state"] = "unresolved"
	}
	e.deps = append(e.deps, row)
}

func collectSafeVarsAndEmitRuntimeVars(nodes []*yamlv3.Node, emitter *runtimeDepEmitter) map[string]string {
	vars := make(map[string]string)
	for _, root := range nodes {
		walkSafeVars(root, vars, emitter)
	}
	return vars
}

func walkSafeVars(node *yamlv3.Node, vars map[string]string, emitter *runtimeDepEmitter) {
	if node == nil {
		return
	}
	switch node.Kind {
	case yamlv3.DocumentNode:
		for _, child := range node.Content {
			walkSafeVars(child, vars, emitter)
		}
	case yamlv3.SequenceNode:
		for _, item := range node.Content {
			if item == nil || item.Kind != yamlv3.MappingNode {
				continue
			}
			keys := mappingKeys(item)
			if varsNode := keys["vars"]; varsNode != nil {
				collectVarsFromMapping(varsNode, vars, emitter)
			}
		}
	case yamlv3.MappingNode:
		collectVarsFromMapping(node, vars, emitter)
		// Handle YAML inventories (`all: { vars: ... }`, `children: { group: { vars: ... } }`).
		for i := 0; i+1 < len(node.Content); i += 2 {
			k, v := node.Content[i].Value, node.Content[i+1]
			if k == "vars" && v.Kind == yamlv3.MappingNode {
				collectVarsFromMapping(v, vars, emitter)
				continue
			}
			if v.Kind == yamlv3.MappingNode && (k == "all" || k == "children" || k == "hosts" || !isAnsibleTaskKey(k)) {
				walkInventorySubtree(v, vars, emitter)
			}
		}
	default:
	}
}

func walkInventorySubtree(node *yamlv3.Node, vars map[string]string, emitter *runtimeDepEmitter) {
	if node == nil || node.Kind != yamlv3.MappingNode {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		k, v := node.Content[i].Value, node.Content[i+1]
		if k == "vars" && v.Kind == yamlv3.MappingNode {
			collectVarsFromMapping(v, vars, emitter)
			continue
		}
		if v.Kind == yamlv3.MappingNode {
			walkInventorySubtree(v, vars, emitter)
		}
	}
}

func collectVarsFromMapping(node *yamlv3.Node, vars map[string]string, emitter *runtimeDepEmitter) {
	if node == nil || node.Kind != yamlv3.MappingNode {
		return
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		kNode, vNode := node.Content[i], node.Content[i+1]
		key := strings.TrimSpace(kNode.Value)
		if key == "" || isSecretKeyName(key) || isInlineVaultNode(vNode) {
			continue
		}
		if vNode.Kind != yamlv3.ScalarNode {
			continue
		}
		val := strings.TrimSpace(vNode.Value)
		if val == "" || strings.Contains(val, "lookup(") || strings.Contains(val, "query(") {
			continue
		}
		if shared.SafeVersionSpec(val) && !strings.Contains(val, "{{") {
			vars[key] = val
		}
		lowerKey := strings.ToLower(key)
		if spec, ok := allowedRuntimeVersionVars[lowerKey]; ok {
			if strings.Contains(val, "{{") {
				continue
			}
			line := vNode.Line
			if line < 1 {
				line = kNode.Line
			}
			emitter.addRuntime(sourceKindAnsibleVarRuntime, spec.runtime, val, spec.distribution, line)
			if spec.packageName != "" {
				emitter.addDependency(spec.packageName, val, "generic", "ansible_vars", line, false)
			}
		}
	}
}

func extractTasksFromNodes(nodes []*yamlv3.Node, vars map[string]string, emitter *runtimeDepEmitter) {
	for _, root := range nodes {
		if root == nil {
			continue
		}
		if root.Kind == yamlv3.DocumentNode {
			extractTasksFromNodes(root.Content, vars, emitter)
			continue
		}
		if root.Kind != yamlv3.SequenceNode {
			continue
		}
		for _, item := range root.Content {
			if item == nil || item.Kind != yamlv3.MappingNode {
				continue
			}
			if isAnsiblePlayMapping(item) {
				keys := mappingKeys(item)
				for _, listKey := range []string{"pre_tasks", "tasks", "post_tasks", "handlers"} {
					if listNode := keys[listKey]; listNode != nil && listNode.Kind == yamlv3.SequenceNode {
						extractTaskSequence(listNode, vars, emitter)
					}
				}
				continue
			}
			extractTaskNode(item, vars, emitter)
		}
	}
}

func extractTaskSequence(seq *yamlv3.Node, vars map[string]string, emitter *runtimeDepEmitter) {
	if seq == nil || seq.Kind != yamlv3.SequenceNode {
		return
	}
	for _, task := range seq.Content {
		extractTaskNode(task, vars, emitter)
	}
}

func extractTaskNode(task *yamlv3.Node, vars map[string]string, emitter *runtimeDepEmitter) {
	if task == nil || task.Kind != yamlv3.MappingNode {
		return
	}
	keys := mappingKeys(task)
	for _, blockKey := range []string{"block", "rescue", "always"} {
		if nested := keys[blockKey]; nested != nil && nested.Kind == yamlv3.SequenceNode {
			extractTaskSequence(nested, vars, emitter)
		}
	}

	loopItems := collectLoopItems(keys, vars)

	for i := 0; i+1 < len(task.Content); i += 2 {
		modKey := strings.TrimSpace(task.Content[i].Value)
		modVal := task.Content[i+1]
		switch normalizeAnsibleModule(modKey) {
		case "get_url", "unarchive":
			extractDownloadTask(normalizeAnsibleModule(modKey), modVal, task.Content[i].Line, vars, loopItems, emitter)
		case "yum", "dnf":
			extractPackageTask("rpm", normalizeAnsibleModule(modKey), modVal, task.Content[i].Line, vars, loopItems, emitter)
		case "apt":
			extractPackageTask("deb", "apt", modVal, task.Content[i].Line, vars, loopItems, emitter)
		case "package":
			extractPackageTask("os", "package", modVal, task.Content[i].Line, vars, loopItems, emitter)
		case "shell", "command":
			extractShellTask(normalizeAnsibleModule(modKey), modVal, keys["args"], task.Content[i].Line, vars, emitter)
		}
	}
}

func normalizeAnsibleModule(key string) string {
	lower := strings.ToLower(strings.TrimSpace(key))
	return strings.TrimPrefix(lower, "ansible.builtin.")
}

func isAnsibleTaskKey(key string) bool {
	switch normalizeAnsibleModule(key) {
	case "get_url", "unarchive", "yum", "dnf", "apt", "package", "shell", "command":
		return true
	default:
		return false
	}
}

type positionedString struct {
	value string
	line  int
}

func collectLoopItems(keys map[string]*yamlv3.Node, vars map[string]string) []positionedString {
	var out []positionedString
	for _, loopKey := range []string{"loop", "with_items"} {
		node := keys[loopKey]
		if node == nil || node.Kind != yamlv3.SequenceNode {
			continue
		}
		for _, item := range node.Content {
			if item.Kind == yamlv3.ScalarNode && !isInlineVaultNode(item) {
				out = append(out, positionedString{
					value: resolveSimpleJinjaVars(strings.TrimSpace(item.Value), vars),
					line:  item.Line,
				})
			}
		}
	}
	return out
}

func extractDownloadTask(module string, node *yamlv3.Node, fallbackLine int, vars map[string]string, loopItems []positionedString, emitter *runtimeDepEmitter) {
	section := "ansible_task:" + module
	for _, target := range extractModuleValues(node, fallbackLine, []string{"url", "src"}, vars, loopItems) {
		extractArtifactString(target.value, target.line, section, emitter)
	}
}

func extractPackageTask(manager, module string, node *yamlv3.Node, fallbackLine int, vars map[string]string, loopItems []positionedString, emitter *runtimeDepEmitter) {
	section := "ansible_task:" + module
	for _, pkg := range extractModuleValues(node, fallbackLine, []string{"name", "pkg"}, vars, loopItems) {
		extractOSPackageSpec(pkg.value, pkg.line, manager, section, emitter)
	}
}

func extractShellTask(module string, node, taskArgs *yamlv3.Node, fallbackLine int, vars map[string]string, emitter *runtimeDepEmitter) {
	raw, line := shellCommandFromNode(node, fallbackLine)
	if strings.TrimSpace(raw) == "" {
		raw, line = shellCommandFromMapping(taskArgs, fallbackLine)
	}
	if strings.TrimSpace(raw) == "" {
		return
	}
	resolved := resolveSimpleJinjaVars(raw, vars)
	section := "ansible_task:" + module
	extractShellCommands(resolved, line, section, emitter)
}

func shellCommandFromNode(node *yamlv3.Node, fallbackLine int) (string, int) {
	if node == nil || isInlineVaultNode(node) {
		return "", fallbackLine
	}
	switch node.Kind {
	case yamlv3.ScalarNode:
		if node.Tag == "!!null" || strings.TrimSpace(node.Value) == "" {
			return "", fallbackLine
		}
		line := fallbackLine
		if node.Line > 0 {
			line = node.Line
		}
		return node.Value, line
	case yamlv3.MappingNode:
		return shellCommandFromMapping(node, fallbackLine)
	default:
		return "", fallbackLine
	}
}

func shellCommandFromMapping(node *yamlv3.Node, fallbackLine int) (string, int) {
	if node == nil || node.Kind != yamlv3.MappingNode {
		return "", fallbackLine
	}
	keys := mappingKeys(node)
	for _, key := range []string{"cmd", "free_form"} {
		if cmd := keys[key]; cmd != nil && cmd.Kind == yamlv3.ScalarNode && !isInlineVaultNode(cmd) && cmd.Tag != "!!null" && strings.TrimSpace(cmd.Value) != "" {
			line := fallbackLine
			if cmd.Line > 0 {
				line = cmd.Line
			}
			return cmd.Value, line
		}
	}
	if nestedArgs := keys["args"]; nestedArgs != nil && nestedArgs.Kind == yamlv3.MappingNode {
		return shellCommandFromMapping(nestedArgs, fallbackLine)
	}
	return "", fallbackLine
}

func extractModuleValues(node *yamlv3.Node, fallbackLine int, paramKeys []string, vars map[string]string, loopItems []positionedString) []positionedString {
	var out []positionedString
	if node == nil {
		return nil
	}
	switch node.Kind {
	case yamlv3.MappingNode:
		keys := mappingKeys(node)
		for _, k := range paramKeys {
			v := keys[k]
			if v == nil {
				continue
			}
			switch v.Kind {
			case yamlv3.ScalarNode:
				if isInlineVaultNode(v) {
					continue
				}
				val := strings.TrimSpace(v.Value)
				line := v.Line
				if line < 1 {
					line = fallbackLine
				}
				if strings.Contains(val, "{{ item") && len(loopItems) > 0 {
					for _, li := range loopItems {
						expanded := strings.ReplaceAll(val, "{{ item }}", li.value)
						expanded = strings.ReplaceAll(expanded, "{{item}}", li.value)
						out = append(out, positionedString{value: resolveSimpleJinjaVars(expanded, vars), line: li.line})
					}
				} else {
					out = append(out, positionedString{value: resolveSimpleJinjaVars(val, vars), line: line})
				}
			case yamlv3.SequenceNode:
				for _, item := range v.Content {
					if item.Kind == yamlv3.ScalarNode && !isInlineVaultNode(item) {
						line := item.Line
						if line < 1 {
							line = fallbackLine
						}
						out = append(out, positionedString{
							value: resolveSimpleJinjaVars(strings.TrimSpace(item.Value), vars),
							line:  line,
						})
					}
				}
			default:
			}
		}
	case yamlv3.ScalarNode:
		if isInlineVaultNode(node) {
			return nil
		}
		line := node.Line
		if line < 1 {
			line = fallbackLine
		}
		for _, m := range freeFormArgPattern.FindAllStringSubmatch(node.Value, -1) {
			if len(m) < 3 {
				continue
			}
			argKey := strings.ToLower(m[1])
			argVal := strings.Trim(m[2], `"'`)
			for _, want := range paramKeys {
				if argKey == want {
					out = append(out, positionedString{value: resolveSimpleJinjaVars(argVal, vars), line: line})
				}
			}
		}
	default:
	}
	return out
}
