// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

// MaxArgoCDGeneratorConfigPaths caps the compact generator_config_paths sample
// stored per (scope_id, generation_id) row in argocd_manifest_scope_index. The
// boolean has_generator_config is always exact even when a repository holds
// more matching .yaml/.yml/.json files than this cap.
const MaxArgoCDGeneratorConfigPaths = 64

// ArgoCDManifestScopeIndexEntry is one per-(scope_id, generation_id) index row.
type ArgoCDManifestScopeIndexEntry struct {
	ScopeID              string
	GenerationID         string
	HasArgoCDManifest    bool
	HasGeneratorConfig   bool
	GeneratorConfigPaths []string
}

// ArgoCDManifestScopeObserver accumulates ArgoCD manifest and generator-config
// signals over a streaming generation's accepted fact batches without retaining
// full payloads in memory.
type ArgoCDManifestScopeObserver struct {
	hasArgoCDManifest  bool
	hasGeneratorConfig bool
	configPaths        map[string]struct{}
}

// NewArgoCDManifestScopeObserver constructs a fresh streaming observer.
func NewArgoCDManifestScopeObserver() *ArgoCDManifestScopeObserver {
	return &ArgoCDManifestScopeObserver{}
}

// Observe inspects one accepted batch of facts for the generation being
// committed. Its predicates match ListArgoCDBearingPartitionsQuery and
// ListArgoCDGeneratorConfigFactRecordsQuery byte-for-byte.
func (o *ArgoCDManifestScopeObserver) Observe(batch []facts.Envelope) error {
	for _, envelope := range batch {
		bearingEligible := isArgoCDBearingFactKind(envelope.FactKind)
		configEligible := isArgoCDConfigFactKind(envelope.FactKind)
		if !bearingEligible && !configEligible {
			continue
		}
		if bearingEligible && !o.hasArgoCDManifest {
			bearing, err := envelopeMatchesArgoCDBearing(envelope.Payload)
			if err != nil {
				return fmt.Errorf("classify argocd bearing for fact %s: %w", envelope.FactID, err)
			}
			if bearing {
				o.hasArgoCDManifest = true
			}
		}
		if configEligible {
			if cfgPath := argoCDGeneratorConfigPath(envelope.Payload); isArgoCDGeneratorConfigPath(cfgPath) {
				o.hasGeneratorConfig = true
				if o.configPaths == nil {
					o.configPaths = make(map[string]struct{})
				}
				if len(o.configPaths) < MaxArgoCDGeneratorConfigPaths {
					o.configPaths[cfgPath] = struct{}{}
				}
			}
		}
	}
	return nil
}

// Entry materializes the compact index row for (scopeID, generationID).
func (o *ArgoCDManifestScopeObserver) Entry(scopeID, generationID string) ArgoCDManifestScopeIndexEntry {
	var paths []string
	if len(o.configPaths) > 0 {
		paths = make([]string, 0, len(o.configPaths))
		for p := range o.configPaths {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		if len(paths) > MaxArgoCDGeneratorConfigPaths {
			paths = paths[:MaxArgoCDGeneratorConfigPaths]
		}
	}
	return ArgoCDManifestScopeIndexEntry{
		ScopeID:              scopeID,
		GenerationID:         generationID,
		HasArgoCDManifest:    o.hasArgoCDManifest,
		HasGeneratorConfig:   o.hasGeneratorConfig,
		GeneratorConfigPaths: paths,
	}
}

func isArgoCDBearingFactKind(kind string) bool {
	return kind == "content" || kind == "file" || kind == "gcp_cloud_relationship"
}

func isArgoCDConfigFactKind(kind string) bool {
	return kind == "content" || kind == "file"
}

func envelopeMatchesArgoCDBearing(payload map[string]any) (bool, error) {
	if len(payload) == 0 {
		return false, nil
	}
	if strings.EqualFold(payloadScalarText(payload["artifact_type"]), "argocd") {
		return true, nil
	}
	if parsed, ok := payload["parsed_file_data"].(map[string]any); ok {
		if isNonEmptySlice(parsed["argocd_applicationsets"]) || isNonEmptySlice(parsed["argocd_applications"]) {
			return true, nil
		}
	}
	payloadJSON, err := payloadstore.MarshalPayload(payload)
	if err != nil {
		return false, err
	}
	return strings.Contains(strings.ToLower(string(payloadJSON)), "argoproj.io"), nil
}

func isNonEmptySlice(value any) bool {
	if value == nil {
		return false
	}
	if items, ok := value.([]any); ok {
		return len(items) > 0
	}
	rv := reflect.ValueOf(value)
	return rv.Kind() == reflect.Slice && rv.Len() > 0
}

func payloadScalarText(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

// argoCDGeneratorConfigPath mirrors SQL
// COALESCE(payload->>'content_path', payload->>'relative_path', ”).
func argoCDGeneratorConfigPath(payload map[string]any) string {
	if raw, ok := payload["content_path"]; ok && raw != nil {
		return payloadScalarText(raw)
	}
	if raw, ok := payload["relative_path"]; ok && raw != nil {
		return payloadScalarText(raw)
	}
	return ""
}

func isArgoCDGeneratorConfigPath(p string) bool {
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".yaml") ||
		strings.HasSuffix(lower, ".yml") ||
		strings.HasSuffix(lower, ".json")
}
