// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"maps"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu-sdk/terraformschema"
)

// terraformParsedResource is the identity-relevant view of one resource block
// decoded from parsed_file_data.terraform_resources.
type terraformParsedResource struct {
	Type              string
	Name              string
	ProviderLocalName string
	Literals          map[string]string
}

// terraformProviderRequirement is one required_providers entry.
type terraformProviderRequirement struct {
	Source  string
	Version string
}

// terraformParsedFile is the identity-relevant view of one configuration file
// decoded from parsed_file_data. Schema-driven evidence reads this view only;
// core no longer parses raw HCL.
type terraformParsedFile struct {
	Resources         []terraformParsedResource
	RequiredProviders map[string]terraformProviderRequirement
	LockVersions      map[string]string
}

type terraformMajorFrom string

const (
	terraformMajorFromLock       terraformMajorFrom = "lock"
	terraformMajorFromConstraint terraformMajorFrom = "constraint"
	terraformMajorFromNone       terraformMajorFrom = "none"
)

type terraformProviderPin struct {
	Source    string
	Major     int
	MajorFrom terraformMajorFrom
}

func (f terraformParsedFile) PinFor(res terraformParsedResource) terraformProviderPin {
	local := res.ProviderLocalName
	if local == "" {
		local, _, _ = strings.Cut(res.Type, "_")
	}
	req := f.RequiredProviders[local]
	pin := terraformProviderPin{Source: strings.TrimSpace(req.Source), MajorFrom: terraformMajorFromNone}
	if pin.Source == "" {
		pin.Source = local
	}
	if version, ok := f.lockVersion(pin.Source); ok {
		if major, ok := terraformschema.ParseMajorVersion(version); ok {
			pin.Major, pin.MajorFrom = major, terraformMajorFromLock
			return pin
		}
	}
	if major, ok := terraformschema.ParseMajorVersion(req.Version); ok {
		pin.Major, pin.MajorFrom = major, terraformMajorFromConstraint
	}
	return pin
}

func (f terraformParsedFile) lockVersion(source string) (string, bool) {
	if len(f.LockVersions) == 0 {
		return "", false
	}
	want, err := terraformschema.NormalizeProviderSource(source)
	if err != nil {
		return "", false
	}
	for _, lockSource := range slices.Sorted(maps.Keys(f.LockVersions)) {
		if got, err := terraformschema.NormalizeProviderSource(lockSource); err == nil && got == want {
			return strings.TrimSpace(f.LockVersions[lockSource]), true
		}
	}
	return "", false
}

func (f *terraformParsedFile) setRequirement(local string, set func(*terraformProviderRequirement)) {
	if f.RequiredProviders == nil {
		f.RequiredProviders = map[string]terraformProviderRequirement{}
	}
	req := f.RequiredProviders[local]
	set(&req)
	f.RequiredProviders[local] = req
}

// terraformParsedFileFromParsedFileData builds a terraformParsedFile from a
// file fact's parsed_file_data buckets. ok is false when terraform_resources
// is absent.
func terraformParsedFileFromParsedFileData(parsed map[string]any) (terraformParsedFile, bool) {
	rawResources, ok := parsed["terraform_resources"]
	if !ok {
		return terraformParsedFile{}, false
	}
	var file terraformParsedFile
	for _, row := range payloadAnyMapSlice(rawResources) {
		resourceType := stringValue(row["resource_type"])
		resourceName := stringValue(row["resource_name"])
		if resourceType == "" || resourceName == "" {
			continue
		}
		file.Resources = append(file.Resources, terraformParsedResource{
			Type:              resourceType,
			Name:              resourceName,
			ProviderLocalName: stringValue(row["provider_local_name"]),
			Literals:          terraformIdentityLiterals(row["attributes"]),
		})
	}
	for _, row := range payloadAnyMapSlice(parsed["terraform_blocks"]) {
		for _, pair := range strings.Split(stringValue(row["required_provider_sources"]), ",") {
			local, source, found := strings.Cut(pair, "=")
			if local, source = strings.TrimSpace(local), strings.TrimSpace(source); found && local != "" && source != "" {
				file.setRequirement(local, func(req *terraformProviderRequirement) { req.Source = source })
			}
		}
		for local, version := range terraformStringMap(row["required_provider_versions"]) {
			file.setRequirement(local, func(req *terraformProviderRequirement) { req.Version = version })
		}
	}
	for _, row := range payloadAnyMapSlice(parsed["terraform_lock_providers"]) {
		source, version := stringValue(row["source"]), stringValue(row["version"])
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

func terraformIdentityLiterals(raw any) map[string]string {
	var literals map[string]string
	for path, value := range terraformAnyMap(raw) {
		text, ok := value.(string)
		text = strings.TrimSpace(text)
		if !ok || text == "" || !terraformIdentityPath(path) {
			continue
		}
		if literals == nil {
			literals = map[string]string{}
		}
		literals[path] = text
	}
	return literals
}

func terraformIdentityPath(path string) bool {
	if rest, nested := strings.CutPrefix(path, "metadata."); nested {
		return rest != "" && !strings.Contains(rest, ".")
	}
	return path != "" && !strings.Contains(path, ".")
}

func terraformAnyMap(raw any) map[string]any {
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

func terraformStringMap(raw any) map[string]string {
	out := map[string]string{}
	for k, v := range terraformAnyMap(raw) {
		if text := stringValue(v); strings.TrimSpace(k) != "" && text != "" {
			out[strings.TrimSpace(k)] = text
		}
	}
	return out
}

func isTerraformConfigPath(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".tf") ||
		strings.HasSuffix(lower, ".tofu") ||
		strings.HasSuffix(lower, ".tf.json") ||
		strings.HasSuffix(lower, ".tofu.json")
}
