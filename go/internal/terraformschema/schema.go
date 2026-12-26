// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraformschema

import (
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

var (
	nestedIdentityBlocks = []string{"metadata"}
	identityKeyPatterns  = []string{
		"name",
		"function_name",
		"bucket",
		"family",
		"queue_name",
		"topic_name",
		"cluster_identifier",
		"cluster_id",
		"cluster_name",
		"replication_group_id",
		"domain_name",
		"broker_name",
		"table_name",
		"repository_name",
		"project_name",
		"pipeline_name",
		"app_name",
		"service_name",
		"rule_name",
		"db_name",
		"creation_token",
		"instance_id",
	}
)

type AttributeSchema struct {
	Type any `json:"type"`
}

type blockTypeSchema struct {
	Block schemaBlock `json:"block"`
}

type schemaBlock struct {
	Attributes map[string]AttributeSchema `json:"attributes"`
	BlockTypes map[string]blockTypeSchema `json:"block_types"`
}

type resourceSchema struct {
	Block schemaBlock `json:"block"`
}

type providerSchema struct {
	ResourceSchemas map[string]resourceSchema `json:"resource_schemas"`
}

type schemaDocument struct {
	FormatVersion   string                    `json:"format_version"`
	ProviderSchemas map[string]providerSchema `json:"provider_schemas"`
}

type ProviderSchemaInfo struct {
	ProviderKey           string
	ProviderName          string
	ProviderKeys          []string
	FormatVersion         string
	ResourceTypes         map[string]map[string]AttributeSchema
	ProviderResourceTypes map[string]map[string]map[string]AttributeSchema
}

func (p *ProviderSchemaInfo) ResourceCount() int {
	if p == nil {
		return 0
	}
	return len(p.ResourceTypes)
}

// LoadProviderSchema reads and normalizes one Terraform provider schema file
// from disk. It returns (nil, nil) when schemaPath does not exist or contains
// no provider schemas, and returns a wrapped error when the file cannot be
// stat'd, opened, decompressed, or decoded.
func LoadProviderSchema(schemaPath string) (*ProviderSchemaInfo, error) {
	if _, err := os.Stat(schemaPath); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("stat schema %q: %w", schemaPath, err)
	}

	raw, err := readSchemaDocument(schemaPath)
	if err != nil {
		return nil, fmt.Errorf("read schema %q: %w", schemaPath, err)
	}
	return buildProviderSchemaInfo(raw), nil
}

// LoadProviderSchemaFromFS reads and normalizes one Terraform provider schema
// from fsys. It returns (nil, nil) when name does not exist in fsys or contains
// no provider schemas, and returns a wrapped error when fsys is nil or the
// entry cannot be opened, decompressed, or decoded.
func LoadProviderSchemaFromFS(fsys fs.FS, name string) (*ProviderSchemaInfo, error) {
	if fsys == nil {
		return nil, fmt.Errorf("open schema %q: nil filesystem", name)
	}
	file, err := fsys.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open schema %q: %w", name, err)
	}
	defer func() {
		_ = file.Close()
	}()

	raw, err := decodeSchemaDocument(file, name)
	if err != nil {
		return nil, fmt.Errorf("read schema %q: %w", name, err)
	}
	return buildProviderSchemaInfo(raw), nil
}

func buildProviderSchemaInfo(raw *schemaDocument) *ProviderSchemaInfo {
	if raw == nil || len(raw.ProviderSchemas) == 0 {
		return nil
	}

	providerKeys := make([]string, 0, len(raw.ProviderSchemas))
	for providerKey := range raw.ProviderSchemas {
		providerKeys = append(providerKeys, providerKey)
	}
	sort.Strings(providerKeys)
	providerResourceTypes := make(map[string]map[string]map[string]AttributeSchema, len(providerKeys))
	resourceTypes := make(map[string]map[string]AttributeSchema)
	for _, providerKey := range providerKeys {
		providerData := raw.ProviderSchemas[providerKey]
		providerResources := make(map[string]map[string]AttributeSchema, len(providerData.ResourceSchemas))
		for resourceType, schema := range providerData.ResourceSchemas {
			attrs := copyAttributeMap(schema.Block.Attributes)
			for _, nestedKey := range nestedIdentityBlocks {
				nested, ok := schema.Block.BlockTypes[nestedKey]
				if !ok {
					continue
				}
				for attrName, attrDef := range nested.Block.Attributes {
					if _, exists := attrs[attrName]; !exists {
						attrs[attrName] = attrDef
					}
				}
			}
			providerResources[resourceType] = attrs
			resourceTypes[resourceType] = copyAttributeMap(attrs)
		}
		providerResourceTypes[providerKey] = providerResources
	}

	return &ProviderSchemaInfo{
		ProviderKey:           providerKeys[0],
		ProviderName:          filepath.Base(providerKeys[0]),
		ProviderKeys:          providerKeys,
		FormatVersion:         valueOrDefault(raw.FormatVersion, "unknown"),
		ResourceTypes:         resourceTypes,
		ProviderResourceTypes: providerResourceTypes,
	}
}

