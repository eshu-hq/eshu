// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package maven parses Maven POM (pom.xml) manifests into the parent parser
// payload contract so the supply-chain impact reducer can correlate
// repository-declared Maven dependencies to package-registry identity.
//
// The parser never executes Maven, resolves parent POMs, or performs network
// lookups. It records the dependency truth that can be proven from the file
// alone and marks unresolved property references or missing versions as
// partial/unresolved evidence rather than guessing.
package maven

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

// Parse decodes a Maven POM and returns the parent parser payload with a
// content_entity-shaped "variables" bucket carrying one row per declared
// dependency. The returned package_manager is always "maven"; the reducer
// normalizes that to the Maven ecosystem.
func Parse(path string, isDependency bool, options shared.Options) (map[string]any, error) {
	source, err := shared.ReadSource(path)
	if err != nil {
		return nil, err
	}

	payload := shared.BasePayload(path, "maven", isDependency)
	if len(source) == 0 {
		if options.IndexSource {
			payload["source"] = string(source)
		}
		return payload, nil
	}

	var project pomProject
	if err := xml.Unmarshal(source, &project); err != nil {
		return nil, fmt.Errorf("parse maven pom %q: %w", path, err)
	}

	rows := make([]map[string]any, 0)
	payload["jvm_runtime_evidence"] = runtimeEvidence(source, project)
	properties := project.Properties.values()
	if rawCoord, normalizedCoord, ok := extractProjectCoordinate(project, properties); ok {
		payload["package_manifest"] = map[string]any{
			"ecosystem": "maven",
			"name":      normalizedCoord,
			"raw_name":  rawCoord,
		}
	}
	lineNumber := 1
	for _, dependency := range project.Dependencies.Dependency {
		row, ok := buildDependencyRow(dependency, "dependencies", properties, lineNumber)
		if !ok {
			continue
		}
		rows = append(rows, row)
		lineNumber++
	}
	for _, dependency := range project.DependencyManagement.Dependencies.Dependency {
		row, ok := buildDependencyRow(dependency, "dependencyManagement", properties, lineNumber)
		if !ok {
			continue
		}
		rows = append(rows, row)
		lineNumber++
	}
	for _, profile := range project.Profiles.Profile {
		for _, dependency := range profile.Dependencies.Dependency {
			row, ok := buildDependencyRow(dependency, "profiles:"+profile.ID+":dependencies", properties, lineNumber)
			if !ok {
				continue
			}
			rows = append(rows, row)
			lineNumber++
		}
	}

	sort.SliceStable(rows, func(i, j int) bool {
		left, _ := rows[i]["name"].(string)
		right, _ := rows[j]["name"].(string)
		return left < right
	})
	payload["variables"] = rows

	if options.IndexSource {
		payload["source"] = string(source)
	}
	return payload, nil
}

type pomProject struct {
	XMLName    xml.Name `xml:"project"`
	GroupID    string   `xml:"groupId"`
	ArtifactID string   `xml:"artifactId"`
	Parent     struct {
		GroupID string `xml:"groupId"`
	} `xml:"parent"`
	Properties           pomProperties     `xml:"properties"`
	Dependencies         pomDependencyList `xml:"dependencies"`
	DependencyManagement struct {
		Dependencies pomDependencyList `xml:"dependencies"`
	} `xml:"dependencyManagement"`
	Profiles struct {
		Profile []struct {
			ID           string            `xml:"id"`
			Dependencies pomDependencyList `xml:"dependencies"`
		} `xml:"profile"`
	} `xml:"profiles"`
}

// ExtractPackageCoordinate decodes one Maven POM and returns its normalized
// lowercase "groupId:artifactId" project coordinate, falling back to
// <parent><groupId> when top-level <groupId> is omitted. Returns "" on invalid
// XML, missing coordinates, or unresolved property references.
func ExtractPackageCoordinate(source []byte) string {
	if len(source) == 0 {
		return ""
	}
	var project pomProject
	if err := xml.Unmarshal(source, &project); err != nil {
		return ""
	}
	_, normalized, ok := extractProjectCoordinate(project, project.Properties.values())
	if !ok {
		return ""
	}
	return normalized
}

func extractProjectCoordinate(project pomProject, properties map[string]string) (string, string, bool) {
	groupID := strings.TrimSpace(project.GroupID)
	if groupID == "" {
		groupID = strings.TrimSpace(project.Parent.GroupID)
	}
	artifactID := strings.TrimSpace(project.ArtifactID)
	if groupID == "" || artifactID == "" {
		return "", "", false
	}
	resolvedGroup, unresolvedGroup := resolvePropertyReferences(groupID, properties)
	resolvedArtifact, unresolvedArtifact := resolvePropertyReferences(artifactID, properties)
	if len(unresolvedGroup) > 0 || len(unresolvedArtifact) > 0 {
		return "", "", false
	}
	resolvedGroup = strings.TrimSpace(resolvedGroup)
	resolvedArtifact = strings.TrimSpace(resolvedArtifact)
	if resolvedGroup == "" || resolvedArtifact == "" {
		return "", "", false
	}
	raw := resolvedGroup + ":" + resolvedArtifact
	return raw, strings.ToLower(raw), true
}

type pomDependencyList struct {
	Dependency []pomDependency `xml:"dependency"`
}

type pomDependency struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Scope      string `xml:"scope"`
	Optional   string `xml:"optional"`
	Type       string `xml:"type"`
	Classifier string `xml:"classifier"`
}

type pomProperties struct {
	Entries []pomProperty `xml:",any"`
}

