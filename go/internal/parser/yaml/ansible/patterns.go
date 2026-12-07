// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ansible

import (
	"regexp"
	"strings"
)

var (
	jinjaVarRefPattern   = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)
	freeFormArgPattern   = regexp.MustCompile(`\b(url|src|name|pkg)=([^\s"']+|"[^"]*"|'[^']*')`)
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

func resolveSimpleJinjaVars(raw string, vars map[string]string) string {
	if len(vars) == 0 || !strings.Contains(raw, "{{") {
		return raw
	}
	return jinjaVarRefPattern.ReplaceAllStringFunc(raw, func(match string) string {
		sub := jinjaVarRefPattern.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		if replacement, ok := vars[sub[1]]; ok {
			return replacement
		}
		return match
	})
}

func extractArtifactString(raw string, line int, section string, emitter *runtimeDepEmitter) {
	if m := tomcatArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "tomcat", m[1], "", line)
		emitter.addDependency("apache-tomcat", m[1], "generic", section, line, false)
	}
	if m := correttoPattern.FindStringSubmatch(raw); len(m) >= 3 {
		ver := firstNonEmpty(m[2], m[1])
		if ver != "" {
			emitter.addRuntime(sourceKindAnsibleTaskRuntime, "java", ver, "corretto", line)
			emitter.addDependency("amazon-corretto", ver, "generic", section, line, false)
		}
	}
	if m := temurinPattern.FindStringSubmatch(raw); len(m) >= 4 {
		ver := firstNonEmpty(m[3], m[1], m[2])
		if ver != "" {
			emitter.addRuntime(sourceKindAnsibleTaskRuntime, "java", ver, "temurin", line)
			emitter.addDependency("temurin", ver, "generic", section, line, false)
		}
	}
	if m := zuluPattern.FindStringSubmatch(raw); len(m) >= 3 {
		ver := firstNonEmpty(m[2], m[1])
		if ver != "" {
			emitter.addRuntime(sourceKindAnsibleTaskRuntime, "java", ver, "zulu", line)
			emitter.addDependency("zulu", ver, "generic", section, line, false)
		}
	}
	if m := openjdkPkgPattern.FindStringSubmatch(raw); len(m) >= 4 {
		ver := firstNonEmpty(m[1], m[2], m[3])
		if ver != "" {
			emitter.addRuntime(sourceKindAnsibleTaskRuntime, "java", ver, "openjdk", line)
			emitter.addDependency("openjdk", ver, "generic", section, line, false)
		}
	}
	if m := nodeArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "node", m[1], "", line)
		emitter.addDependency("nodejs", m[1], "generic", section, line, false)
	}
	if m := goArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "go", m[1], "", line)
		emitter.addDependency("go", m[1], "generic", section, line, false)
	}
	if m := pythonArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "python", m[1], "", line)
		emitter.addDependency("python", m[1], "generic", section, line, false)
	}
	if m := rubyArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "ruby", m[1], "", line)
		emitter.addDependency("ruby", m[1], "generic", section, line, false)
	}
	if m := phpArchivePattern.FindStringSubmatch(raw); len(m) >= 2 {
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "php", m[1], "", line)
		emitter.addDependency("php", m[1], "generic", section, line, false)
	}
}

func extractOSPackageSpec(raw string, line int, manager, section string, emitter *runtimeDepEmitter) {
	spec := strings.TrimSpace(raw)
	if spec == "" || strings.HasPrefix(spec, "-") || strings.Contains(spec, "{{") {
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
		ver := firstNonEmpty(pkgVer, m[2], m[1])
		if ver != "" {
			emitter.addRuntime(sourceKindAnsibleTaskRuntime, "java", ver, "corretto", line)
		}
		return
	}
	if m := temurinPattern.FindStringSubmatch(fullSpec); len(m) >= 4 {
		ver := firstNonEmpty(pkgVer, m[3], m[1], m[2])
		if ver != "" {
			emitter.addRuntime(sourceKindAnsibleTaskRuntime, "java", ver, "temurin", line)
		}
		return
	}
	if m := zuluPattern.FindStringSubmatch(fullSpec); len(m) >= 3 {
		ver := firstNonEmpty(pkgVer, m[2], m[1])
		if ver != "" {
			emitter.addRuntime(sourceKindAnsibleTaskRuntime, "java", ver, "zulu", line)
		}
		return
	}
	if m := openjdkPkgPattern.FindStringSubmatch(fullSpec); len(m) >= 4 {
		ver := firstNonEmpty(pkgVer, m[1], m[2], m[3])
		if ver != "" {
			emitter.addRuntime(sourceKindAnsibleTaskRuntime, "java", ver, "openjdk", line)
		}
		return
	}
	if m := tomcatArchivePattern.FindStringSubmatch(fullSpec); len(m) >= 2 {
		ver := firstNonEmpty(pkgVer, m[1])
		if ver != "" {
			emitter.addRuntime(sourceKindAnsibleTaskRuntime, "tomcat", ver, "", line)
		}
		return
	}
	lower := strings.ToLower(pkgName)
	switch {
	case strings.HasPrefix(lower, "tomcat") && len(lower) > len("tomcat") && lower[len("tomcat")] >= '0' && lower[len("tomcat")] <= '9':
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "tomcat", firstNonEmpty(pkgVer, lower[len("tomcat"):]), "", line)
	case (lower == "nodejs" || lower == "node") && pkgVer != "":
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "node", pkgVer, "", line)
	case strings.HasPrefix(lower, "python") && pkgVer != "":
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "python", pkgVer, "", line)
	case (lower == "golang" || lower == "go") && pkgVer != "":
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "go", pkgVer, "", line)
	case strings.HasPrefix(lower, "ruby") && pkgVer != "":
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "ruby", pkgVer, "", line)
	case strings.HasPrefix(lower, "php") && pkgVer != "":
		emitter.addRuntime(sourceKindAnsibleTaskRuntime, "php", pkgVer, "", line)
	}
}

func extractShellCommands(script string, startLine int, section string, emitter *runtimeDepEmitter) {
	lines := strings.Split(script, "\n")
	for idx, rawLine := range lines {
		lineNum := startLine + idx
		trimmed := strings.TrimSpace(rawLine)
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
