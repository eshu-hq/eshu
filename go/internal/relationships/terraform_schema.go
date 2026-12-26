// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	tfresource "github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource"
	"github.com/eshu-hq/eshu/go/internal/terraformschema"
)

var (
	terraformResourceBlockPattern = regexp.MustCompile(`(?is)resource\s+"([^"]+)"\s+"([^"]+)"\s*\{(.*?)\n\}`)
	terraformQuotedValuePattern   = regexp.MustCompile(`(?i)\b([A-Za-z0-9_]+)\b\s*=\s*"([^"]+)"`)
	genericTerraformResourceNames = map[string]struct{}{
		"main":    {},
		"this":    {},
		"default": {},
		"primary": {},
		"example": {},
		"test":    {},
		"temp":    {},
		"tmp":     {},
	}

	// Lock order invariant: terraformSchemaBootstrapMu -> terraformSchemaRegistryMu.
	terraformSchemaBootstrapMu     sync.Mutex
	terraformSchemaRegistryMu      sync.RWMutex
	terraformSchemaBootstrap       bool
	terraformSchemaFSRegisterCalls atomic.Int64
	terraformResourceExtractors    = map[string][]terraformResourceExtractor{}
)

type terraformResourceRelationship struct {
	EvidenceKind     EvidenceKind
	RelationshipType RelationshipType
	Confidence       float64
	Rationale        string
	CandidateName    string
	Details          map[string]any
}

type terraformResourceExtractor func(resourceType, resourceName, body string) []terraformResourceRelationship

func RegisterSchemaDrivenTerraformExtractors(schemaDir string) map[string]int {
	if schemaDir == "" {
		return map[string]int{}
	}
	info, err := os.Stat(schemaDir)
	if err != nil || !info.IsDir() {
		return map[string]int{}
	}

	terraformSchemaRegistryMu.Lock()
	defer terraformSchemaRegistryMu.Unlock()

	summary := map[string]int{}
	matches, err := filepath.Glob(filepath.Join(schemaDir, "*.json*"))
	if err != nil {
		return summary
	}
	sort.Strings(matches)

	for _, schemaPath := range matches {
		schema, err := terraformschema.LoadProviderSchema(schemaPath)
		if err != nil {
			slog.Warn("failed to load terraform provider schema",
				slog.String("schema_path", schemaPath),
				slog.Any("error", err),
			)
			continue
		}
		if schema == nil {
			continue
		}
		registerProviderSchemaLocked(schema, summary)
	}

	if len(summary) > 0 {
		terraformSchemaBootstrap = true
	}
	return summary
}

