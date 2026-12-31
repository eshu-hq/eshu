// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	textutil "github.com/eshu-hq/eshu/go/internal/contract/str"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factenvelope "github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
)

const fileFactKind = "file"

// ExtractFromEnvelopes extracts deduplicated, deterministically sorted
// provider and module declaration rows from active file facts and active
// terraform_state_provider_binding facts for one (scopeID, generationID).
func ExtractFromEnvelopes(
	scopeID string,
	generationID string,
	resolvedStateRepoID string,
	envelopes []facts.Envelope,
) ([]terraformcatalog.ProviderDeclarationRow, []terraformcatalog.ModuleDeclarationRow, error) {
	providersByKey := make(map[string]terraformcatalog.ProviderDeclarationRow)
	modulesByKey := make(map[string]terraformcatalog.ModuleDeclarationRow)

	for _, env := range envelopes {
		if env.IsTombstone {
			continue
		}
		switch env.FactKind {
		case fileFactKind:
			extractFileEnvelope(scopeID, generationID, env, providersByKey, modulesByKey)
		case cloud.TerraformStateProviderBindingFactKind:
			if err := extractStateBindingEnvelope(scopeID, generationID, resolvedStateRepoID, env, providersByKey); err != nil {
				return nil, nil, err
			}
		}
	}

	providers := sortedProviderRows(providersByKey)
	modules := sortedModuleRows(modulesByKey)
	return providers, modules, nil
}

func extractFileEnvelope(
	scopeID string,
	generationID string,
	env facts.Envelope,
	providers map[string]terraformcatalog.ProviderDeclarationRow,
	modules map[string]terraformcatalog.ModuleDeclarationRow,
) {
	parsed, ok := env.Payload["parsed_file_data"].(map[string]any)
	if !ok || len(parsed) == 0 {
		return
	}
	repoID := textutil.FirstNonEmpty(
		stringField(env.Payload, "repo_id"),
		stringField(env.Payload, "repository_id"),
	)
	if repoID == "" {
		return
	}
	relativePath := textutil.FirstNonEmpty(
		stringField(env.Payload, "relative_path"),
		stringField(env.Payload, "path"),
		stringField(parsed, "path"),
	)
	if relativePath == "" {
		return
	}

	extractLockProviders(scopeID, generationID, repoID, relativePath, parsed, providers)
	extractRequiredProviders(scopeID, generationID, repoID, relativePath, parsed, providers)
	extractProviderBlocks(scopeID, generationID, repoID, relativePath, parsed, providers)
	extractModules(scopeID, generationID, repoID, relativePath, parsed, modules)
}

func extractLockProviders(
	scopeID, generationID, repoID, relativePath string,
	parsed map[string]any,
	out map[string]terraformcatalog.ProviderDeclarationRow,
) {
	for _, item := range mapSliceField(parsed, "terraform_lock_providers") {
		rawSource := textutil.FirstNonEmpty(stringField(item, "source"), stringField(item, "name"))
		providerSource := NormalizeProviderSource(rawSource, "")
		if providerSource == "" {
			continue
		}
		providerName := ProviderLocalName(stringField(item, "name"), providerSource)
		rawVersion := strings.TrimSpace(stringField(item, "version"))
		constraints := strings.TrimSpace(stringField(item, "constraints"))
		spec := ClassifyVersion(rawVersion)
		row := terraformcatalog.ProviderDeclarationRow{
			ScopeID:        scopeID,
			GenerationID:   generationID,
			RepoID:         repoID,
			RelativePath:   relativePath,
			LineNumber:     nonNegativeIntField(item, "line_number"),
			ProviderName:   providerName,
			ProviderSource: providerSource,
			SourceKind:     terraformcatalog.ProviderSourceKindLockfile,
			RawVersion:     rawVersion,
			Constraints:    constraints,
			SpecKind:       spec.SpecKind,
			VersionMajor:   spec.Major,
			VersionMinor:   spec.Minor,
			VersionPatch:   spec.Patch,
			HashCount:      nonNegativeIntField(item, "hash_count"),
		}
		out[providerRowKey(row)] = row
	}
}

