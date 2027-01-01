// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// Source says where a compiled pack came from.
type Source string

// Pack sources.
const (
	SourceEmbedded Source = "embedded"
	SourceExternal Source = "external"
)

// Compile errors. Match with errors.Is.
var (
	// ErrDigestMismatch means the pack's canonical digest differs from its pin.
	ErrDigestMismatch = errors.New("rule-pack digest mismatch")
	// ErrDigestRequired means an external pack carries no digest pin.
	ErrDigestRequired = errors.New("rule-pack digest pin required")
	// ErrGrant means the pack writes a label, edge, or property the manifest
	// does not grant.
	ErrGrant = errors.New("rule-pack grant violation")
)

// legacyBareStubLabels is the closed allow-list of labels whose retired Tier-1
// writer MERGEd nodes without any provenance (both evidence_source and
// rule_pack NULL). Bare-NULL/NULL stub adoption is strictly restricted to this
// allow-list and never granted to RuntimeDeclaration, ExternalPrincipal, or
// other labels.
var legacyBareStubLabels = []string{"CodeownerTeam"}

// CompiledPack is a validated pack bound to its manifest wiring. The handler
// executes it; the registry derives its domain, lane, and readiness gate from
// it. Construct one only with Compile.
type CompiledPack struct {
	Pack                       pack.Pack
	Digest                     string
	Source                     Source
	Domain                     reducercontract.Domain
	WorkerLane                 string
	ReadinessKeyspace          phase.Keyspace
	ReadinessPhase             phase.Phase
	ReadinessEntityKeyPrefixes []string
	ProvenancePrefix           string
	EvidenceSource             string
	Edges                      map[string]EdgeBinding
	PropertyTypes              map[string]PropertyType
	PublishKeyspace            phase.Keyspace
	PublishPhase               phase.Phase
	RetractNodes               bool
	DeltaRetraction            *DeltaRetraction
	AdoptLegacyOwner           bool
	AdoptUnownedStubLabels     []string
	RequireEdgeEndpoints       bool
}

