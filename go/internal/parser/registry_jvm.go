// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parser

import (
	posixpath "path"
	"slices"
	"strings"
)

// jvmDefinitions returns the JVM-ecosystem parser definitions: the Java,
// Kotlin, and Scala languages and their Maven, Gradle, and sbt build-file
// bindings. They live here, appended to defaultDefinitions in
// registry_definitions.go, so that file stays under the 500-line cap.
// NewRegistry sorts by parser key and normalizes every binding list, so the
// spread keeps registration semantics identical to inline entries. Add new
// JVM-ecosystem registrations here, not in registry_definitions.go.
func jvmDefinitions() []Definition {
	return []Definition{
		{
			ParserKey:  "java",
			Language:   "java",
			Ecosystem:  "java",
			Admission:  AdmissionStructuredFact,
			Extensions: []string{".java"},
		},
		{
			ParserKey: "java_metadata",
			Language:  "java_metadata",
			Ecosystem: "java",
			Admission: AdmissionStructuredFact,
		},
		{
			ParserKey:  "gradle",
			Language:   "gradle",
			Ecosystem:  "java",
			Admission:  AdmissionStructuredFact,
			ExactNames: []string{"build.gradle", "build.gradle.kts", "libs.versions.toml"},
		},
		{
			// gradle-wrapper.properties pins the Gradle distribution, and its
			// distributionUrl can carry user:password@ userinfo. It is its own
			// exact-name definition, never bound to the gradle definition above,
			// and it binds the metadata content-store policy (#8822): the row
			// keeps the path and the source digest with an empty body, and the
			// wrapper parser emits only the version and the distribution type.
			// Parser output is not governed by the policy, so the parser, not
			// the policy, keeps credentials out of facts.
			ParserKey:    "gradle_wrapper",
			Language:     "gradle_wrapper",
			Ecosystem:    "java",
			Admission:    AdmissionStructuredFact,
			ContentStore: ContentStore{Policy: ContentStoreMetadata},
			ExactNames:   []string{"gradle-wrapper.properties"},
		},
		{
			ParserKey:  "kotlin",
			Language:   "kotlin",
			Ecosystem:  "kotlin",
			Admission:  AdmissionStructuredFact,
			Extensions: []string{".kt", ".kts"},
		},
		{
			ParserKey:  "maven",
			Language:   "maven",
			Ecosystem:  "java",
			Admission:  AdmissionStructuredFact,
			ExactNames: []string{"pom.xml"},
		},
		{
			ParserKey:  "scala",
			Language:   "scala",
			Ecosystem:  "scala",
			Admission:  AdmissionStructuredFact,
			Extensions: []string{".sc", ".scala", ".routes"},
		},
		{
			ParserKey:  "sbt",
			Language:   "sbt",
			Ecosystem:  "scala",
			Admission:  AdmissionStructuredFact,
			ExactNames: []string{"build.sbt"},
		},
		{
			ParserKey:    "sbt_properties",
			Language:     "sbt_properties",
			Ecosystem:    "scala",
			Admission:    AdmissionStructuredFact,
			ContentStore: ContentStore{Policy: ContentStoreMetadata},
			// project/build.properties is path-dispatched by PathDispatches in
			// registry_definitions.go. The base name alone is too generic for
			// a repository-wide admission.
		},
		{
			ParserKey:    "deploy_config",
			Language:     "deploy_config",
			Ecosystem:    "java",
			Admission:    AdmissionStructuredFact,
			ContentStore: ContentStore{Policy: ContentStoreMetadata},
			// Deployment XML, Java .properties under recognized directories/names,
			// and Jinja2 XML/.properties templates are path-dispatched by
			// isDeployConfigPath so generic .xml, .properties, and .j2 rules
			// keep their existing admission boundaries.
		},
	}
}

