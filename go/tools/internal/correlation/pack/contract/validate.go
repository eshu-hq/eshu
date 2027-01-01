// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
)

// Violation describes one static contract failure in a correlation-pack/v1
// pack. Every violation identifies the pack path, location inside the pack,
// category, and actionable detail.
type Violation struct {
	PackPath string
	Location string
	Kind     string
	FactKind string
	Message  string
}

func (v Violation) String() string {
	return fmt.Sprintf("%s (%s) [%s]: %s", v.PackPath, v.Location, v.Kind, v.Message)
}

// FactKindInfo holds the subset of fact-kind-registry metadata needed to
// statically validate a correlation-pack/v1 pack's inputs and truth ceiling.
type FactKindInfo struct {
	Kind            string
	FamilyID        string
	SchemaVersion   string
	AdmissionExempt bool
	TruthProfile    facts.FactKindTruthProfile
	PayloadSchema   string
}

// ValidateOptions configures ValidatePacks.
type ValidateOptions struct {
	// FactKinds maps wire fact_kind -> FactKindInfo. Required.
	FactKinds map[string]FactKindInfo
	// SchemaDir is the directory containing eshu-sdk/factschema JSON Schema
	// files (<kind>.v1.schema.json). When non-empty, payload field path
	// validation runs against these schemas.
	SchemaDir string
}

// RegistryFromFacts builds a FactKindInfo map from the compiled generated
// facts.FactKindRegistry().
func RegistryFromFacts() map[string]FactKindInfo {
	entries := facts.FactKindRegistry()
	out := make(map[string]FactKindInfo, len(entries))
	for _, entry := range entries {
		out[entry.Kind] = FactKindInfo{
			Kind:            entry.Kind,
			SchemaVersion:   entry.SchemaVersion,
			AdmissionExempt: entry.AdmissionExempt,
			TruthProfile:    entry.TruthProfile,
			PayloadSchema:   entry.PayloadSchema,
		}
	}
	return out
}

type registryYAMLDoc struct {
	Families map[string]registryYAMLFamily `yaml:"families"`
}

type registryYAMLFamily struct {
	SchemaVersion          string            `yaml:"schema_version"`
	SchemaVersionOverrides map[string]string `yaml:"schema_version_overrides"`
	AdmissionExempt        bool              `yaml:"admission_exempt"`
	TruthProfile           string            `yaml:"truth_profile"`
	PayloadSchema          string            `yaml:"payload_schema"`
	PayloadSchemaOverrides map[string]string `yaml:"payload_schema_overrides"`
	Kinds                  []string          `yaml:"kinds"`
}

// LoadRegistryYAML parses specs/fact-kind-registry.v1.yaml into a FactKindInfo
// lookup map. Callers that validate against a temporary or updated spec file
// use this instead of the compiled-in RegistryFromFacts.
func LoadRegistryYAML(path string) (map[string]FactKindInfo, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- caller-configured registry spec path.
	if err != nil {
		return nil, fmt.Errorf("packcontract: read registry %s: %w", path, err)
	}
	var doc registryYAMLDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("packcontract: parse registry %s: %w", path, err)
	}
	out := make(map[string]FactKindInfo)
	for famID, fam := range doc.Families {
		for _, kind := range fam.Kinds {
			version := fam.SchemaVersion
			if override := strings.TrimSpace(fam.SchemaVersionOverrides[kind]); override != "" {
				version = override
			}
			schema := fam.PayloadSchema
			if override := strings.TrimSpace(fam.PayloadSchemaOverrides[kind]); override != "" {
				schema = override
			}
			out[kind] = FactKindInfo{
				Kind:            kind,
				FamilyID:        famID,
				SchemaVersion:   strings.TrimSpace(version),
				AdmissionExempt: fam.AdmissionExempt,
				TruthProfile:    facts.FactKindTruthProfile(strings.TrimSpace(fam.TruthProfile)),
				PayloadSchema:   strings.TrimSpace(schema),
			}
		}
	}
	return out, nil
}