// Compile validates a decoded pack against its manifest entry and returns the
// executable form. It fails closed on a digest mismatch (or a missing pin for an
// external pack), an unknown worker lane, readiness keyspace or phase, a
// malformed provenance prefix, and any output
// label, edge type, endpoint, or property the entry does not grant or the graph
// schema does not register.
func Compile(p pack.Pack, e Entry, src Source) (CompiledPack, error) {
	digest, err := p.Digest()
	if err != nil {
		return CompiledPack{}, err
	}
	switch {
	case e.Digest != "" && e.Digest != digest:
		return CompiledPack{}, fmt.Errorf("%w: pack %q is %s, pinned %s", ErrDigestMismatch, p.Metadata.Name, digest, e.Digest)
	case e.Digest == "" && src == SourceExternal:
		return CompiledPack{}, fmt.Errorf("%w: pack %q", ErrDigestRequired, p.Metadata.Name)
	}
	if strings.TrimSpace(e.Domain) == "" {
		return CompiledPack{}, fmt.Errorf("%w: pack %q has no domain", ErrManifest, p.Metadata.Name)
	}
	if !contractdomain.IsCanonicalWorkerLane(e.WorkerLane) {
		return CompiledPack{}, fmt.Errorf("%w: pack %q names unknown worker_lane %q", ErrManifest, p.Metadata.Name, e.WorkerLane)
	}
	if (e.ReadinessKeyspace == "") != (e.ReadinessPhase == "") {
		return CompiledPack{}, fmt.Errorf("%w: pack %q must set readiness_keyspace and readiness_phase together", ErrManifest, p.Metadata.Name)
	}
	if e.ReadinessKeyspace != "" && !phase.Keyspace(e.ReadinessKeyspace).Valid() {
		return CompiledPack{}, fmt.Errorf("%w: pack %q readiness_keyspace %q is not a declared keyspace", ErrManifest, p.Metadata.Name, e.ReadinessKeyspace)
	}
	// The reducer defers a not-ready rule-pack intent through the coarse
	// waiting-phase claim, which wakes when canonical_nodes_committed is
	// published. Any other phase would retry on that wake before its own phase
	// exists, so only canonical_nodes_committed is accepted.
	if e.ReadinessPhase != "" && phase.Phase(e.ReadinessPhase) != phase.PhaseCanonicalNodesCommitted {
		return CompiledPack{}, fmt.Errorf("%w: pack %q readiness_phase %q is unsupported; only %q is", ErrManifest, p.Metadata.Name, e.ReadinessPhase, phase.PhaseCanonicalNodesCommitted)
	}
	if (e.PublishKeyspace == "") != (e.PublishPhase == "") {
		return CompiledPack{}, fmt.Errorf("%w: pack %q must set publish_keyspace and publish_phase together", ErrManifest, p.Metadata.Name)
	}
	if e.PublishKeyspace != "" && !phase.Keyspace(e.PublishKeyspace).Valid() {
		return CompiledPack{}, fmt.Errorf("%w: pack %q publish_keyspace %q is not a declared keyspace", ErrManifest, p.Metadata.Name, e.PublishKeyspace)
	}
	if e.PublishPhase != "" && phase.Phase(e.PublishPhase) != phase.PhaseCanonicalNodesCommitted {
		return CompiledPack{}, fmt.Errorf("%w: pack %q publish_phase %q is unsupported; only %q is", ErrManifest, p.Metadata.Name, e.PublishPhase, phase.PhaseCanonicalNodesCommitted)
	}
	var prefixes []string
	if len(e.ReadinessEntityKeyPrefixes) > 0 {
		if e.ReadinessPhase == "" {
			return CompiledPack{}, fmt.Errorf("%w: pack %q readiness_entity_key_prefixes requires readiness_keyspace and readiness_phase", ErrManifest, p.Metadata.Name)
		}
		prefixes = make([]string, 0, len(e.ReadinessEntityKeyPrefixes))
		for _, raw := range e.ReadinessEntityKeyPrefixes {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				return CompiledPack{}, fmt.Errorf("%w: pack %q readiness_entity_key_prefixes must not contain blank entries", ErrManifest, p.Metadata.Name)
			}
			if !slices.Contains(prefixes, trimmed) {
				prefixes = append(prefixes, trimmed)
			}
		}
	}
	if e.AdoptLegacyOwner && src != SourceEmbedded {
		return CompiledPack{}, fmt.Errorf("%w: pack %q adopt_legacy_owner is only permitted for embedded packs", ErrGrant, p.Metadata.Name)
	}
	var stubLabels []string
	if len(e.AdoptUnownedStubLabels) > 0 {
		if src != SourceEmbedded {
			return CompiledPack{}, fmt.Errorf("%w: pack %q adopt_unowned_stub_labels is only permitted for embedded packs", ErrGrant, p.Metadata.Name)
		}
		if !e.AdoptLegacyOwner {
			return CompiledPack{}, fmt.Errorf("%w: pack %q adopt_unowned_stub_labels requires adopt_legacy_owner: true", ErrManifest, p.Metadata.Name)
		}
		stubLabels = make([]string, 0, len(e.AdoptUnownedStubLabels))
		for _, raw := range e.AdoptUnownedStubLabels {
			label := strings.TrimSpace(raw)
			if label == "" {
				return CompiledPack{}, fmt.Errorf("%w: pack %q adopt_unowned_stub_labels must not contain blank entries", ErrManifest, p.Metadata.Name)
			}
			if !slices.Contains(e.Grants.NodeLabels, label) {
				return CompiledPack{}, fmt.Errorf("%w: pack %q adopt_unowned_stub_labels label %q must be granted in node_labels", ErrGrant, p.Metadata.Name, label)
			}
			if !slices.Contains(legacyBareStubLabels, label) {
				return CompiledPack{}, fmt.Errorf("%w: pack %q adopt_unowned_stub_labels label %q is not an eligible retired bare-MERGE stub label", ErrGrant, p.Metadata.Name, label)
			}
			if !slices.Contains(stubLabels, label) {
				stubLabels = append(stubLabels, label)
			}
		}
	}
	cp := CompiledPack{
		Pack: p.Normalized(), Digest: digest, Source: src,
		Domain: reducercontract.Domain(e.Domain), WorkerLane: e.WorkerLane,
		ReadinessKeyspace: phase.Keyspace(e.ReadinessKeyspace), ReadinessPhase: phase.Phase(e.ReadinessPhase),
		ReadinessEntityKeyPrefixes: prefixes,
		ProvenancePrefix:           strings.TrimSpace(e.ProvenancePrefix),
		EvidenceSource:             strings.TrimSpace(e.EvidenceSource), Edges: e.Edges,
		PublishKeyspace:        phase.Keyspace(e.PublishKeyspace),
		PublishPhase:           phase.Phase(e.PublishPhase),
		RetractNodes:           e.RetractNodes == nil || *e.RetractNodes,
		AdoptLegacyOwner:       e.AdoptLegacyOwner,
		AdoptUnownedStubLabels: stubLabels,
		RequireEdgeEndpoints:   e.RequireEdgeEndpoints,
	}
	if cp.EvidenceSource == "" {
		cp.EvidenceSource = "reducer/rule-pack/" + p.Metadata.Name
	}
	if cp.ProvenancePrefix != "" {
		if err := generic.ValidateProvenancePrefix(cp.ProvenancePrefix); err != nil {
			return CompiledPack{}, fmt.Errorf("%w: pack %q: %w", ErrGrant, p.Metadata.Name, err)
		}
	}
	if err := checkGrants(cp.Pack, e, cp.ProvenancePrefix); err != nil {
		return CompiledPack{}, err
	}
	if err := validatePropertyTypes(cp.Pack, e.PropertyTypes); err != nil {
		return CompiledPack{}, err
	}
	if len(e.PropertyTypes) > 0 {
		cp.PropertyTypes = maps.Clone(e.PropertyTypes)
	}
	if e.DeltaRetraction != nil {
		dr, err := validateDeltaRetraction(p.Metadata.Name, *e.DeltaRetraction)
		if err != nil {
			return CompiledPack{}, err
		}
		cp.DeltaRetraction = &dr
	}
	if hasKind(cp.Pack, pack.OutputNodeProperties) && cp.ProvenancePrefix == "" {
		return CompiledPack{}, fmt.Errorf("%w: pack %q writes node_properties and needs a provenance_prefix", ErrGrant, p.Metadata.Name)
	}
	if cp.RequireEdgeEndpoints && !hasKind(cp.Pack, pack.OutputEdge) {
		return CompiledPack{}, fmt.Errorf("%w: pack %q require_edge_endpoints requires at least one edge output", ErrManifest, p.Metadata.Name)
	}
	return cp, nil
}

