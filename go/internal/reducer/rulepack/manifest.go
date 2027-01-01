// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

// ManifestAPIVersion is the only manifest api_version this package accepts.
const ManifestAPIVersion = "rule-pack-manifest/v1"

// ManifestFileName is the manifest every pack directory carries beside its
// pack documents.
const ManifestFileName = "manifest.yaml"

// MaxManifestBytes and MaxPackFileBytes cap what the loaders read before any
// decode runs, so an oversized file cannot exhaust memory.
const (
	MaxManifestBytes = 1 << 20
	MaxPackFileBytes = 1 << 20
	maxManifestPacks = 256
)

// ErrManifest wraps every manifest decode or validation failure.
var ErrManifest = errors.New("rule-pack manifest")

// PropertyType names the native Neo4j value type a rule-pack manifest coerces
// a string-encoded intent property into before writing to the graph.
type PropertyType string

// Supported manifest property_types values.
const (
	PropertyTypeString     PropertyType = "string"
	PropertyTypeBool       PropertyType = "bool"
	PropertyTypeInt        PropertyType = "int"
	PropertyTypeStringList PropertyType = "string_list"
)

// Manifest lists the packs one directory (embedded or operator-supplied)
// contributes and the host-side wiring and grants each pack runs under. A pack
// document says what to correlate; the manifest says where it runs (domain,
// lane, readiness gate), what it may write (grants), and which digest the
// operator pinned.
type Manifest struct {
	APIVersion string  `yaml:"api_version"`
	Packs      []Entry `yaml:"packs"`
}

// Entry is one pack's wiring and grants.
type Entry struct {
	// File is the pack document path relative to the manifest directory.
	File string `yaml:"file"`
	// Digest pins the pack's canonical sha256 digest (pack.Pack.Digest).
	// Required for external packs; checked when set for embedded ones.
	Digest string `yaml:"digest,omitempty"`
	// Domain is the reducer domain the pack's work items drain through.
	Domain string `yaml:"domain"`
	// WorkerLane is the canonical reducer worker lane that claims Domain.
	WorkerLane string `yaml:"worker_lane"`
	// ReadinessKeyspace and ReadinessPhase name the graph-projection phase
	// that must be published before the pack runs. Both or neither. The
	// keyspace must be a declared phase.Keyspace and the phase must be
	// canonical_nodes_committed, the only phase the reducer's coarse
	// waiting-phase deferral can wake on.
	ReadinessKeyspace string `yaml:"readiness_keyspace,omitempty"`
	ReadinessPhase    string `yaml:"readiness_phase,omitempty"`
	// ReadinessEntityKeyPrefixes optionally lists one or more acceptance-unit
	// prefixes (such as "aws_resource_materialization:" and
	// "ec2_instance_node_materialization:") that must ALL be published for
	// <prefix><scope_id> before the pack runs. Requires ReadinessKeyspace and
	// ReadinessPhase. When omitted, checkReadiness checks the intent's own
	// EntityKeys via gpphase.StateForIntentValue.
	ReadinessEntityKeyPrefixes []string `yaml:"readiness_entity_key_prefixes,omitempty"`
	// ProvenancePrefix namespaces node_properties provenance so the pack never
	// touches a node's primary provenance. Required with node_properties.
	ProvenancePrefix string `yaml:"provenance_prefix,omitempty"`
	// EvidenceSource stamps every write; defaults to reducer/rule-pack/<name>.
	EvidenceSource string `yaml:"evidence_source,omitempty"`
	// Grants lists the node labels and edge types the pack may write.
	Grants Grants `yaml:"grants"`
	// Edges binds each edge output's type to its endpoint labels and keys.
	Edges map[string]EdgeBinding `yaml:"edges,omitempty"`
	// PropertyTypes optionally declares native Neo4j property types
	// ("string", "bool", "int", "string_list") keyed by graph property name.
	// Every key must name a property declared by at least one graph output;
	// values are strictly parsed at write time and fail closed on invalid text.
	PropertyTypes map[string]PropertyType `yaml:"property_types,omitempty"`
	// PublishKeyspace and PublishPhase, when set together, publish that
	// canonical-nodes phase after a successful write (including an empty
	// generation). Node-creating packs that gate a later edge slice need this.
	PublishKeyspace string `yaml:"publish_keyspace,omitempty"`
	PublishPhase    string `yaml:"publish_phase,omitempty"`
	// RetractNodes controls scope-fenced node deletion. Nil defaults to true.
	// Shared identity nodes such as CidrBlock set this false so one scope
	// cannot delete a node another scope still references.
	RetractNodes *bool `yaml:"retract_nodes,omitempty"`
}

// Grants is the closed set of graph vocabulary a pack may write.
//
// NodeLabels are the only labels a pack's node outputs may CREATE. Labels are
// labels the pack may reference: edge endpoints and node_properties targets.
// Granting a label for reference never grants creating it.
type Grants struct {
	NodeLabels []string `yaml:"node_labels,omitempty"`
	Labels     []string `yaml:"labels,omitempty"`
	EdgeTypes  []string `yaml:"edge_types,omitempty"`
}

// EdgeBinding names the endpoint node labels and identity keys of one edge
// type, which the pack document does not carry.
type EdgeBinding struct {
	SourceLabel string `yaml:"source_label"`
	SourceKey   string `yaml:"source_key"`
	TargetLabel string `yaml:"target_label"`
	TargetKey   string `yaml:"target_key"`
}

// DecodeManifest strictly parses a manifest document. Unknown fields, a second
// document, and an unsupported api_version are errors.
func DecodeManifest(data []byte) (Manifest, error) {
	if len(data) > MaxManifestBytes {
		return Manifest{}, fmt.Errorf("%w: document exceeds %d bytes", ErrManifest, MaxManifestBytes)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("%w: %w", ErrManifest, err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Manifest{}, fmt.Errorf("%w: unexpected second document", ErrManifest)
	}
	if m.APIVersion != ManifestAPIVersion {
		return Manifest{}, fmt.Errorf("%w: api_version %q, want %q", ErrManifest, m.APIVersion, ManifestAPIVersion)
	}
	if len(m.Packs) > maxManifestPacks {
		return Manifest{}, fmt.Errorf("%w: more than %d packs", ErrManifest, maxManifestPacks)
	}
	return m, nil
}