// ValidatePacks runs every static contract check across packs:
//  1. Fact-kind registry membership and schema_version compatibility
//  2. Graph label registration, exact complete identity-key-group match,
//     edge-type registration, and truth-ceiling compliance against input
//     truth_profile rules
//  3. JSON Schema payload field path resolution (when opts.SchemaDir is set)
func ValidatePacks(packs []DiscoveredPack, opts ValidateOptions) ([]Violation, error) {
	var violations []Violation
	var loader *schemaLoader
	if strings.TrimSpace(opts.SchemaDir) != "" {
		loader = newSchemaLoader(opts.SchemaDir)
	}
	for _, dp := range packs {
		violations = append(violations, validateRegistryAndTruth(dp, opts.FactKinds)...)
		violations = append(violations, validateGraphOutputs(dp)...)
		if loader != nil {
			violations = append(violations, validatePackPayloadPaths(dp, opts.FactKinds, loader)...)
		}
	}
	sort.Slice(violations, func(i, j int) bool {
		a, b := violations[i], violations[j]
		if a.PackPath != b.PackPath {
			return a.PackPath < b.PackPath
		}
		if a.Location != b.Location {
			return a.Location < b.Location
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Message < b.Message
	})
	return violations, nil
}

func validateRegistryAndTruth(dp DiscoveredPack, factKinds map[string]FactKindInfo) []Violation {
	var out []Violation
	p := dp.Pack.Normalized()

	maxAllowedTruth := pack.CoreTruthCeiling
	limitingInput := ""
	limitingProfile := facts.FactKindTruthProfile("")

	for _, in := range p.Inputs {
		loc := fmt.Sprintf("inputs.%s", in.Name)
		info, ok := factKinds[in.FactKind]
		if !ok {
			out = append(out, Violation{
				PackPath: dp.RelPath,
				Location: loc,
				Kind:     "unknown_fact_kind",
				FactKind: in.FactKind,
				Message:  fmt.Sprintf("input %q references unknown fact_kind %q not registered in fact-kind-registry", in.Name, in.FactKind),
			})
			continue
		}
		if v := checkInputSchemaVersion(dp.RelPath, loc, in, info); v != nil {
			out = append(out, *v)
		}
		ceiling, err := maxTruthForProfile(info.TruthProfile)
		if err != nil {
			out = append(out, Violation{
				PackPath: dp.RelPath,
				Location: loc,
				Kind:     "truth_profile",
				FactKind: in.FactKind,
				Message:  fmt.Sprintf("input %q (%s): %v", in.Name, in.FactKind, err),
			})
			continue
		}
		if next := pack.WeakerOf(maxAllowedTruth, ceiling); next != maxAllowedTruth {
			maxAllowedTruth = next
			limitingInput = in.FactKind
			limitingProfile = info.TruthProfile
		}
	}

	if p.TruthCeiling.Rank() > maxAllowedTruth.Rank() {
		out = append(out, Violation{
			PackPath: dp.RelPath,
			Location: "truth_ceiling",
			Kind:     "truth_ceiling",
			FactKind: limitingInput,
			Message: fmt.Sprintf("pack truth_ceiling %q exceeds maximum %q allowed by input %q (truth_profile %q)",
				p.TruthCeiling, maxAllowedTruth, limitingInput, limitingProfile),
		})
	}
	for _, o := range p.Outputs {
		eff := o.TruthLevel
		if eff == "" {
			eff = p.TruthCeiling
		}
		if eff.Rank() > maxAllowedTruth.Rank() {
			out = append(out, Violation{
				PackPath: dp.RelPath,
				Location: fmt.Sprintf("outputs.%s", o.Name),
				Kind:     "truth_ceiling",
				FactKind: limitingInput,
				Message: fmt.Sprintf("output %q truth_level %q exceeds maximum %q allowed by input %q (truth_profile %q)",
					o.Name, eff, maxAllowedTruth, limitingInput, limitingProfile),
			})
		}
	}
	return out
}

// checkInputSchemaVersion enforces schema_version compatibility using the same
// rules as facts.ClassifySchemaVersion: admission-exempt kinds cannot pin a
// schema_version; versioned kinds must match major and stay at or below the
// registered supported version.
func checkInputSchemaVersion(packPath, loc string, in pack.Input, info FactKindInfo) *Violation {
	candidate := strings.TrimSpace(in.SchemaVersion)
	if candidate == "" {
		return nil
	}
	if info.AdmissionExempt {
		return &Violation{
			PackPath: packPath,
			Location: loc,
			Kind:     "incompatible_schema_version",
			FactKind: in.FactKind,
			Message:  fmt.Sprintf("input %q references admission-exempt fact_kind %q and must not declare schema_version %q", in.Name, in.FactKind, candidate),
		}
	}
	if !facts.IsCanonicalSchemaVersion(candidate) {
		return &Violation{
			PackPath: packPath,
			Location: loc,
			Kind:     "incompatible_schema_version",
			FactKind: in.FactKind,
			Message:  fmt.Sprintf("input %q schema_version %q is not canonical MAJOR.MINOR.PATCH", in.Name, candidate),
		}
	}
	supported := strings.TrimSpace(info.SchemaVersion)
	if supported == "" || !facts.IsCanonicalSchemaVersion(supported) {
		return &Violation{
			PackPath: packPath,
			Location: loc,
			Kind:     "incompatible_schema_version",
			FactKind: in.FactKind,
			Message:  fmt.Sprintf("input %q references fact_kind %q which has no valid registered schema_version (%q)", in.Name, in.FactKind, supported),
		}
	}
	if candidate == supported {
		return nil
	}
	gotV := "v" + candidate
	wantV := "v" + supported
	if semver.Major(gotV) != semver.Major(wantV) {
		return &Violation{
			PackPath: packPath,
			Location: loc,
			Kind:     "incompatible_schema_version",
			FactKind: in.FactKind,
			Message:  fmt.Sprintf("input %q fact_kind %q schema_version %q has incompatible major version; registry supports %q", in.Name, in.FactKind, candidate, supported),
		}
	}
	if semver.Compare(gotV, wantV) > 0 {
		return &Violation{
			PackPath: packPath,
			Location: loc,
			Kind:     "incompatible_schema_version",
			FactKind: in.FactKind,
			Message:  fmt.Sprintf("input %q fact_kind %q schema_version %q exceeds registered supported version %q", in.Name, in.FactKind, candidate, supported),
		}
	}
	return nil
}

// maxTruthForProfile maps a fact kind's registered truth_profile to the
// strongest TruthLevel any declarative correlation pack consuming it may emit.
// Core caps every pack at pack.CoreTruthCeiling ("derived"); optional_semantic
// inputs are non-authoritative heuristic/LLM observations and cap output truth
// at "partial".
func maxTruthForProfile(profile facts.FactKindTruthProfile) (pack.TruthLevel, error) {
	switch profile {
	case facts.FactKindTruthDeterministic, facts.FactKindTruthProviderGated, facts.FactKindTruthFixtureGated:
		return pack.CoreTruthCeiling, nil
	case facts.FactKindTruthOptionalSemantic:
		return pack.TruthLevelPartial, nil
	default:
		return "", fmt.Errorf("unsupported truth_profile %q", profile)
	}
}

func validateGraphOutputs(dp DiscoveredPack) []Violation {
	var out []Violation
	for _, o := range dp.Pack.Outputs {
		loc := fmt.Sprintf("outputs.%s", o.Name)
		switch o.Kind {
		case pack.OutputNode:
			if !graph.IsRegisteredLabel(o.Label) {
				out = append(out, Violation{
					PackPath: dp.RelPath,
					Location: loc,
					Kind:     "unregistered_node_label",
					Message:  fmt.Sprintf("node output %q label %q is not registered in graph.IsRegisteredLabel", o.Name, o.Label),
				})
				continue
			}
			keys := o.IdentityKeys
			if len(keys) == 0 {
				keys = []string{"uid"}
			}
			if err := validateExactIdentityKeyGroup(o.Label, keys); err != nil {
				out = append(out, Violation{
					PackPath: dp.RelPath,
					Location: loc,
					Kind:     "invalid_identity_keys",
					Message:  fmt.Sprintf("node output %q: %v", o.Name, err),
				})
			}
		case pack.OutputNodeProperties:
			if o.Label == "" {
				continue
			}
			if !graph.IsRegisteredLabel(o.Label) {
				out = append(out, Violation{
					PackPath: dp.RelPath,
					Location: loc,
					Kind:     "unregistered_node_label",
					Message:  fmt.Sprintf("node_properties output %q label %q is not registered in graph.IsRegisteredLabel", o.Name, o.Label),
				})
				continue
			}
			keys := o.IdentityKeys
			if len(keys) == 0 {
				keys = []string{"uid"}
			}
			if err := validateExactIdentityKeyGroup(o.Label, keys); err != nil {
				out = append(out, Violation{
					PackPath: dp.RelPath,
					Location: loc,
					Kind:     "invalid_identity_keys",
					Message:  fmt.Sprintf("node_properties output %q: %v", o.Name, err),
				})
			}
		case pack.OutputEdge:
			if !edgetype.IsRegistered(o.Label) {
				out = append(out, Violation{
					PackPath: dp.RelPath,
					Location: loc,
					Kind:     "unregistered_edge_type",
					Message:  fmt.Sprintf("edge output %q type %q is not registered in edgetype.IsRegistered", o.Name, o.Label),
				})
			}
		case pack.OutputFinding:
			// Findings are read-model records, not graph labels or edge types.
		}
	}
	return out
}

// validateExactIdentityKeyGroup verifies that keys matches ONE complete
// uniqueness/node-key/uid-lookup group returned by
// graph.IdentityKeyGroupsForLabel(label) (order-insensitive, exact set
// equality — never a partial subset or cross-group combination).
func validateExactIdentityKeyGroup(label string, keys []string) error {
	groups, ok := graph.IdentityKeyGroupsForLabel(label)
	if !ok || len(groups) == 0 {
		return fmt.Errorf("label %q has no registered identity key groups", label)
	}
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if _, dup := seen[k]; dup {
			return fmt.Errorf("label %q has duplicate identity key %q", label, k)
		}
		seen[k] = struct{}{}
	}
	for _, group := range groups {
		if len(group) != len(seen) {
			continue
		}
		matched := true
		for _, prop := range group {
			if _, present := seen[prop]; !present {
				matched = false
				break
			}
		}
		if matched {
			return nil
		}
	}
	return fmt.Errorf("identity keys %v do not match any complete registered key group for label %q (valid groups: %v)", keys, label, groups)
}