// RegisterSchemaDrivenTerraformExtractorsFromFS loads packaged Terraform
// provider schemas from fsys (such as terraformschema.EmbeddedSchemasFS()) and
// registers schema-driven extractors for any resource type not yet registered.
func RegisterSchemaDrivenTerraformExtractorsFromFS(fsys fs.FS) map[string]int {
	if fsys == nil {
		return map[string]int{}
	}
	terraformSchemaFSRegisterCalls.Add(1)
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		slog.Warn("failed to list embedded terraform provider schemas",
			slog.Any("error", err),
		)
		return map[string]int{}
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if matched, matchErr := filepath.Match("*.json*", name); matchErr == nil && matched {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	terraformSchemaRegistryMu.Lock()
	defer terraformSchemaRegistryMu.Unlock()

	summary := map[string]int{}
	for _, name := range names {
		schema, err := terraformschema.LoadProviderSchemaFromFS(fsys, name)
		if err != nil {
			slog.Warn("failed to load embedded terraform provider schema",
				slog.String("schema_name", name),
				slog.Any("error", err),
			)
			continue
		}
		if schema == nil {
			continue
		}
		registerProviderSchemaLocked(schema, summary)
	}

	if len(summary) > 0 {
		terraformSchemaBootstrap = true
	}
	return summary
}

func registerProviderSchemaLocked(schema *terraformschema.ProviderSchemaInfo, summary map[string]int) {
	providerResourceTypes := schema.ProviderResourceTypes
	if len(providerResourceTypes) == 0 && len(schema.ResourceTypes) > 0 {
		providerResourceTypes = map[string]map[string]map[string]terraformschema.AttributeSchema{
			schema.ProviderKey: schema.ResourceTypes,
		}
	}

	providerKeys := schema.ProviderKeys
	if len(providerKeys) == 0 {
		providerKeys = make([]string, 0, len(providerResourceTypes))
		for providerKey := range providerResourceTypes {
			providerKeys = append(providerKeys, providerKey)
		}
		sort.Strings(providerKeys)
	}

	for _, providerKey := range providerKeys {
		resourceTypes := providerResourceTypes[providerKey]
		if len(resourceTypes) == 0 {
			continue
		}

		registeredCount := 0
		for resourceType, attributes := range resourceTypes {
			normalized := normalizeResourceType(resourceType)
			if _, exists := terraformResourceExtractors[normalized]; exists {
				continue
			}

			identityKeys := terraformschema.InferIdentityKeys(attributes)
			category := tfresource.ClassifyResourceCategory(resourceType)
			service := tfresource.ClassifyResourceService(resourceType)
			terraformResourceExtractors[normalized] = []terraformResourceExtractor{
				makeTerraformSchemaExtractor(identityKeys, service, category),
			}
			registeredCount++
		}
		summary[filepath.Base(providerKey)] += registeredCount
	}
}

func getTerraformResourceExtractors(resourceType string) []terraformResourceExtractor {
	terraformSchemaRegistryMu.RLock()
	defer terraformSchemaRegistryMu.RUnlock()

	registered := terraformResourceExtractors[normalizeResourceType(resourceType)]
	if len(registered) == 0 {
		return nil
	}
	cloned := make([]terraformResourceExtractor, len(registered))
	copy(cloned, registered)
	return cloned
}

func ensureDefaultTerraformSchemaExtractors() {
	terraformSchemaRegistryMu.RLock()
	bootstrapped := terraformSchemaBootstrap
	terraformSchemaRegistryMu.RUnlock()
	if bootstrapped {
		return
	}

	terraformSchemaBootstrapMu.Lock()
	defer terraformSchemaBootstrapMu.Unlock()

	terraformSchemaRegistryMu.RLock()
	bootstrapped = terraformSchemaBootstrap
	terraformSchemaRegistryMu.RUnlock()
	if bootstrapped {
		return
	}

	if summary := RegisterSchemaDrivenTerraformExtractors(defaultTerraformSchemaDir()); len(summary) > 0 {
		return
	}
	RegisterSchemaDrivenTerraformExtractorsFromFS(terraformschema.EmbeddedSchemasFS())
}

func discoverTerraformSchemaEvidence(
	sourceRepoID, filePath, content string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	ensureDefaultTerraformSchemaExtractors()

	var evidence []EvidenceFact
	for _, match := range terraformResourceBlockPattern.FindAllStringSubmatch(content, -1) {
		if len(match) < 4 {
			continue
		}
		resourceType := normalizeResourceType(match[1])
		resourceName := strings.TrimSpace(match[2])
		body := match[3]

		for _, extractor := range getTerraformResourceExtractors(resourceType) {
			for _, rel := range extractor(resourceType, resourceName, body) {
				evidence = append(evidence, matchCatalog(
					sourceRepoID,
					rel.CandidateName,
					filePath,
					rel.EvidenceKind,
					rel.RelationshipType,
					rel.Confidence,
					rel.Rationale,
					"terraform-schema",
					matcher,
					seen,
					rel.Details,
				)...)
			}
		}
	}
	return evidence
}

func makeTerraformSchemaExtractor(
	identityKeys []string,
	service string,
	category string,
) terraformResourceExtractor {
	return func(resourceType, resourceName, body string) []terraformResourceRelationship {
		candidate := ""
		matchedKey := ""
		confidence := DefaultConfidenceRegistry.TerraformIdentityKeyConfidence()

		for _, key := range identityKeys {
			value := firstTerraformQuotedValue(body, key)
			if value == "" {
				continue
			}
			candidate = value
			matchedKey = key
			break
		}

		if candidate == "" {
			lowerName := strings.ToLower(strings.TrimSpace(resourceName))
			if _, generic := genericTerraformResourceNames[lowerName]; generic || lowerName == "" {
				return nil
			}
			candidate = resourceName
			matchedKey = "resource_name"
			confidence = DefaultConfidenceRegistry.TerraformResourceNameFallbackWeight()
		}

		_, suffix, ok := strings.Cut(resourceType, "_")
		if !ok || suffix == "" {
			suffix = resourceType
		}

		return []terraformResourceRelationship{
			{
				EvidenceKind:     terraformSchemaEvidenceKind(resourceType, service, suffix),
				RelationshipType: RelProvisionsDependencyFor,
				Confidence:       confidence,
				Rationale:        "Terraform " + resourceType + " provisions " + category + " infrastructure",
				CandidateName:    candidate,
				Details: map[string]any{
					"resource_type":    resourceType,
					"resource_name":    resourceName,
					"resource_service": service,
					"identity_key":     matchedKey,
					"category":         category,
					"schema_driven":    true,
				},
			},
		}
	}
}

func terraformSchemaEvidenceKind(resourceType, service, suffix string) EvidenceKind {
	if strings.HasPrefix(service, "pagerduty_") {
		return EvidenceKind("TERRAFORM_" + strings.ToUpper(normalizeResourceType(resourceType)))
	}
	return EvidenceKind("TERRAFORM_" + strings.ToUpper(suffix))
}

func defaultTerraformSchemaDir() string {
	return terraformschema.DefaultSchemaDir()
}

func normalizeResourceType(resourceType string) string {
	return strings.ToLower(strings.TrimSpace(resourceType))
}

func firstTerraformQuotedValue(content, key string) string {
	for _, match := range terraformQuotedValuePattern.FindAllStringSubmatch(content, -1) {
		if len(match) < 3 {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(match[1]), key) {
			continue
		}
		value := strings.TrimSpace(match[2])
		if value != "" {
			return value
		}
	}
	return ""
}
