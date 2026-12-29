// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iacreachability

import (
	"path"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type composeDocument struct {
	Services map[string]any `yaml:"services"`
}

func composeServiceArtifacts(file File) []artifact {
	if !isComposeFile(file.RelativePath) {
		return nil
	}
	var doc composeDocument
	if err := yaml.Unmarshal([]byte(file.Content), &doc); err != nil || len(doc.Services) == 0 {
		return nil
	}
	names := make([]string, 0, len(doc.Services))
	for name := range doc.Services {
		name = strings.TrimSpace(name)
		if name != "" {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	artifacts := make([]artifact, 0, len(names))
	for _, name := range names {
		artifacts = append(artifacts, artifact{
			family: "compose",
			repoID: file.RepoID,
			path:   "services/" + name,
			name:   name,
			evidence: []string{
				file.RelativePath + ": compose service exists",
			},
		})
	}
	return artifacts
}

var (
	composeQuoteReplacer = strings.NewReplacer("'", " ", `"`, " ")
	composeSubcommands   = map[string]bool{
		"exec":    true,
		"logs":    true,
		"restart": true,
		"run":     true,
		"start":   true,
		"stop":    true,
		"up":      true,
	}
)

func isComposeFile(relativePath string) bool {
	base := path.Base(relativePath)
	return strings.EqualFold(base, "compose.yaml") ||
		strings.EqualFold(base, "compose.yml") ||
		strings.EqualFold(base, "docker-compose.yaml") ||
		strings.EqualFold(base, "docker-compose.yml")
}

func recordComposeReferences(index referenceIndex, file File, tokens *fileTokenCache) {
	if !strings.Contains(file.Content, "docker compose") && !strings.Contains(file.Content, "docker-compose") {
		return
	}
	for rest := file.Content; ; {
		line, after, hasNewline := strings.Cut(rest, "\n")
		line = strings.TrimSpace(line)
		if strings.Contains(line, "docker compose") || strings.Contains(line, "docker-compose") {
			evidence := file.RelativePath + ": compose service reference " + line
			if strings.Contains(line, "{{") || strings.Contains(line, "${") {
				for _, token := range tokens.get() {
					index.addReference(index.ambiguous, "compose", token, evidence)
				}
			} else {
				for _, service := range composeServicesFromCommand(line) {
					index.addReference(index.used, "compose", service, evidence)
				}
			}
		}
		if !hasNewline {
			break
		}
		rest = after
	}
}

func composeServicesFromCommand(line string) []string {
	fields := strings.Fields(composeQuoteReplacer.Replace(line))
	seenCommand := false
	var services []string
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		if !seenCommand {
			if composeSubcommands[field] {
				seenCommand = true
			}
			continue
		}
		if strings.HasPrefix(field, "-") || field == "docker" || field == "compose" || field == "docker-compose" {
			continue
		}
		if strings.Contains(field, "/") || strings.Contains(field, ".") || strings.Contains(field, "=") {
			continue
		}
		services = append(services, field)
	}
	return services
}
