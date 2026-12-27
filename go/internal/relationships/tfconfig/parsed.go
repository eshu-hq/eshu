// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfig

import "strings"

// FromParsedFileData builds a File from a file fact's parsed_file_data
// buckets. ok is false when the terraform_resources bucket is absent, so the
// caller knows the parser did not read this file as Terraform.
//
// It reads terraform_resources rows (resource_type, resource_name,
// provider_local_name, and the "attributes" dot-path map of literal values),
// terraform_blocks rows (required_provider_sources as a "local=source" CSV and
// required_provider_versions as a map), and terraform_lock_providers rows
// (source, version). Only literal string attributes at the top level or one
// level under metadata are kept, matching Parse, so both inputs produce the
// same File for the same source. Malformed rows are skipped.
func FromParsedFileData(parsed map[string]any) (File, bool) {
	rawResources, ok := parsed["terraform_resources"]
	if !ok {
		return File{}, false
	}
	var file File
	for _, row := range rowsOf(rawResources) {
		resourceType := stringOf(row["resource_type"])
		resourceName := stringOf(row["resource_name"])
		if resourceType == "" || resourceName == "" {
			continue
		}
		file.Resources = append(file.Resources, Resource{
			Type:              resourceType,
			Name:              resourceName,
			ProviderLocalName: stringOf(row["provider_local_name"]),
			Literals:          identityLiterals(row["attributes"]),
		})
	}
	for _, row := range rowsOf(parsed["terraform_blocks"]) {
		for _, pair := range strings.Split(stringOf(row["required_provider_sources"]), ",") {
			local, source, found := strings.Cut(pair, "=")
			if local, source = strings.TrimSpace(local), strings.TrimSpace(source); found && local != "" && source != "" {
				file.setRequirement(local, func(req *ProviderRequirement) { req.Source = source })
			}
		}
		for local, version := range stringMap(row["required_provider_versions"]) {
			file.setRequirement(local, func(req *ProviderRequirement) { req.Version = version })
		}
	}
	for _, row := range rowsOf(parsed["terraform_lock_providers"]) {
		source, version := stringOf(row["source"]), stringOf(row["version"])
		if source == "" || version == "" {
			continue
		}
		if file.LockVersions == nil {
			file.LockVersions = map[string]string{}
		}
		file.LockVersions[source] = version
	}
	return file, true
}

func (f *File) setRequirement(local string, set func(*ProviderRequirement)) {
	if f.RequiredProviders == nil {
		f.RequiredProviders = map[string]ProviderRequirement{}
	}
	req := f.RequiredProviders[local]
	set(&req)
	f.RequiredProviders[local] = req
}

func identityLiterals(raw any) map[string]string {
	var literals map[string]string
	for path, value := range anyMap(raw) {
		text, ok := value.(string)
		text = strings.TrimSpace(text)
		if !ok || text == "" || !isIdentityPath(path) {
			continue
		}
		if literals == nil {
			literals = map[string]string{}
		}
		literals[path] = text
	}
	return literals
}

// isIdentityPath keeps top-level attributes and direct metadata attributes.
func isIdentityPath(path string) bool {
	if rest, nested := strings.CutPrefix(path, "metadata."); nested {
		return rest != "" && !strings.Contains(rest, ".")
	}
	return path != "" && !strings.Contains(path, ".")
}

func rowsOf(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		rows := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if row, ok := item.(map[string]any); ok {
				rows = append(rows, row)
			}
		}
		return rows
	}
	return nil
}

func anyMap(raw any) map[string]any {
	switch typed := raw.(type) {
	case map[string]any:
		return typed
	case map[string]string:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = v
		}
		return out
	}
	return nil
}

func stringMap(raw any) map[string]string {
	out := map[string]string{}
	for k, v := range anyMap(raw) {
		if text := stringOf(v); strings.TrimSpace(k) != "" && text != "" {
			out[strings.TrimSpace(k)] = text
		}
	}
	return out
}

func stringOf(raw any) string {
	text, _ := raw.(string)
	return strings.TrimSpace(text)
}
