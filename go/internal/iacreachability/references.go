// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	terraformSourcePattern = regexp.MustCompile(`(?m)\bsource\s*=\s*["']([^"']+)["']`)
	ansiblePlaybookPattern = regexp.MustCompile(`ansible-playbook\s+([^\s'"]+)`)
)

func terraformModuleArtifact(relativePath string) (string, string, bool) {
	if !strings.Contains(relativePath, "modules") {
		return "", "", false
	}
	parts := strings.Split(path.Clean(relativePath), "/")
	for i := 0; i < len(parts)-1; i++ {
		if parts[i] == "modules" && parts[i+1] != "" {
			return strings.Join(parts[:i+2], "/"), parts[i+1], true
		}
	}
	return "", "", false
}

func helmChartArtifact(relativePath string) (string, string, bool) {
	if !strings.Contains(relativePath, "Chart.yaml") || !strings.Contains(relativePath, "charts") {
		return "", "", false
	}
	clean := path.Clean(relativePath)
	parts := strings.Split(clean, "/")
	for i := 0; i < len(parts)-2; i++ {
		if parts[i] == "charts" && parts[i+1] != "" && parts[i+2] == "Chart.yaml" {
			return strings.Join(parts[:i+2], "/"), parts[i+1], true
		}
	}
	return "", "", false
}

func ansibleRoleArtifact(relativePath string) (string, string, bool) {
	if !strings.Contains(relativePath, "roles") || !strings.Contains(relativePath, "tasks") {
		return "", "", false
	}
	clean := path.Clean(relativePath)
	parts := strings.Split(clean, "/")
	for i := 0; i < len(parts)-3; i++ {
		if parts[i] == "roles" && parts[i+1] != "" && parts[i+2] == "tasks" {
			return strings.Join(parts[:i+2], "/"), parts[i+1], true
		}
	}
	return "", "", false
}

func kustomizeArtifact(relativePath string) (string, string, bool) {
	clean := path.Clean(relativePath)
	if !isKustomizationFile(clean) {
		return "", "", false
	}
	dir := path.Dir(clean)
	if dir == "." || dir == "/" {
		return "", "", false
	}
	return dir, path.Base(dir), true
}

func hasTerraformSource(s string) bool {
	offset := 0
	for {
		idx := strings.Index(s[offset:], "source")
		if idx < 0 {
			return false
		}
		pos := offset + idx
		if pos == 0 || !isWordByte(s[pos-1]) {
			j := pos + len("source")
			for j < len(s) && isASCIISpace(s[j]) {
				j++
			}
			if j < len(s) && s[j] == '=' {
				return true
			}
		}
		offset = pos + len("source")
	}
}

func isWordByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') ||
		(b >= 'a' && b <= 'z') ||
		(b >= '0' && b <= '9') ||
		b == '_'
}

func recordTerraformReferences(index referenceIndex, file File, tokens *fileTokenCache) {
	if !hasTerraformSource(file.Content) {
		return
	}
	for _, match := range terraformSourcePattern.FindAllStringSubmatch(file.Content, -1) {
		source := match[1]
		evidence := file.RelativePath + ": terraform source " + source
		if strings.Contains(source, "${") || strings.Contains(source, "{{") {
			for _, token := range tokens.get() {
				index.addReference(index.ambiguous, "terraform", token, evidence)
			}
			continue
		}
		if strings.Contains(source, "/modules/") {
			index.addReference(index.used, "terraform", source, evidence)
		}
	}
}

func recordHelmReferences(index referenceIndex, file File, tokens *fileTokenCache) {
	if !strings.Contains(file.Content, "charts/") {
		return
	}
	forEachField(file.Content, func(token string) {
		cleaned := strings.Trim(token, `"'`)
		if !strings.Contains(cleaned, "charts/") {
			return
		}
		evidence := file.RelativePath + ": helm chart reference " + cleaned
		if strings.Contains(cleaned, "{{") || strings.Contains(cleaned, "${") {
			for _, quoted := range tokens.get() {
				index.addReference(index.ambiguous, "helm", quoted, evidence)
			}
			return
		}
		_, after, _ := strings.Cut(cleaned, "charts/")
		index.addReference(index.used, "helm", after, evidence)
	})
}

func collectReachedAnsiblePlaybooks(ctx context.Context, filesByRepo map[string][]File) (map[string][]string, error) {
	reached := map[string][]string{}
	for _, files := range filesByRepo {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("collect reached Ansible playbooks: %w", err)
		}
		for i, file := range files {
			if i&63 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, fmt.Errorf("collect reached Ansible playbooks: %w", err)
				}
			}
			if !strings.Contains(file.Content, "ansible-playbook") {
				continue
			}
			for _, match := range ansiblePlaybookPattern.FindAllStringSubmatch(file.Content, -1) {
				playbook := normalizeAnsiblePlaybookPath(match[1])
				reached[playbook] = append(reached[playbook], file.RelativePath+": ansible-playbook "+match[1])
			}
		}
	}
	return reached, nil
}

