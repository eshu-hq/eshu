// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// MaxArgoCDGeneratorConfigPaths caps the compact generator_config_paths sample
// stored per (scope_id, generation_id) row in argocd_manifest_scope_index. The
// boolean has_generator_config is always exact even when a repository holds
// more matching .yaml/.yml/.json files than this cap.
const MaxArgoCDGeneratorConfigPaths = 64

const (
	argoProjNeedle = "argoproj.io"
	argoProjDotIdx = 8 // index of '.' in "argoproj.io"
)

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
	return mapContainsArgoProjIO(payload)
}

func mapContainsArgoProjIO(m map[string]any) (bool, error) {
	for k, v := range m {
		if containsArgoProjIO(k) {
			return true, nil
		}
		matched, err := valueContainsArgoProjIO(v)
		if err != nil {
			return false, err
		}
		if matched {
			return true, nil
		}
	}
	return false, nil
}

func valueContainsArgoProjIO(value any) (bool, error) {
	switch v := value.(type) {
	case nil, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64, uintptr,
		float32, float64, json.Number:
		return false, nil
	case string:
		return containsArgoProjIO(v), nil
	case []string:
		for _, item := range v {
			if containsArgoProjIO(item) {
				return true, nil
			}
		}
		return false, nil
	case map[string]any:
		return mapContainsArgoProjIO(v)
	case map[string]string:
		for k, val := range v {
			if containsArgoProjIO(k) || containsArgoProjIO(val) {
				return true, nil
			}
		}
		return false, nil
	case []any:
		for _, item := range v {
			matched, err := valueContainsArgoProjIO(item)
			if err != nil {
				return false, err
			}
			if matched {
				return true, nil
			}
		}
		return false, nil
	case []map[string]any:
		for _, item := range v {
			matched, err := mapContainsArgoProjIO(item)
			if err != nil {
				return false, err
			}
			if matched {
				return true, nil
			}
		}
		return false, nil
	case json.RawMessage:
		return containsArgoProjIOBytes(v), nil
	case []byte:
		// encoding/json encodes []byte as base64 ([A-Za-z0-9+/=]), which can
		// never contain '.' and therefore never contains "argoproj.io".
		return false, nil
	default:
		// Rare custom structs or json.Marshaler values fall back to standard
		// JSON serialization so predicate parity with SQL lower(payload::text)
		// holds for every valid payload type.
		raw, err := json.Marshal(v)
		if err != nil {
			return false, err
		}
		return containsArgoProjIOBytes(raw), nil
	}
}

func containsArgoProjIO(s string) bool {
	n := len(s)
	if n < len(argoProjNeedle) {
		return false
	}
	offset := argoProjDotIdx
	limit := n - (len(argoProjNeedle) - argoProjDotIdx - 1)
	for offset < limit {
		idx := strings.IndexByte(s[offset:limit], '.')
		if idx < 0 {
			return false
		}
		dotPos := offset + idx
		start := dotPos - argoProjDotIdx
		if equalFoldASCII(s[start:start+len(argoProjNeedle)], argoProjNeedle) {
			return true
		}
		offset = dotPos + 1
	}
	return false
}

func containsArgoProjIOBytes(b []byte) bool {
	n := len(b)
	if n < len(argoProjNeedle) {
		return false
	}
	offset := argoProjDotIdx
	limit := n - (len(argoProjNeedle) - argoProjDotIdx - 1)
	for offset < limit {
		idx := bytes.IndexByte(b[offset:limit], '.')
		if idx < 0 {
			return false
		}
		dotPos := offset + idx
		start := dotPos - argoProjDotIdx
		if equalFoldASCIIBytes(b[start:start+len(argoProjNeedle)], argoProjNeedle) {
			return true
		}
		offset = dotPos + 1
	}
	return false
}

func equalFoldASCII(a, lowerNeedle string) bool {
	for i := 0; i < len(lowerNeedle); i++ {
		c := a[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerNeedle[i] {
			return false
		}
	}
	return true
}

func equalFoldASCIIBytes(a []byte, lowerNeedle string) bool {
	for i := 0; i < len(lowerNeedle); i++ {
		c := a[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerNeedle[i] {
			return false
		}
	}
	return true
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
	return hasASCIIFoldSuffix(p, ".yaml") ||
		hasASCIIFoldSuffix(p, ".yml") ||
		hasASCIIFoldSuffix(p, ".json")
}

func hasASCIIFoldSuffix(s, lowerSuffix string) bool {
	if len(s) < len(lowerSuffix) {
		return false
	}
	return equalFoldASCII(s[len(s)-len(lowerSuffix):], lowerSuffix)
}
