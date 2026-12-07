// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

const sourceKindPackerRuntime = "packer_runtime"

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

var (
	hclVarInterpPattern  = regexp.MustCompile(`\$\{\s*var\.([A-Za-z_][A-Za-z0-9_-]*)\s*\}`)
	legacyUserVarPattern = regexp.MustCompile(`\{\{\s*user\s+(?:` + "`" + `([^` + "`" + `]+)` + "`" + `|"([^"]+)"|'([^']+)')\s*\}\}`)
	tomcatArchivePattern = regexp.MustCompile(`(?i)\b(?:apache-)?tomcat[-_]?(\d+(?:\.\d+){1,3})\b`)
	correttoPattern      = regexp.MustCompile(`(?i)\b(?:java-(\d+)-)?amazon-corretto(?:-(\d+(?:\.\d+){0,3}))?`)
	openjdkPkgPattern    = regexp.MustCompile(`(?i)\b(?:java-(?:1\.)?(\d+)(?:\.\d+)*-openjdk|openjdk-(\d+(?:\.\d+)*)-(?:jdk|jre)|openjdk[-_](\d+(?:\.\d+){1,2}))\b`)
	temurinPattern       = regexp.MustCompile(`(?i)\b(?:temurin-(\d+)-(?:jdk|jre)|OpenJDK(\d+)U-jdk[^/\s]*?_(\d+(?:\.\d+){1,2}))`)
	zuluPattern          = regexp.MustCompile(`(?i)\bzulu-?(\d+(?:\.\d+){0,2})(?:-ca-jdk(\d+(?:\.\d+){1,2})|-jdk)?\b`)
	nodeArchivePattern   = regexp.MustCompile(`(?i)\bnode-v(\d+(?:\.\d+){1,2})\b`)
	goArchivePattern     = regexp.MustCompile(`(?i)\bgo(\d+(?:\.\d+){1,2})\.(?:linux|darwin|src)\b`)
	pythonArchivePattern = regexp.MustCompile(`(?i)\bPython-(\d+(?:\.\d+){1,2})\.t`)
	rubyArchivePattern   = regexp.MustCompile(`(?i)\bruby-(\d+(?:\.\d+){1,2})\.tar`)
	phpArchivePattern    = regexp.MustCompile(`(?i)\bphp-(\d+(?:\.\d+){1,2})\.tar`)
	pkgPinEqualsPattern  = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._+-]*?)(?:==|=)(\d[A-Za-z0-9._~+-]*)$`)
	pkgPinDashPattern    = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9._+-]*?)-(\d+(?:\.\d+){1,3}(?:-[A-Za-z0-9._]+)?)$`)
	shellInstallPattern  = regexp.MustCompile(`(?i)\b(yum|dnf|apt-get|apt|apk)\s+(?:-[A-Za-z]+\s+)*(?:install|add)\s+([^\n;&|]+)`)
	urlTokenPattern      = regexp.MustCompile(`https?://[^\s"'` + "`" + `<>]+`)
)

type runtimeDepEmitter struct {
	lang        string
	evidence    *shared.RuntimeEvidence
	deps        []map[string]any
	seenRuntime map[string]struct{}
	seenDep     map[string]struct{}
}

func newRuntimeDepEmitter(lang string, ev *shared.RuntimeEvidence) *runtimeDepEmitter {
	return &runtimeDepEmitter{
		lang:        lang,
		evidence:    ev,
		seenRuntime: make(map[string]struct{}),
		seenDep:     make(map[string]struct{}),
	}
}

func (e *runtimeDepEmitter) addRuntime(runtime, version, dist string, line int) {
	version = strings.TrimSpace(version)
	if runtime == "" || version == "" || line < 1 || !shared.SafeVersionSpec(version) {
		return
	}
	key := fmt.Sprintf("%d|%s|%s|%s", line, runtime, version, dist)
	if _, ok := e.seenRuntime[key]; ok {
		return
	}
	e.seenRuntime[key] = struct{}{}
	e.evidence.AddWithDistribution(sourceKindPackerRuntime, runtime, version, dist, line)
}