func InferIdentityKeys(attributes map[string]AttributeSchema) []string {
	for _, pattern := range identityKeyPatterns {
		attr, ok := attributes[pattern]
		if ok && isStringAttribute(attr) {
			return []string{pattern}
		}
	}

	fallback := make([]string, 0)
	keys := make([]string, 0, len(attributes))
	for key := range attributes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, attrName := range keys {
		if !isStringAttribute(attributes[attrName]) {
			continue
		}
		if strings.HasSuffix(attrName, "_name") || strings.HasSuffix(attrName, "_identifier") {
			fallback = append(fallback, attrName)
		}
	}
	return fallback
}

// ClassifyResourceCategory returns a broad infrastructure category for a
// Terraform provider resource or data-source type.
func ClassifyResourceCategory(resourceType string) string {
	normalized := strings.ToLower(strings.TrimSpace(resourceType))
	if classification, ok := resourceClassifications[normalized]; ok {
		return classification.category
	}

	servicePart := terraformResourceServicePart(normalized)
	if servicePart == "" {
		return "infrastructure"
	}

	if service := ClassifyResourceService(normalized); service != "" {
		if category, ok := serviceCategories[service]; ok {
			return category
		}
	}
	return "infrastructure"
}

// ClassifyResourceService returns the provider service family for a Terraform
// resource type, using the longest known category prefix when one exists.
func ClassifyResourceService(resourceType string) string {
	normalized := strings.ToLower(strings.TrimSpace(resourceType))
	if classification, ok := resourceClassifications[normalized]; ok {
		return classification.service
	}

	servicePart := terraformResourceServicePart(normalized)
	if servicePart == "" {
		return ""
	}
	tokens := strings.Split(servicePart, "_")
	for length := len(tokens); length > 0; length-- {
		prefix := strings.Join(tokens[:length], "_")
		if _, ok := serviceCategories[prefix]; ok {
			return prefix
		}
	}
	return tokens[0]
}

// terraformResourceServicePart strips the provider prefix from a Terraform type
// such as aws_rds_cluster so service-prefix matching can stay provider-neutral.
func terraformResourceServicePart(resourceType string) string {
	_, servicePart, ok := strings.Cut(strings.TrimSpace(resourceType), "_")
	if !ok || servicePart == "" {
		return ""
	}
	return servicePart
}

func readSchemaDocument(schemaPath string) (*schemaDocument, error) {
	file, err := os.Open(schemaPath) // #nosec G304 -- reads a bundled Terraform provider schema file at a path constructed by the program from known schema directories
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = file.Close()
	}()

	return decodeSchemaDocument(file, schemaPath)
}

func decodeSchemaDocument(reader io.Reader, name string) (*schemaDocument, error) {
	if strings.HasSuffix(name, ".gz") {
		gzipReader, gzipErr := gzip.NewReader(reader)
		if gzipErr != nil {
			return nil, fmt.Errorf("decompress gzip schema: %w", gzipErr)
		}
		defer func() {
			_ = gzipReader.Close()
		}()
		reader = gzipReader
	}

	decoder := json.NewDecoder(reader)
	var doc schemaDocument
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode schema json: %w", err)
	}
	return &doc, nil
}

func copyAttributeMap(attrs map[string]AttributeSchema) map[string]AttributeSchema {
	if len(attrs) == 0 {
		return map[string]AttributeSchema{}
	}
	return maps.Clone(attrs)
}

func isStringAttribute(attr AttributeSchema) bool {
	typeName, ok := attr.Type.(string)
	return ok && typeName == "string"
}

func valueOrDefault(value string, fallback string) string {
	return cmp.Or(value, fallback)
}