func extractRequiredProviders(
	scopeID, generationID, repoID, relativePath string,
	parsed map[string]any,
	out map[string]terraformcatalog.ProviderDeclarationRow,
) {
	for _, item := range mapSliceField(parsed, "terraform_blocks") {
		names := splitCSV(stringField(item, "required_providers"))
		sources := parseKeyValueCSV(stringField(item, "required_provider_sources"))
		versions := stringMapField(item, "required_provider_versions")
		if len(names) == 0 && len(sources) == 0 && len(versions) == 0 {
			continue
		}
		nameSet := make(map[string]struct{}, len(names)+len(sources)+len(versions))
		for _, n := range names {
			nameSet[n] = struct{}{}
		}
		for n := range sources {
			nameSet[n] = struct{}{}
		}
		for n := range versions {
			nameSet[n] = struct{}{}
		}
		lineNumber := nonNegativeIntField(item, "line_number")
		for name := range nameSet {
			providerSource := NormalizeProviderSource(sources[name], name)
			if providerSource == "" {
				continue
			}
			providerName := ProviderLocalName(name, providerSource)
			rawVersion := strings.TrimSpace(versions[name])
			spec := ClassifyVersion(rawVersion)
			row := terraformcatalog.ProviderDeclarationRow{
				ScopeID:        scopeID,
				GenerationID:   generationID,
				RepoID:         repoID,
				RelativePath:   relativePath,
				LineNumber:     lineNumber,
				ProviderName:   providerName,
				ProviderSource: providerSource,
				SourceKind:     terraformcatalog.ProviderSourceKindRequiredProviders,
				RawVersion:     rawVersion,
				Constraints:    rawVersion,
				SpecKind:       spec.SpecKind,
				VersionMajor:   spec.Major,
				VersionMinor:   spec.Minor,
				VersionPatch:   spec.Patch,
			}
			out[providerRowKey(row)] = row
		}
	}
}

func extractProviderBlocks(
	scopeID, generationID, repoID, relativePath string,
	parsed map[string]any,
	out map[string]terraformcatalog.ProviderDeclarationRow,
) {
	for _, item := range mapSliceField(parsed, "terraform_providers") {
		rawName := strings.TrimSpace(stringField(item, "name"))
		providerSource := NormalizeProviderSource(stringField(item, "source"), rawName)
		if providerSource == "" {
			continue
		}
		providerName := ProviderLocalName(rawName, providerSource)
		rawVersion := strings.TrimSpace(stringField(item, "version"))
		spec := ClassifyVersion(rawVersion)
		row := terraformcatalog.ProviderDeclarationRow{
			ScopeID:        scopeID,
			GenerationID:   generationID,
			RepoID:         repoID,
			RelativePath:   relativePath,
			LineNumber:     nonNegativeIntField(item, "line_number"),
			ProviderName:   providerName,
			ProviderSource: providerSource,
			SourceKind:     terraformcatalog.ProviderSourceKindProviderBlock,
			RawVersion:     rawVersion,
			Constraints:    rawVersion,
			SpecKind:       spec.SpecKind,
			VersionMajor:   spec.Major,
			VersionMinor:   spec.Minor,
			VersionPatch:   spec.Patch,
			ProviderAlias:  strings.TrimSpace(stringField(item, "alias")),
		}
		out[providerRowKey(row)] = row
	}
}

var moduleFixtureDirSegments = map[string]struct{}{
	"examples":     {},
	"example":      {},
	"testdata":     {},
	"fixtures":     {},
	"__fixtures__": {},
}

func isExcludedModuleFixturePath(relativePath string) bool {
	cleaned := strings.ReplaceAll(strings.TrimSpace(relativePath), "\\", "/")
	segments := strings.Split(cleaned, "/")
	if len(segments) <= 1 {
		return false
	}
	for _, segment := range segments[:len(segments)-1] {
		if _, ok := moduleFixtureDirSegments[strings.ToLower(segment)]; ok {
			return true
		}
	}
	return false
}

func extractModules(
	scopeID, generationID, repoID, relativePath string,
	parsed map[string]any,
	out map[string]terraformcatalog.ModuleDeclarationRow,
) {
	if isExcludedModuleFixturePath(relativePath) {
		return
	}
	for _, item := range mapSliceField(parsed, "terraform_modules") {
		rawSource := strings.TrimSpace(stringField(item, "source"))
		if rawSource == "" {
			continue
		}
		normalizedSource, sourceKind, gitRef := ClassifyModuleSource(rawSource)
		if normalizedSource == "" || sourceKind == "" {
			continue
		}
		cleanSource := sanitizeModuleSource(rawSource, normalizedSource, sourceKind, gitRef)
		if cleanSource == "" || placeholderPattern.MatchString(cleanSource) {
			continue
		}
		moduleName := textutil.FirstNonEmpty(strings.TrimSpace(stringField(item, "name")), normalizedSource)
		rawVersion := strings.TrimSpace(stringField(item, "version"))
		if rawVersion == "" && gitRef != "" {
			rawVersion = gitRef
		}
		if placeholderPattern.MatchString(rawVersion) {
			rawVersion = ""
		}
		spec := ClassifyVersion(rawVersion)
		row := terraformcatalog.ModuleDeclarationRow{
			ScopeID:          scopeID,
			GenerationID:     generationID,
			RepoID:           repoID,
			RelativePath:     relativePath,
			LineNumber:       nonNegativeIntField(item, "line_number"),
			ModuleName:       moduleName,
			Source:           cleanSource,
			NormalizedSource: normalizedSource,
			SourceKind:       sourceKind,
			RawVersion:       rawVersion,
			SpecKind:         spec.SpecKind,
			VersionMajor:     spec.Major,
			VersionMinor:     spec.Minor,
			VersionPatch:     spec.Patch,
		}
		out[moduleRowKey(row)] = row
	}
}