func hasKind(p pack.Pack, kind pack.OutputKind) bool {
	for _, o := range p.Outputs {
		if o.Kind == kind {
			return true
		}
	}
	return false
}

func checkGrants(p pack.Pack, e Entry, prefix string) error {
	referenced := func(label string) bool {
		return slices.Contains(e.Grants.Labels, label) || slices.Contains(e.Grants.NodeLabels, label)
	}
	seen := map[string]pack.Output{}
	for _, o := range p.Outputs {
		key := string(o.Kind) + "\x00" + o.Label
		if prev, dup := seen[key]; dup {
			if !slices.Equal(prev.IdentityKeys, o.IdentityKeys) {
				return fmt.Errorf("%w: outputs %q and %q share kind and label with different identity keys", ErrGrant, prev.Name, o.Name)
			}
			if !slices.Equal(prev.EdgeIdentityKeys, o.EdgeIdentityKeys) {
				return fmt.Errorf("%w: outputs %q and %q share kind and label with different edge identity keys", ErrGrant, prev.Name, o.Name)
			}
		}
		seen[key] = o
		if o.Kind != pack.OutputFinding {
			if err := checkOutputProperties(o, prefix); err != nil {
				return err
			}
		}
		switch o.Kind {
		case pack.OutputNode:
			if !slices.Contains(e.Grants.NodeLabels, o.Label) {
				return fmt.Errorf("%w: output %q creates label %q which the manifest does not grant in node_labels", ErrGrant, o.Name, o.Label)
			}
			if err := generic.ValidateIdentityKeys(o.Label, identityKeys(o)); err != nil {
				return fmt.Errorf("%w: output %q: %w", ErrGrant, o.Name, err)
			}
		case pack.OutputNodeProperties:
			if !referenced(o.Label) {
				return fmt.Errorf("%w: output %q writes label %q which the manifest does not grant", ErrGrant, o.Name, o.Label)
			}
			keys := identityKeys(o)
			if err := generic.ValidateIdentityKeys(o.Label, keys); err != nil {
				return fmt.Errorf("%w: output %q: %w", ErrGrant, o.Name, err)
			}
			if len(keys) > 1 {
				for _, k := range keys {
					if _, ok := o.Properties[k]; !ok {
						return fmt.Errorf("%w: output %q composite identity key %q must be set in properties", ErrGrant, o.Name, k)
					}
				}
			}
			propNames := slices.Collect(maps.Keys(o.Properties))
			propNames = append(propNames, slices.Collect(maps.Keys(o.OptionalProperties))...)
			if !slices.ContainsFunc(propNames, func(k string) bool { return !slices.Contains(keys, k) }) {
				return fmt.Errorf("%w: output %q node_properties must set at least one property beyond its identity keys", ErrGrant, o.Name)
			}
		case pack.OutputEdge:
			if !edgetype.IsRegistered(o.Label) || !slices.Contains(e.Grants.EdgeTypes, o.Label) {
				return fmt.Errorf("%w: output %q writes edge type %q which is unregistered or not granted", ErrGrant, o.Name, o.Label)
			}
			b, ok := e.Edges[o.Label]
			if !ok {
				return fmt.Errorf("%w: output %q has no edges binding for %q", ErrGrant, o.Name, o.Label)
			}
			if !referenced(b.SourceLabel) || !referenced(b.TargetLabel) {
				return fmt.Errorf("%w: edge %q endpoint labels must be granted", ErrGrant, o.Label)
			}
			if b.PreserveForeignTargetOwner && !slices.Contains(e.Grants.NodeLabels, b.TargetLabel) {
				return fmt.Errorf("%w: edge %q preserve_foreign_target_owner requires target label %q to be granted in node_labels", ErrGrant, o.Label, b.TargetLabel)
			}
			if (b.SourceKey != "") == (len(b.SourceKeys) > 0) {
				return fmt.Errorf("%w: edge %q must set exactly one of source_key or source_keys", ErrGrant, o.Label)
			}
			if (b.TargetKey != "") == (len(b.TargetKeys) > 0) {
				return fmt.Errorf("%w: edge %q must set exactly one of target_key or target_keys", ErrGrant, o.Label)
			}
			srcKeys := b.SourceIdentityKeys()
			tgtKeys := b.TargetIdentityKeys()
			if err := generic.ValidateIdentityKeys(b.SourceLabel, srcKeys); err != nil {
				return fmt.Errorf("%w: edge %q source: %w", ErrGrant, o.Label, err)
			}
			if err := generic.ValidateIdentityKeys(b.TargetLabel, tgtKeys); err != nil {
				return fmt.Errorf("%w: edge %q target: %w", ErrGrant, o.Label, err)
			}
			if len(o.FromKeys) > 0 {
				if !keyMapMatches(o.FromKeys, srcKeys) {
					return fmt.Errorf("%w: output %q from_keys must match edge %q source keys %v", ErrGrant, o.Name, o.Label, srcKeys)
				}
			} else if len(srcKeys) != 1 {
				return fmt.Errorf("%w: output %q uses single from but edge %q declares composite source_keys %v", ErrGrant, o.Name, o.Label, srcKeys)
			}
			if len(o.ToKeys) > 0 {
				if !keyMapMatches(o.ToKeys, tgtKeys) {
					return fmt.Errorf("%w: output %q to_keys must match edge %q target keys %v", ErrGrant, o.Name, o.Label, tgtKeys)
				}
			} else if len(tgtKeys) != 1 {
				return fmt.Errorf("%w: output %q uses single to but edge %q declares composite target_keys %v", ErrGrant, o.Name, o.Label, tgtKeys)
			}
		case pack.OutputFinding:
			// Findings are admission-only and write nothing to the graph.
		}
	}
	return nil
}