func (e *runtimeDepEmitter) addDependency(name, version, manager, section string, line int, unresolved bool) {
	name = strings.TrimSpace(name)
	version = strings.TrimSpace(version)
	manager = strings.TrimSpace(manager)
	if name == "" || manager == "" || line < 1 {
		return
	}
	if strings.Contains(name, "{{") || strings.Contains(name, "${") || isSecretKeyName(name) {
		return
	}
	if version != "" && !shared.SafeVersionSpec(version) {
		return
	}
	key := fmt.Sprintf("%d|%s|%s|%s|%s", line, manager, section, name, version)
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
		"lang":                  e.lang,
	}
	if unresolved || version == "" {
		row["dependency_resolution_state"] = "unresolved"
	}
	e.deps = append(e.deps, row)
}

func emitAllowlistedRuntimeVar(varName, value string, line int, section string, emitter *runtimeDepEmitter) {
	if isSecretKeyName(varName) {
		return
	}
	spec, ok := allowedRuntimeVersionVars[strings.ToLower(strings.TrimSpace(varName))]
	if !ok {
		return
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || strings.Contains(trimmed, "{{") || strings.Contains(trimmed, "${") || !shared.SafeVersionSpec(trimmed) {
		return
	}
	emitter.addRuntime(spec.runtime, trimmed, spec.distribution, line)
	if spec.packageName != "" {
		emitter.addDependency(spec.packageName, trimmed, "generic", section, line, false)
	}
}

func resolveSafePackerVars(raw string, vars map[string]string) string {
	if len(vars) == 0 {
		return raw
	}
	out := hclVarInterpPattern.ReplaceAllStringFunc(raw, func(match string) string {
		sub := hclVarInterpPattern.FindStringSubmatch(match)
		if len(sub) >= 2 {
			if rep, ok := vars[sub[1]]; ok {
				return rep
			}
		}
		return match
	})
	out = legacyUserVarPattern.ReplaceAllStringFunc(out, func(match string) string {
		sub := legacyUserVarPattern.FindStringSubmatch(match)
		if len(sub) >= 4 {
			name := firstNonEmpty(sub[1], sub[2], sub[3])
			if rep, ok := vars[name]; ok {
				return rep
			}
		}
		return match
	})
	return out
}

func extractShellCommandLine(raw string, line int, section string, vars map[string]string, emitter *runtimeDepEmitter) {
	resolved := resolveSafePackerVars(raw, vars)
	for idx, chunk := range strings.Split(resolved, "\n") {
		lineNum := line + idx
		trimmed := strings.TrimSpace(chunk)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		for _, urlTok := range urlTokenPattern.FindAllString(trimmed, -1) {
			extractArtifactString(urlTok, lineNum, section, emitter)
		}
		for _, m := range shellInstallPattern.FindAllStringSubmatch(trimmed, -1) {
			if len(m) < 3 {
				continue
			}
			manager := shellToolManager(strings.ToLower(m[1]))
			for _, tok := range strings.Fields(m[2]) {
				if strings.HasPrefix(tok, "-") {
					continue
				}
				extractOSPackageSpec(strings.Trim(tok, `"'`), lineNum, manager, section, emitter)
			}
		}
	}
}

func extractArtifactString(raw string, line int, section string, emitter *runtimeDepEmitter) {
	if m := tomcatArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime("tomcat", m[1], "", line)
		emitter.addDependency("apache-tomcat", m[1], "generic", section, line, false)
	}
	if m := correttoPattern.FindStringSubmatch(raw); len(m) >= 3 {
		ver := firstNonEmpty(m[2], m[1])
		if ver != "" {
			emitter.addRuntime("java", ver, "corretto", line)
			emitter.addDependency("amazon-corretto", ver, "generic", section, line, false)
		}
	}
	if m := temurinPattern.FindStringSubmatch(raw); len(m) >= 4 {
		ver := firstNonEmpty(m[3], m[1], m[2])
		if ver != "" {
			emitter.addRuntime("java", ver, "temurin", line)
			emitter.addDependency("temurin", ver, "generic", section, line, false)
		}
	}
	if m := zuluPattern.FindStringSubmatch(raw); len(m) >= 3 {
		ver := firstNonEmpty(m[2], m[1])
		if ver != "" {
			emitter.addRuntime("java", ver, "zulu", line)
			emitter.addDependency("zulu", ver, "generic", section, line, false)
		}
	}
	if m := openjdkPkgPattern.FindStringSubmatch(raw); len(m) >= 4 {
		ver := firstNonEmpty(m[1], m[2], m[3])
		if ver != "" {
			emitter.addRuntime("java", ver, "openjdk", line)
			emitter.addDependency("openjdk", ver, "generic", section, line, false)
		}
	}
	if m := nodeArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime("node", m[1], "", line)
		emitter.addDependency("nodejs", m[1], "generic", section, line, false)
	}
	if m := goArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime("go", m[1], "", line)
		emitter.addDependency("go", m[1], "generic", section, line, false)
	}
	if m := pythonArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime("python", m[1], "", line)
		emitter.addDependency("python", m[1], "generic", section, line, false)
	}
	if m := rubyArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime("ruby", m[1], "", line)
		emitter.addDependency("ruby", m[1], "generic", section, line, false)
	}
	if m := phpArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime("php", m[1], "", line)
		emitter.addDependency("php", m[1], "generic", section, line, false)
	}
}