func extractStateBindingEnvelope(
	scopeID, generationID, resolvedStateRepoID string,
	env facts.Envelope,
	out map[string]terraformcatalog.ProviderDeclarationRow,
) error {
	binding, err := factschema.DecodeTerraformStateProviderBinding(factenvelope.FactSchemaFromInternal(env))
	if err != nil {
		return decode.NewFactDecodeError(factschema.FactKindTerraformStateProviderBinding, err)
	}

	rawSource := strings.TrimSpace(derefString(binding.ProviderSourceAddress))
	if rawSource == "" {
		host := strings.TrimSpace(derefString(binding.ProviderHostname))
		ns := strings.TrimSpace(derefString(binding.ProviderNamespace))
		typ := strings.TrimSpace(derefString(binding.ProviderType))
		switch {
		case host != "" && ns != "" && typ != "":
			rawSource = host + "/" + ns + "/" + typ
		case ns != "" && typ != "":
			rawSource = ns + "/" + typ
		case typ != "":
			rawSource = typ
		default:
			rawSource = strings.TrimSpace(binding.ProviderAddress)
		}
	}
	providerSource := NormalizeProviderSource(rawSource, derefString(binding.ProviderType))
	if providerSource == "" {
		return nil
	}
	providerName := ProviderLocalName(derefString(binding.ProviderType), providerSource)
	alias := strings.TrimSpace(derefString(binding.ProviderAlias))

	row := terraformcatalog.ProviderDeclarationRow{
		ScopeID:        scopeID,
		GenerationID:   generationID,
		RepoID:         strings.TrimSpace(resolvedStateRepoID),
		RelativePath:   "",
		LineNumber:     0,
		ProviderName:   providerName,
		ProviderSource: providerSource,
		SourceKind:     terraformcatalog.ProviderSourceKindAppliedState,
		RawVersion:     "",
		Constraints:    "",
		SpecKind:       terraformcatalog.SpecKindUnresolved,
		ProviderAlias:  alias,
	}
	out[providerRowKey(row)] = row
	return nil
}

func providerRowKey(row terraformcatalog.ProviderDeclarationRow) string {
	return fmt.Sprintf("%s\x00%d\x00%s\x00%s\x00%s",
		row.RelativePath, row.LineNumber, row.SourceKind, row.ProviderName, row.ProviderAlias)
}

func moduleRowKey(row terraformcatalog.ModuleDeclarationRow) string {
	return fmt.Sprintf("%s\x00%d\x00%s", row.RelativePath, row.LineNumber, row.ModuleName)
}

func sortedProviderRows(m map[string]terraformcatalog.ProviderDeclarationRow) []terraformcatalog.ProviderDeclarationRow {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]terraformcatalog.ProviderDeclarationRow, 0, len(keys))
	for _, k := range keys {
		out = append(out, m[k])
	}
	return out
}

func sortedModuleRows(m map[string]terraformcatalog.ModuleDeclarationRow) []terraformcatalog.ModuleDeclarationRow {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]terraformcatalog.ModuleDeclarationRow, 0, len(keys))
	for _, k := range keys {
		out = append(out, m[k])
	}
	return out
}

func mapSliceField(m map[string]any, key string) []map[string]any {
	raw, ok := m[key]
	if !ok || raw == nil {
		return nil
	}
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, elem := range typed {
			if row, ok := elem.(map[string]any); ok {
				out = append(out, row)
			}
		}
		return out
	default:
		return nil
	}
}

func stringMapField(m map[string]any, key string) map[string]string {
	raw, ok := m[key]
	if !ok || raw == nil {
		return nil
	}
	switch typed := raw.(type) {
	case map[string]string:
		return typed
	case map[string]any:
		out := make(map[string]string, len(typed))
		for k, v := range typed {
			if s, ok := v.(string); ok {
				k = strings.TrimSpace(k)
				s = strings.TrimSpace(s)
				if k != "" && s != "" {
					out[k] = s
				}
			}
		}
		return out
	default:
		return nil
	}
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func nonNegativeIntField(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case int:
		if v > 0 {
			return v
		}
	case int64:
		if v > 0 {
			return int(v)
		}
	case float64:
		if v > 0 {
			return int(v)
		}
	}
	return 0
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseKeyValueCSV(raw string) map[string]string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	out := make(map[string]string)
	for _, entry := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