func deployConfigPathDispatch() PathDispatch {
	return PathDispatch{
		Patterns: []string{
			"**/WEB-INF/**/web.xml",
			"**/WEB-INF/**/web-*.xml",
			"components.xml",
			"pages.xml",
			"context.xml",
			"server.xml",
			"application*.properties",
			"hibernate.properties",
			"jdbc.properties",
			"database.properties",
			"datasource.properties",
			"seam.properties",
			"catalina.properties",
			"log4j*.properties",
			"config/**/*.properties",
			"conf/**/*.properties",
			"src/main/resources/**/*.properties",
			"WEB-INF/**/*.properties",
			"META-INF/**/*.properties",
			"*.xml.j2",
			"*.xml.jinja",
			"*.xml.jinja2",
			"*.properties.j2",
			"*.properties.jinja",
			"*.properties.jinja2",
		},
		ParserKey: "deploy_config",
		Examples: []string{
			"WEB-INF/web.xml",
			"src/main/webapp/WEB-INF/web-prod.xml",
			"context.xml",
			"conf/server.xml",
			"application.properties",
			"src/main/resources/application-prod.properties",
			"config/db.properties",
			"conf/server.xml.j2",
			"templates/application.properties.jinja2",
		},
	}
}

func hasDeployConfigSuffix(trimmed string) bool {
	return hasFoldSuffix(trimmed, ".xml") ||
		hasFoldSuffix(trimmed, ".properties") ||
		hasFoldSuffix(trimmed, ".j2") ||
		hasFoldSuffix(trimmed, ".jinja") ||
		hasFoldSuffix(trimmed, ".jinja2")
}

func hasFoldSuffix(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
}

func isDeployConfigPath(rawPath string) bool {
	trimmed := strings.TrimRight(rawPath, "/\\")
	if trimmed == "" {
		return false
	}
	// Fast path: non-deploy extensions (.go, .java, .yaml, ...) cannot match
	// unless a trailing "."/".." segment changes the basename under path.Clean.
	if trimmed[len(trimmed)-1] != '.' && !hasDeployConfigSuffix(trimmed) {
		return false
	}

	cleaned := strings.ToLower(posixpath.Clean(strings.ReplaceAll(rawPath, "\\", "/")))
	base := posixpath.Base(cleaned)
	if base == "" || base == "." || base == "/" {
		return false
	}

	if strings.HasPrefix(base, "phpunit.xml.") || strings.HasPrefix(base, "settings.xml.") {
		return false
	}
	if strings.HasSuffix(base, ".xml.j2") || strings.HasSuffix(base, ".properties.j2") ||
		strings.HasSuffix(base, ".xml.jinja") || strings.HasSuffix(base, ".properties.jinja") ||
		strings.HasSuffix(base, ".xml.jinja2") || strings.HasSuffix(base, ".properties.jinja2") {
		return true
	}

	dir := posixpath.Dir(cleaned)
	segments := splitSlashSegments(dir)

	if strings.HasSuffix(base, ".xml") {
		if (base == "web.xml" || strings.HasPrefix(base, "web-")) && slices.Contains(segments, "web-inf") {
			return true
		}
		switch base {
		case "components.xml", "pages.xml", "context.xml", "server.xml":
			return true
		}
		return false
	}

	if strings.HasSuffix(base, ".properties") {
		if strings.HasPrefix(base, "application") || strings.HasPrefix(base, "log4j") {
			return true
		}
		switch base {
		case "hibernate.properties", "jdbc.properties", "database.properties",
			"datasource.properties", "seam.properties", "catalina.properties":
			return true
		}
		if hasAnySegment(segments, "config", "conf", "web-inf", "meta-inf") {
			return true
		}
		return dir == "src/main/resources" ||
			strings.HasPrefix(dir, "src/main/resources/") ||
			strings.HasSuffix(dir, "/src/main/resources") ||
			strings.Contains(dir, "/src/main/resources/")
	}

	return false
}

func splitSlashSegments(dir string) []string {
	if dir == "" || dir == "." || dir == "/" {
		return nil
	}
	return strings.Split(strings.Trim(dir, "/"), "/")
}

func hasAnySegment(segments []string, targets ...string) bool {
	for _, seg := range segments {
		if slices.Contains(targets, seg) {
			return true
		}
	}
	return false
}
