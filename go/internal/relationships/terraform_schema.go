// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	tfresource "github.com/eshu-hq/eshu-sdk/parsercontract/terraform/resource"
	"github.com/eshu-hq/eshu-sdk/terraformschema"

	"github.com/eshu-hq/eshu/go/internal/relationships/tfconfig"
)

var genericTerraformResourceNames = map[string]struct{}{
	"main":    {},
	"this":    {},
	"default": {},
	"primary": {},
	"example": {},
	"test":    {},
	"temp":    {},
	"tmp":     {},
}

// TerraformSchemaStats tallies schema-driven Terraform resource lookups in one
// discovery pass. Exact, UnionFallback, and NotFound count resources by
// terraformschema.ResolutionMode; LoadFailures counts files skipped because the
// provider schema registry failed to load; ParseErrors counts raw Terraform or
// OpenTofu configuration files that did not parse.
type TerraformSchemaStats struct {
	Exact         int
	UnionFallback int
	NotFound      int
	LoadFailures  int
	ParseErrors   int
}

// terraformSchemaLoad is one registry load outcome, cached for the process.
// resolved memoizes found Registry.Resolve results by terraformSchemaKey, so a
// resource type repeated across files is deep-copied out of the registry once
// per load. Not-found results are not stored: their keys come from arbitrary
// configuration text and would grow the memo without bound. Stored values are
// shared between callers and must be treated as read-only.
type terraformSchemaLoad struct {
	registry *terraformschema.Registry
	err      error
	resolved sync.Map // terraformSchemaKey -> terraformschema.ResolvedSchema
}

// terraformSchemaKey is one Registry.Resolve argument tuple.
type terraformSchemaKey struct {
	source       string
	major        int
	resourceType string
}

// resolve is Registry.Resolve with found results memoized for this load.
func (l *terraformSchemaLoad) resolve(source string, major int, resourceType string) (terraformschema.ResolvedSchema, error) {
	key := terraformSchemaKey{source: source, major: major, resourceType: resourceType}
	if cached, ok := l.resolved.Load(key); ok {
		return cached.(terraformschema.ResolvedSchema), nil
	}
	resolved, err := l.registry.Resolve(source, major, resourceType)
	if err != nil {
		return resolved, fmt.Errorf("resolve terraform schema %q for %q major %d: %w", resourceType, source, major, err)
	}
	if resolved.Mode != terraformschema.ResolutionNotFound {
		l.resolved.Store(key, resolved)
	}
	return resolved, nil
}

var (
	terraformSchemaCache     atomic.Pointer[terraformSchemaLoad]
	terraformSchemaLoadMu    sync.Mutex
	terraformSchemaLoadCount atomic.Int64
)

// terraformSchemaRegistry returns the process-wide provider schema registry.
// With ESHU_TERRAFORM_SCHEMA_DIR unset it is the embedded
// eshu-sdk/terraformschema bundle set. With the variable set it is loaded from
// that directory only, and a load error is returned (and logged once at ERROR)
// rather than replaced by the embedded bundles: an operator override that does
// not load must not silently produce answers from a different schema set.
func terraformSchemaRegistry() (*terraformSchemaLoad, error) {
	if load := terraformSchemaCache.Load(); load != nil {
		return load, load.err
	}
	terraformSchemaLoadMu.Lock()
	defer terraformSchemaLoadMu.Unlock()
	if load := terraformSchemaCache.Load(); load != nil {
		return load, load.err
	}
	terraformSchemaLoadCount.Add(1)
	dir := strings.TrimSpace(os.Getenv(terraformschema.SchemaDirEnv))
	load := &terraformSchemaLoad{}
	if dir == "" {
		load.registry, load.err = terraformschema.Default()
		if load.err != nil {
			load.err = fmt.Errorf("load embedded terraform provider schemas: %w", load.err)
		}
	} else {
		load.registry, load.err = terraformschema.LoadFromDir(dir)
		if load.err != nil {
			load.err = fmt.Errorf("load terraform provider schemas from %s=%q: %w", terraformschema.SchemaDirEnv, dir, load.err)
		}
	}
	if load.err != nil {
		load.registry = nil
		slog.Error("terraform provider schema registry failed to load; schema-driven Terraform evidence is disabled",
			slog.String("schema_dir", dir),
			slog.Any("error", load.err),
		)
	}
	terraformSchemaCache.Store(load)
	return load, load.err
}

