// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
)

// graphPack is the pilot pack plus a node, a node_properties, and a finding
// output, each emitted by the pilot's derive rule.
func graphPack(t *testing.T) pack.Pack {
	t.Helper()
	p, _ := pilotPack(t)
	p.Outputs = append(p.Outputs,
		pack.Output{
			Name: "bucket-node", Kind: pack.OutputNode, Label: "CloudResource",
			ID:         &pack.Expr{Ref: "right.attributes.arn"},
			Properties: map[string]pack.Expr{"name": {Ref: "right.attributes.name"}},
			TruthLevel: pack.TruthLevelDerived,
		},
		pack.Output{
			Name: "bucket-props", Kind: pack.OutputNodeProperties, Label: "CloudResource",
			ID:         &pack.Expr{Ref: "left.attributes.arn"},
			Properties: map[string]pack.Expr{"log_target": {Ref: "right.attributes.name"}},
			TruthLevel: pack.TruthLevelDerived,
		},
		pack.Output{
			Name: "bucket-finding", Kind: pack.OutputFinding, Label: "s3_logging_finding",
			ID:         &pack.Expr{StableID: &pack.StableID{Namespace: "s3_logging_finding", Parts: []pack.Expr{{Ref: "left.attributes.arn"}}}},
			Properties: map[string]pack.Expr{"bucket_arn": {Ref: "left.attributes.arn"}},
			TruthLevel: pack.TruthLevelDerived,
		},
	)
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindDerive {
			p.Rules[i].Emit = append(p.Rules[i].Emit, "bucket-node", "bucket-props", "bucket-finding")
		}
	}
	return p
}

func graphEntry() Entry {
	e := pilotEntry()
	e.Grants.NodeLabels = []string{"CloudResource"}
	e.ProvenancePrefix = "rp_"
	return e
}

func TestCompileSeparatesNodeCreationFromReferenceLabels(t *testing.T) {
	t.Parallel()
	p := graphPack(t)

	if _, err := Compile(p, graphEntry(), SourceEmbedded); err != nil {
		t.Fatalf("Compile with node_labels: %v", err)
	}

	// labels names a label an edge endpoint or node_properties may reference;
	// it must never let an output node create that label.
	e := graphEntry()
	e.Grants.NodeLabels = nil
	if _, err := Compile(p, e, SourceEmbedded); !errors.Is(err, ErrGrant) {
		t.Fatalf("node output on a labels-only label: err = %v, want ErrGrant", err)
	}

	// node_properties and edge endpoints stay satisfied by labels alone.
	props, _ := pilotPack(t)
	props.Outputs = append(props.Outputs, pack.Output{
		Name: "bucket-props", Kind: pack.OutputNodeProperties, Label: "CloudResource",
		ID:         &pack.Expr{Ref: "left.attributes.arn"},
		Properties: map[string]pack.Expr{"log_target": {Ref: "right.attributes.name"}},
	})
	for i := range props.Rules {
		if props.Rules[i].Kind == pack.RuleKindDerive {
			props.Rules[i].Emit = append(props.Rules[i].Emit, "bucket-props")
		}
	}
	if _, err := Compile(props, graphEntry(), SourceEmbedded); err != nil {
		t.Fatalf("node_properties on a labels-granted label: %v", err)
	}
	onlyNodeLabels := graphEntry()
	onlyNodeLabels.Grants.Labels = nil
	if _, err := Compile(props, onlyNodeLabels, SourceEmbedded); err != nil {
		t.Fatalf("node_labels must also satisfy references: %v", err)
	}
}

func TestCompileValidatesReadinessKeyspaceAndPhase(t *testing.T) {
	t.Parallel()
	p, _ := pilotPack(t)
	cases := map[string]struct{ keyspace, phase string }{
		"keyspace typo":             {"cloud_resource_uidd", "canonical_nodes_committed"},
		"non-first phase":           {"cloud_resource_uid", "deployment_mapping"},
		"semantic phase":            {"cloud_resource_uid", "semantic_nodes_committed"},
		"known phase, unknown keys": {"nope", "canonical_nodes_committed"},
	}
	for name, tc := range cases {
		e := pilotEntry()
		e.ReadinessKeyspace, e.ReadinessPhase = tc.keyspace, tc.phase
		if _, err := Compile(p, e, SourceEmbedded); !errors.Is(err, ErrManifest) {
			t.Errorf("%s: err = %v, want ErrManifest", name, err)
		}
	}
	if _, err := Compile(p, pilotEntry(), SourceEmbedded); err != nil {
		t.Fatalf("canonical_nodes_committed on a declared keyspace: %v", err)
	}
}

func TestCompileValidatesProvenancePrefixAndOutputProperties(t *testing.T) {
	t.Parallel()
	p := graphPack(t)
	for _, prefix := range []string{"bad-prefix", "123_", "has space_"} {
		e := graphEntry()
		e.ProvenancePrefix = prefix
		if _, err := Compile(p, e, SourceEmbedded); !errors.Is(err, ErrGrant) {
			t.Errorf("prefix %q: err = %v, want ErrGrant", prefix, err)
		}
	}

	for name, prop := range map[string]string{
		"invalid name":        "bad-name",
		"primary provenance":  "scope_id",
		"prefixed provenance": "rp_scope_id",
	} {
		for _, target := range []string{"bucket-node", "bucket-props", "logs-to-edge"} {
			q := graphPack(t)
			for i := range q.Outputs {
				if q.Outputs[i].Name == target {
					props := map[string]pack.Expr{prop: {Ref: "left.attributes.arn"}}
					q.Outputs[i].Properties = props
				}
			}
			if _, err := Compile(q, graphEntry(), SourceEmbedded); !errors.Is(err, ErrGrant) {
				t.Errorf("%s on %s: err = %v, want ErrGrant", name, target, err)
			}
		}
	}
}

// TestCompileRejectsNodePropertiesWithOnlyIdentityKeys proves a node_properties
// output that sets nothing but its identity keys fails at Compile, not at
// runtime after the identity keys are stripped to an empty write.
func TestCompileRejectsNodePropertiesWithOnlyIdentityKeys(t *testing.T) {
	t.Parallel()
	p, _ := pilotPack(t)
	ref := pack.Expr{Ref: "left.attributes.arn"}
	p.Outputs = append(p.Outputs, pack.Output{
		Name: "fn-props", Kind: pack.OutputNodeProperties, Label: "Function",
		IdentityKeys: []string{"name", "path", "line_number"}, ID: &ref,
		Properties: map[string]pack.Expr{"name": ref, "path": ref, "line_number": ref},
	})
	for i := range p.Rules {
		if p.Rules[i].Kind == pack.RuleKindDerive {
			p.Rules[i].Emit = append(p.Rules[i].Emit, "fn-props")
		}
	}
	e := pilotEntry()
	e.Grants.Labels = append(e.Grants.Labels, "Function")
	e.ProvenancePrefix = "rp_"
	if _, err := Compile(p, e, SourceEmbedded); !errors.Is(err, ErrGrant) {
		t.Fatalf("identity-only node_properties: err = %v, want ErrGrant", err)
	}
}