func extractOSPackageSpec(raw string, line int, manager, section string, emitter *runtimeDepEmitter) {
	spec := strings.TrimSpace(raw)
	if spec == "" || strings.HasPrefix(spec, "-") || strings.Contains(spec, "{{") || strings.Contains(spec, "${") {
		return
	}
	if strings.Contains(spec, "://") {
		extractArtifactString(spec, line, section, emitter)
		return
	}
	pkgName, pkgVer := splitPackageVersion(spec)
	if pkgName == "" {
		return
	}
	emitter.addDependency(pkgName, pkgVer, manager, section, line, pkgVer == "")
	extractRuntimeFromPackageName(spec, pkgName, pkgVer, line, emitter)
}

func splitPackageVersion(spec string) (name, version string) {
	if m := pkgPinEqualsPattern.FindStringSubmatch(spec); len(m) == 3 {
		return m[1], m[2]
	}
	if m := pkgPinDashPattern.FindStringSubmatch(spec); len(m) == 3 {
		return m[1], m[2]
	}
	return spec, ""
}

func extractRuntimeFromPackageName(fullSpec, pkgName, pkgVer string, line int, emitter *runtimeDepEmitter) {
	if m := correttoPattern.FindStringSubmatch(fullSpec); len(m) >= 3 {
		if ver := firstNonEmpty(pkgVer, m[2], m[1]); ver != "" {
			emitter.addRuntime("java", ver, "corretto", line)
		}
		return
	}
	if m := temurinPattern.FindStringSubmatch(fullSpec); len(m) >= 4 {
		if ver := firstNonEmpty(pkgVer, m[3], m[1], m[2]); ver != "" {
			emitter.addRuntime("java", ver, "temurin", line)
		}
		return
	}
	if m := zuluPattern.FindStringSubmatch(fullSpec); len(m) >= 3 {
		if ver := firstNonEmpty(pkgVer, m[2], m[1]); ver != "" {
			emitter.addRuntime("java", ver, "zulu", line)
		}
		return
	}
	if m := openjdkPkgPattern.FindStringSubmatch(fullSpec); len(m) >= 4 {
		if ver := firstNonEmpty(pkgVer, m[1], m[2], m[3]); ver != "" {
			emitter.addRuntime("java", ver, "openjdk", line)
		}
		return
	}
	if m := tomcatArchivePattern.FindStringSubmatch(fullSpec); len(m) >= 2 {
		if ver := firstNonEmpty(pkgVer, m[1]); ver != "" {
			emitter.addRuntime("tomcat", ver, "", line)
		}
		return
	}
	lower := strings.ToLower(pkgName)
	switch {
	case strings.HasPrefix(lower, "tomcat") && len(lower) > len("tomcat") && lower[len("tomcat")] >= '0' && lower[len("tomcat")] <= '9':
		emitter.addRuntime("tomcat", firstNonEmpty(pkgVer, lower[len("tomcat"):]), "", line)
	case (lower == "nodejs" || lower == "node") && pkgVer != "":
		emitter.addRuntime("node", pkgVer, "", line)
	case strings.HasPrefix(lower, "python") && pkgVer != "":
		emitter.addRuntime("python", pkgVer, "", line)
	case (lower == "golang" || lower == "go") && pkgVer != "":
		emitter.addRuntime("go", pkgVer, "", line)
	case strings.HasPrefix(lower, "ruby") && pkgVer != "":
		emitter.addRuntime("ruby", pkgVer, "", line)
	case strings.HasPrefix(lower, "php") && pkgVer != "":
		emitter.addRuntime("php", pkgVer, "", line)
	}
}

func shellToolManager(tool string) string {
	switch tool {
	case "yum", "dnf":
		return "rpm"
	case "apt", "apt-get":
		return "deb"
	case "apk":
		return "apk"
	default:
		return "os"
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