type pomProperty struct {
	XMLName xml.Name
	Value   string `xml:",chardata"`
}

func (p pomProperties) values() map[string]string {
	out := make(map[string]string, len(p.Entries))
	for _, entry := range p.Entries {
		name := entry.XMLName.Local
		if name == "" {
			continue
		}
		out[name] = strings.TrimSpace(entry.Value)
	}
	return out
}

var propertyReferencePattern = regexp.MustCompile(`\$\{([^}]+)\}`)

func buildDependencyRow(
	dependency pomDependency,
	baseSection string,
	properties map[string]string,
	lineNumber int,
) (map[string]any, bool) {
	groupID := strings.TrimSpace(dependency.GroupID)
	artifactID := strings.TrimSpace(dependency.ArtifactID)
	if groupID == "" || artifactID == "" {
		return nil, false
	}

	scope := strings.ToLower(strings.TrimSpace(dependency.Scope))
	if scope == "" {
		scope = "compile"
	}
	section := baseSection
	if scope != "compile" {
		section = baseSection + ":" + scope
	}

	rawVersion := strings.TrimSpace(dependency.Version)
	resolutionState := "resolved"
	unresolvedKeys := []string(nil)
	value := rawVersion
	if rawVersion == "" {
		resolutionState = "partial"
	} else {
		resolved, unresolved := resolvePropertyReferences(rawVersion, properties)
		value = resolved
		if len(unresolved) > 0 {
			resolutionState = "unresolved"
			unresolvedKeys = unresolved
			value = rawVersion
		} else if hasIllegalMavenVersionChar(value) {
			// A version holding a character Maven's model validator
			// forbids is not a version, whether written literally or
			// reached through a local property: the row stays unresolved
			// and keeps the literal text. It names no property key, so
			// none is recorded.
			resolutionState = "unresolved"
			value = rawVersion
		}
	}

	row := map[string]any{
		"name":                        groupID + ":" + artifactID,
		"line_number":                 lineNumber,
		"value":                       value,
		"section":                     section,
		"config_kind":                 "dependency",
		"package_manager":             "maven",
		"lang":                        "maven",
		"dependency_scope":            scope,
		"dependency_resolution_state": resolutionState,
		"direct_dependency":           true,
		"dependency_path_kind":        "manifest",
	}
	if strings.EqualFold(strings.TrimSpace(dependency.Optional), "true") {
		row["dependency_optional"] = true
	} else {
		row["dependency_optional"] = false
	}
	if dependency.Type != "" {
		row["dependency_type"] = strings.TrimSpace(dependency.Type)
	}
	if dependency.Classifier != "" {
		row["dependency_classifier"] = strings.TrimSpace(dependency.Classifier)
	}
	if len(unresolvedKeys) > 0 {
		row["dependency_unresolved_keys"] = unresolvedKeys
	}
	return row, true
}

// illegalMavenVersionChars is Maven's DefaultModelValidator
// ILLEGAL_VERSION_CHARS: a version holding one is rejected by the model
// validator, so it names no releasable version.
const illegalMavenVersionChars = `\/:"<>|?*`

// hasIllegalMavenVersionChar reports whether version holds a character Maven
// forbids in a version.
func hasIllegalMavenVersionChar(version string) bool {
	return strings.ContainsAny(version, illegalMavenVersionChars)
}

func resolvePropertyReferences(raw string, properties map[string]string) (string, []string) {
	if !strings.Contains(raw, "${") {
		return raw, nil
	}
	unresolved := make([]string, 0)
	seen := make(map[string]struct{})
	resolved := propertyReferencePattern.ReplaceAllStringFunc(raw, func(match string) string {
		key := strings.TrimSpace(match[2 : len(match)-1])
		if key == "" {
			return match
		}
		if value, ok := properties[key]; ok && value != "" {
			return value
		}
		if _, recorded := seen[key]; !recorded {
			seen[key] = struct{}{}
			unresolved = append(unresolved, key)
		}
		return match
	})
	sort.Strings(unresolved)
	return resolved, unresolved
}

// ExtractRuntimeEvidence reads the four JVM properties from one supplied POM.
// The native parser calls runtimeEvidence with its already decoded document.
func ExtractRuntimeEvidence(source []byte) shared.RuntimeEvidence {
	evidence := shared.NewRuntimeEvidence(source)
	if evidence.State == "over_cap" {
		return evidence
	}
	var project pomProject
	if err := xml.Unmarshal(source, &project); err != nil {
		evidence.State = "unavailable"
		return evidence
	}
	return runtimeEvidence(source, project)
}

func runtimeEvidence(source []byte, project pomProject) shared.RuntimeEvidence {
	evidence := shared.NewRuntimeEvidence(source)
	if evidence.State == "over_cap" {
		return evidence
	}
	kinds := map[string]string{
		"maven.compiler.release": "pom_maven_compiler_release",
		"maven.compiler.source":  "pom_maven_compiler_source",
		"maven.compiler.target":  "pom_maven_compiler_target",
		"java.version":           "pom_java_version",
	}
	for _, property := range project.Properties.Entries {
		name := property.XMLName.Local
		kind, ok := kinds[name]
		if !ok {
			continue
		}
		// A repeated spelling cannot be assigned an unambiguous source line.
		opening := []byte("<" + name + ">")
		at := bytes.Index(source, opening)
		if at < 0 || bytes.LastIndex(source, opening) != at {
			evidence.Rejected++
			continue
		}
		line := 1 + bytes.Count(source[:at], []byte{'\n'})
		evidence.Add(kind, "java", property.Value, line)
	}
	return evidence
}