// discoverRawTerraformSchemaEvidence parses a raw content fact's Terraform or
// OpenTofu configuration with hcl/v2 and emits schema-driven evidence. Files
// that are not .tf, .tofu, .tf.json, or .tofu.json are skipped.
func discoverRawTerraformSchemaEvidence(
	sourceRepoID, filePath, content string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) []EvidenceFact {
	if !tfconfig.IsConfigPath(filePath) || strings.TrimSpace(content) == "" {
		return nil
	}
	file, err := tfconfig.Parse(filePath, []byte(content))
	if err != nil {
		stats.TerraformSchema.ParseErrors++
		slog.Warn("skipping terraform configuration that does not parse",
			slog.String("path", filePath),
			slog.Any("error", err),
		)
		return nil
	}
	return discoverTerraformSchemaEvidence(sourceRepoID, filePath, file, matcher, seen, stats)
}

// discoverStructuredTerraformSchemaEvidence emits schema-driven evidence from
// a file fact's parsed_file_data terraform_resources bucket. It reports false
// when the bucket is absent, so the caller can still read raw content.
func discoverStructuredTerraformSchemaEvidence(
	sourceRepoID, filePath string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) ([]EvidenceFact, bool) {
	file, ok := tfconfig.FromParsedFileData(parsedFileData)
	if !ok {
		return nil, false
	}
	return discoverTerraformSchemaEvidence(sourceRepoID, filePath, file, matcher, seen, stats), true
}