func recordAnsibleReferences(index referenceIndex, file File, reachedPlaybooks map[string][]string, tokens *fileTokenCache) {
	playbook := normalizeAnsiblePlaybookPath(file.RelativePath)
	controllerEvidence := reachedPlaybooks[playbook]
	if len(controllerEvidence) == 0 {
		return
	}
	if strings.Contains(file.Content, "{{") {
		evidence := make([]string, 0, len(controllerEvidence)+1)
		evidence = append(evidence, controllerEvidence...)
		evidence = append(evidence, file.RelativePath+": dynamic role reference")
		for _, token := range tokens.get() {
			index.addReference(index.ambiguous, "ansible", token, evidence...)
		}
		return
	}
	var roleEvidence []string
	for rest := file.Content; ; {
		line, after, hasNewline := strings.Cut(rest, "\n")
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "- ") {
			if roleEvidence == nil {
				roleEvidence = make([]string, 0, len(controllerEvidence)+1)
				roleEvidence = append(roleEvidence, controllerEvidence...)
				roleEvidence = append(roleEvidence, file.RelativePath+": role reference")
			}
			index.addReference(index.used, "ansible", strings.TrimSpace(strings.TrimPrefix(line, "- ")), roleEvidence...)
		}
		if !hasNewline {
			break
		}
		rest = after
	}
}

func recordKustomizeReferences(index referenceIndex, file File, tokens *fileTokenCache) {
	isKustomization := isKustomizationFile(file.RelativePath)
	if !isKustomization && !strings.Contains(file.Content, "path:") {
		return
	}
	for rest := file.Content; ; {
		line, after, hasNewline := strings.Cut(rest, "\n")
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "path:"):
			recordKustomizePathReference(index, file, strings.TrimSpace(strings.TrimPrefix(line, "path:")), tokens)
		case isKustomization && strings.HasPrefix(line, "- "):
			recordKustomizePathReference(index, file, strings.TrimSpace(strings.TrimPrefix(line, "- ")), tokens)
		}
		if !hasNewline {
			break
		}
		rest = after
	}
}

func recordKustomizePathReference(index referenceIndex, file File, raw string, tokens *fileTokenCache) {
	cleaned := strings.Trim(strings.TrimSpace(raw), `"'`)
	if cleaned == "" {
		return
	}
	if !looksKustomizeReference(cleaned) && !strings.Contains(cleaned, "{{") && !strings.Contains(cleaned, "${") {
		return
	}
	evidence := file.RelativePath + ": kustomize path reference " + cleaned
	if strings.Contains(cleaned, "{{") || strings.Contains(cleaned, "${") {
		for _, token := range tokens.get() {
			index.addReference(index.ambiguous, "kustomize", token, evidence)
		}
		return
	}
	index.addReference(index.used, "kustomize", cleaned, evidence)
}

func isKustomizationFile(relativePath string) bool {
	base := path.Base(relativePath)
	return strings.EqualFold(base, "kustomization.yaml") || strings.EqualFold(base, "kustomization.yml")
}

func looksKustomizeReference(value string) bool {
	clean := path.Clean(value)
	return strings.Contains(clean, "/base/") ||
		strings.Contains(clean, "/bases/") ||
		strings.Contains(clean, "/overlays/") ||
		strings.HasPrefix(clean, "base/") ||
		strings.HasPrefix(clean, "bases/") ||
		strings.HasPrefix(clean, "overlays/")
}

func normalizeAnsiblePlaybookPath(raw string) string {
	clean := path.Clean(strings.Trim(raw, `"'`))
	if idx := strings.Index(clean, "playbooks/"); idx >= 0 {
		return clean[idx:]
	}
	return clean
}

func isReferenceTokenByte(b byte) bool {
	return isWordByte(b) || b == '.' || b == '-'
}

func referenceTokens(content string) []string {
	var tokens []string
	seen := map[string]struct{}{}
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
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	return tokens
}

func isASCIISpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r'
}

func forEachField(s string, fn func(string)) {
	i := 0
	n := len(s)
	for i < n {
		for i < n {
			b := s[i]
			if b < utf8.RuneSelf {
				if !isASCIISpace(b) {
					break
				}
				i++
				continue
			}
			r, size := utf8.DecodeRuneInString(s[i:])
			if !unicode.IsSpace(r) {
				break
			}
			i += size
		}
		if i >= n {
			break
		}
		start := i
		for i < n {
			b := s[i]
			if b < utf8.RuneSelf {
				if isASCIISpace(b) {
					break
				}
				i++
				continue
			}
			r, size := utf8.DecodeRuneInString(s[i:])
			if unicode.IsSpace(r) {
				break
			}
			i += size
		}
		fn(s[start:i])
	}
}