// identityKeys returns the output's identity keys, defaulting to ["uid"].
func identityKeys(o pack.Output) []string {
	if len(o.IdentityKeys) == 0 {
		return []string{"uid"}
	}
	return o.IdentityKeys
}

// checkOutputProperties validates every property name a graph output writes:
// a valid identifier that neither is nor prefixes onto the standardized
// provenance names the writers stamp themselves.
func checkOutputProperties(o pack.Output, prefix string) error {
	for _, props := range []map[string]pack.Expr{o.Properties, o.OptionalProperties} {
		for name := range props {
			if err := generic.ValidatePropertyName(name); err != nil {
				return fmt.Errorf("%w: output %q property: %w", ErrGrant, o.Name, err)
			}
			if generic.IsProvenanceProperty(name) {
				return fmt.Errorf("%w: output %q property %q is a standardized provenance key", ErrGrant, o.Name, name)
			}
			if prefix != "" && generic.IsProvenanceProperty(strings.TrimPrefix(name, prefix)) && strings.HasPrefix(name, prefix) {
				return fmt.Errorf("%w: output %q property %q collides with the prefixed provenance key", ErrGrant, o.Name, name)
			}
		}
	}
	return nil
}

func validatePropertyTypes(p pack.Pack, types map[string]PropertyType) error {
	if len(types) == 0 {
		return nil
	}
	declared := map[string]struct{}{}
	for _, o := range p.Outputs {
		if o.Kind == pack.OutputFinding {
			continue
		}
		for name := range o.Properties {
			declared[name] = struct{}{}
		}
		for name := range o.OptionalProperties {
			declared[name] = struct{}{}
		}
		for name := range o.FromKeys {
			declared[name] = struct{}{}
		}
		for name := range o.ToKeys {
			declared[name] = struct{}{}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(types)) {
		typ := types[name]
		switch typ {
		case PropertyTypeString, PropertyTypeBool, PropertyTypeInt, PropertyTypeStringList:
		default:
			return fmt.Errorf("%w: pack %q property_types[%q] has unsupported type %q", ErrManifest, p.Metadata.Name, name, typ)
		}
		if _, ok := declared[name]; !ok {
			return fmt.Errorf("%w: pack %q property_types[%q] is not declared in any graph output", ErrManifest, p.Metadata.Name, name)
		}
	}
	return nil
}