// discoverTerraformSchemaEvidence is the one decision path both inputs share,
// so a file fact and a content fact for the same source agree on every fact.
func discoverTerraformSchemaEvidence(
	sourceRepoID, filePath string,
	file tfconfig.File,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) []EvidenceFact {
	if len(file.Resources) == 0 {
		return nil
	}
	load, err := terraformSchemaRegistry()
	if err != nil {
		stats.TerraformSchema.LoadFailures++
		return nil
	}

	var evidence []EvidenceFact
	for _, res := range file.Resources {
		resolved, ok := resolveTerraformResourceSchema(load, file, res)
		switch resolved.Mode {
		case terraformschema.ResolutionExact:
			stats.TerraformSchema.Exact++
		case terraformschema.ResolutionUnionFallback:
			stats.TerraformSchema.UnionFallback++
		default:
			stats.TerraformSchema.NotFound++
		}
		if !ok {
			continue
		}
		rel, ok := terraformSchemaRelationship(res, resolved)
		if !ok {
			continue
		}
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
	return evidence
}

// resolveTerraformResourceSchema looks a resource up by (provider source,
// major, type). A bare implied provider that several bundled namespaces share
// falls back to the registry's deterministic all-provider scan.
func resolveTerraformResourceSchema(
	load *terraformSchemaLoad,
	file tfconfig.File,
	res tfconfig.Resource,
) (terraformschema.ResolvedSchema, bool) {
	resourceType := normalizeResourceType(res.Type)
	pin := file.PinFor(res)
	resolved, err := load.resolve(pin.Source, pin.Major, resourceType)
	if errors.Is(err, terraformschema.ErrAmbiguousProviderSource) {
		resolved, err = load.resolve("", 0, resourceType)
	}
	if err != nil {
		return terraformschema.ResolvedSchema{Mode: terraformschema.ResolutionNotFound}, false
	}
	return resolved, resolved.Mode != terraformschema.ResolutionNotFound
}

type terraformResourceRelationship struct {
	EvidenceKind     EvidenceKind
	RelationshipType RelationshipType
	Confidence       float64
	Rationale        string
	CandidateName    string
	Details          map[string]any
}

// terraformSchemaRelationship picks the candidate name: the first identity key
// with a literal value (top level, then metadata), else a non-generic resource
// name. Sensitive and write-only attributes are never identity keys.
func terraformSchemaRelationship(
	res tfconfig.Resource,
	resolved terraformschema.ResolvedSchema,
) (terraformResourceRelationship, bool) {
	resourceType := normalizeResourceType(res.Type)
	redacted := make(map[string]struct{}, len(resolved.SensitivePaths)+len(resolved.WriteOnlyPaths))
	for _, path := range append(append([]string(nil), resolved.SensitivePaths...), resolved.WriteOnlyPaths...) {
		redacted[path] = struct{}{}
	}

	candidate, matchedKey := "", ""
	confidence := DefaultConfidenceRegistry.TerraformIdentityKeyConfidence()
	for _, key := range resolved.IdentityKeys {
		if isRedactedTerraformKey(key, resolved, redacted) {
			continue
		}
		value := res.Literals[key]
		if value == "" {
			value = res.Literals["metadata."+key]
		}
		if value != "" {
			candidate, matchedKey = value, key
			break
		}
	}
	if candidate == "" {
		lowerName := strings.ToLower(strings.TrimSpace(res.Name))
		if _, generic := genericTerraformResourceNames[lowerName]; generic || lowerName == "" {
			return terraformResourceRelationship{}, false
		}
		candidate, matchedKey = res.Name, "resource_name"
		confidence = DefaultConfidenceRegistry.TerraformResourceNameFallbackWeight()
	}

	service := tfresource.ClassifyResourceService(resourceType)
	category := tfresource.ClassifyResourceCategory(resourceType)
	_, suffix, ok := strings.Cut(resourceType, "_")
	if !ok || suffix == "" {
		suffix = resourceType
	}
	return terraformResourceRelationship{
		EvidenceKind:     terraformSchemaEvidenceKind(resourceType, service, suffix),
		RelationshipType: RelProvisionsDependencyFor,
		Confidence:       confidence,
		Rationale:        "Terraform " + resourceType + " provisions " + category + " infrastructure",
		CandidateName:    candidate,
		Details: map[string]any{
			"resource_type":          resourceType,
			"resource_name":          res.Name,
			"resource_service":       service,
			"identity_key":           matchedKey,
			"category":               category,
			"schema_driven":          true,
			"schema_resolution_mode": string(resolved.Mode),
			"schema_provider_source": resolved.ProviderSource,
			"schema_bundle_versions": strings.Join(resolved.MatchedVersions, ","),
		},
	}, true
}

// isRedactedTerraformKey guards the caller side of the identity contract:
// terraformschema.InferIdentityKeys already drops sensitive and write-only
// attributes, and this check keeps a future registry change from leaking one.
func isRedactedTerraformKey(key string, resolved terraformschema.ResolvedSchema, redacted map[string]struct{}) bool {
	if attr, ok := resolved.Attributes[key]; ok &&
		(attr.Sensitive || attr.WriteOnly || attr.ContainsSensitive || attr.ContainsWriteOnly) {
		return true
	}
	_, top := redacted[key]
	_, nested := redacted["metadata."+key]
	return top || nested
}

func terraformSchemaEvidenceKind(resourceType, service, suffix string) EvidenceKind {
	if strings.HasPrefix(service, "pagerduty_") {
		return EvidenceKind("TERRAFORM_" + strings.ToUpper(normalizeResourceType(resourceType)))
	}
	return EvidenceKind("TERRAFORM_" + strings.ToUpper(suffix))
}

func normalizeResourceType(resourceType string) string {
	return strings.ToLower(strings.TrimSpace(resourceType))
}
