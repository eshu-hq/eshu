// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"fmt"
	"sort"
	"strings"
)

// MaxBytesPerFile bounds input bytes accepted for deployment config metadata
// extraction so malformed or unusually large files fail safe cleanly.
const MaxBytesPerFile = 1 << 20

// Deployment configuration entity config_kind values emitted by this package.
const (
	ConfigKindDatasource         = "datasource"
	ConfigKindJNDIResource       = "jndi_resource"
	ConfigKindServletDeclaration = "servlet_declaration"
	ConfigKindSecretReference    = "secret_reference"
)

// Servlet, filter, listener, and framework declaration_kind values.
const (
	DeclarationKindServlet   = "servlet"
	DeclarationKindFilter    = "filter"
	DeclarationKindListener  = "listener"
	DeclarationKindFramework = "framework"
)

// Secret reference provider values classified by deployment config parsing.
const (
	ProviderVault                 = "vault"
	ProviderAnsibleVault          = "ansible_vault"
	ProviderSSM                   = "ssm"
	ProviderEnv                   = "env"
	ProviderJasypt                = "jasypt"
	ProviderPlaceholder           = "placeholder"
	ProviderPropertiesPlaceholder = "properties_placeholder"
)

// Source configuration file format identifiers emitted on metadata records.
const (
	SourceFormatXML              = "xml"
	SourceFormatProperties       = "properties"
	SourceFormatJinja2XML        = "jinja2_xml"
	SourceFormatJinja2Properties = "jinja2_properties"
)

type variableRecord struct {
	line            int
	configKind      string
	name            string
	sourceFormat    string
	datasourceName  string
	jndiName        string
	driver          string
	host            string
	port            string
	schema          string
	username        string
	resourceType    string
	factory         string
	servletName     string
	className       string
	urlPattern      string
	urlPatterns     []string
	framework       string
	declarationKind string
	provider        string
	keyName         string
	refPath         string
	configKey       string
}

func toVariableRows(records []variableRecord) []map[string]any {
	if len(records) == 0 {
		return []map[string]any{}
	}

	deduped := dedupeSecretReferences(records)
	sort.SliceStable(deduped, func(i, j int) bool {
		if deduped[i].line != deduped[j].line {
			return deduped[i].line < deduped[j].line
		}
		if deduped[i].configKind != deduped[j].configKind {
			return deduped[i].configKind < deduped[j].configKind
		}
		if deduped[i].name != deduped[j].name {
			return deduped[i].name < deduped[j].name
		}
		return deduped[i].configKey < deduped[j].configKey
	})

	lineNameCounts := make(map[string]int, len(deduped))
	out := make([]map[string]any, 0, len(deduped))

	for _, rec := range deduped {
		line := rec.line
		if line < 1 {
			line = 1
		}
		row := buildVariableRow(&rec, line)
		baseName, _ := row["name"].(string)
		dedupKey := fmt.Sprintf("%d\x00%s", line, baseName)
		lineNameCounts[dedupKey]++
		if count := lineNameCounts[dedupKey]; count > 1 {
			row["name"] = fmt.Sprintf("%s#%d", baseName, count)
		}
		out = append(out, row)
	}
	return out
}

func dedupeSecretReferences(records []variableRecord) []variableRecord {
	seen := make(map[string]struct{}, len(records))
	out := make([]variableRecord, 0, len(records))
	for _, rec := range records {
		if rec.configKind != ConfigKindSecretReference {
			out = append(out, rec)
			continue
		}
		key := fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s",
			rec.line, rec.provider, rec.keyName, rec.refPath, rec.configKey)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, rec)
	}
	return out
}

func buildVariableRow(rec *variableRecord, line int) map[string]any {
	row := map[string]any{
		"line_number":           line,
		"config_kind":           rec.configKind,
		"source_format":         rec.sourceFormat,
		"source_cache_withheld": true,
	}

	switch rec.configKind {
	case ConfigKindDatasource:
		dsName := sanitizeStructuralField(rec.datasourceName)
		jndi := sanitizeStructuralField(rec.jndiName)
		host := sanitizeStructuralField(rec.host)
		id := firstNonEmpty(dsName, jndi, host, "default")
		row["name"] = ConfigKindDatasource + ":" + id
		row["datasource_name"] = dsName
		row["jndi_name"] = jndi
		row["driver"] = sanitizeStructuralField(rec.driver)
		row["host"] = host
		row["port"] = sanitizeStructuralField(rec.port)
		row["schema"] = sanitizeStructuralField(rec.schema)
		row["username"] = sanitizeStructuralField(rec.username)
	case ConfigKindJNDIResource:
		jndi := sanitizeStructuralField(rec.jndiName)
		id := firstNonEmpty(jndi, sanitizeStructuralField(rec.host), "default")
		row["name"] = ConfigKindJNDIResource + ":" + id
		row["jndi_name"] = jndi
		row["resource_type"] = sanitizeStructuralField(rec.resourceType)
		row["factory"] = sanitizeStructuralField(rec.factory)
		row["host"] = sanitizeStructuralField(rec.host)
		row["port"] = sanitizeStructuralField(rec.port)
		row["schema"] = sanitizeStructuralField(rec.schema)
		row["username"] = sanitizeStructuralField(rec.username)
	case ConfigKindServletDeclaration:
		sName := sanitizeStructuralField(rec.servletName)
		cls := sanitizeStructuralField(rec.className)
		patterns := sanitizeStringSlice(rec.urlPatterns)
		pattern := sanitizeStructuralField(rec.urlPattern)
		if pattern == "" && len(patterns) > 0 {
			pattern = patterns[0]
		}
		if len(patterns) == 0 && pattern != "" {
			patterns = []string{pattern}
		}
		id := firstNonEmpty(sName, cls, pattern, "default")
		row["name"] = ConfigKindServletDeclaration + ":" + id
		row["servlet_name"] = sName
		row["class_name"] = cls
		row["url_pattern"] = pattern
		if len(patterns) > 0 {
			row["url_patterns"] = patterns
		}
		row["framework"] = sanitizeStructuralField(rec.framework)
		row["declaration_kind"] = rec.declarationKind
	case ConfigKindSecretReference:
		provider := rec.provider
		if provider == "" {
			provider = ProviderPlaceholder
		}
		keyName := sanitizeField(rec.keyName)
		refPath := sanitizeField(rec.refPath)
		configKey := sanitizeField(rec.configKey)
		id := firstNonEmpty(keyName, refPath, configKey, "unknown")
		row["name"] = ConfigKindSecretReference + ":" + provider + ":" + id
		row["provider"] = provider
		row["key_name"] = keyName
		row["ref_path"] = refPath
		row["config_key"] = configKey
	default:
		row["name"] = sanitizeField(rec.name)
	}
	return row
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func sanitizeStringSlice(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		clean := sanitizeStructuralField(value)
		if clean == "" {
			continue
		}
		if _, exists := seen[clean]; exists {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	sort.Strings(out)
	return out
}
