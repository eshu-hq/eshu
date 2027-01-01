// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

func TestCompileReadinessEntityKeyPrefixesAndOptionalProperties(t *testing.T) {
	t.Parallel()

	p, _ := pilotPack(t)
	e := pilotEntry()
	e.ReadinessKeyspace = ""
	e.ReadinessPhase = ""
	e.ReadinessEntityKeyPrefixes = []string{"aws_resource_materialization:"}
	if _, err := Compile(p, e, SourceEmbedded); !errors.Is(err, ErrManifest) {
		t.Fatalf("prefixes without readiness phase: err = %v, want ErrManifest", err)
	}

	e = pilotEntry()
	e.ReadinessEntityKeyPrefixes = []string{"  "}
	if _, err := Compile(p, e, SourceEmbedded); !errors.Is(err, ErrManifest) {
		t.Fatalf("blank prefix: err = %v, want ErrManifest", err)
	}

	e = pilotEntry()
	e.ReadinessEntityKeyPrefixes = []string{"aws_resource_materialization:", "ec2_instance_node_materialization:", "aws_resource_materialization:"}
	cp, err := Compile(p, e, SourceEmbedded)
	if err != nil {
		t.Fatalf("valid prefixes: %v", err)
	}
	want := []string{"aws_resource_materialization:", "ec2_instance_node_materialization:"}
	if !slices.Equal(cp.ReadinessEntityKeyPrefixes, want) {
		t.Fatalf("prefixes = %v, want %v", cp.ReadinessEntityKeyPrefixes, want)
	}

	// Optional property colliding with standardized provenance key fails closed.
	p2, _ := pilotPack(t)
	p2.Outputs[0].OptionalProperties = map[string]pack.Expr{"rule_pack": {Ref: "left.id"}}
	if _, err := Compile(p2, pilotEntry(), SourceEmbedded); !errors.Is(err, ErrGrant) {
		t.Fatalf("optional provenance key: err = %v, want ErrGrant", err)
	}
}

func TestHandlerDualKeyReadinessGate(t *testing.T) {
	t.Parallel()

	p, _ := pilotPack(t)
	e := pilotEntry()
	e.ReadinessEntityKeyPrefixes = []string{"aws_resource_materialization:", "ec2_instance_node_materialization:"}
	cp, err := Compile(p, e, SourceEmbedded)
	if err != nil {
		t.Fatal(err)
	}

	makeHandler := func(ready map[string]bool) Handler {
		w := &fakeWriters{}
		return Handler{
			Pack: cp, Reader: &fakeReader{}, Edges: w, AdmissionWriter: w,
			ReadinessLookup: func(k phase.PhaseKey, ph phase.Phase) (bool, bool) {
				if k.Keyspace != phase.KeyspaceCloudResourceUID || ph != phase.PhaseCanonicalNodesCommitted {
					return false, false
				}
				v, ok := ready[k.AcceptanceUnitID]
				return v, ok
			},
		}
	}

	// Missing second prefix -> NodesNotReadyError.
	h := makeHandler(map[string]bool{"aws_resource_materialization:scope-1": true})
	var nr NodesNotReadyError
	if _, err := h.Handle(context.Background(), testIntent(1)); !errors.As(err, &nr) {
		t.Fatalf("missing second prefix: err = %v, want NodesNotReadyError", err)
	}

	// Blank scope -> NodesNotReadyError.
	inBlank := testIntent(1)
	inBlank.ScopeID = ""
	if _, err := makeHandler(map[string]bool{"aws_resource_materialization:scope-1": true, "ec2_instance_node_materialization:scope-1": true}).Handle(context.Background(), inBlank); !errors.As(err, &nr) {
		t.Fatalf("blank scope: err = %v, want NodesNotReadyError", err)
	}

	// Blank generation with non-blank scope -> NodesNotReadyError.
	inBlankGen := testIntent(1)
	inBlankGen.GenerationID = ""
	if _, err := makeHandler(map[string]bool{"aws_resource_materialization:scope-1": true, "ec2_instance_node_materialization:scope-1": true}).Handle(context.Background(), inBlankGen); !errors.As(err, &nr) {
		t.Fatalf("blank generation: err = %v, want NodesNotReadyError", err)
	}

	// Both prefixes ready -> succeeds.
	hReady := makeHandler(map[string]bool{
		"aws_resource_materialization:scope-1":      true,
		"ec2_instance_node_materialization:scope-1": true,
	})
	if _, err := hReady.Handle(context.Background(), testIntent(1)); err != nil {
		t.Fatalf("both prefixes ready: %v", err)
	}
}

type orderedEventWriters struct {
	events    []string
	nodeSpec  generic.NodeWriteSpec
	edgeSpec  generic.EdgeWriteSpec
	nodeRows  []map[string]any
	edgeRows  []map[string]any
	decisions []decision.AdmissionDecisionWrite
}

func (w *orderedEventWriters) WriteNodesCounted(_ context.Context, spec generic.NodeWriteSpec, rows []map[string]any, _ generic.Provenance) (int64, error) {
	w.events = append(w.events, "write:node:"+spec.Label)
	w.nodeSpec = spec
	w.nodeRows = rows
	return int64(len(rows)), nil
}

func (w *orderedEventWriters) RetractNodesByScope(_ context.Context, spec generic.NodeRetractSpec) error {
	w.events = append(w.events, "retract:node:"+spec.Label)
	return nil
}

func (w *orderedEventWriters) WriteEdges(_ context.Context, spec generic.EdgeWriteSpec, rows []map[string]any, _ generic.Provenance) error {
	w.events = append(w.events, "write:edge:"+spec.EdgeType)
	w.edgeSpec = spec
	w.edgeRows = rows
	return nil
}

func (w *orderedEventWriters) RetractEdges(_ context.Context, spec generic.EdgeRetractSpec) error {
	w.events = append(w.events, "retract:edge:"+spec.EdgeTypes[0])
	return nil
}

func (w *orderedEventWriters) WriteNodePropertiesCounted(_ context.Context, spec generic.NodePropertyWriteSpec, rows []map[string]any, _ generic.Provenance) (int64, error) {
	w.events = append(w.events, "write:props:"+spec.Label)
	return int64(len(rows)), nil
}

func (w *orderedEventWriters) RetractNodeProperties(_ context.Context, spec generic.NodePropertyRetractSpec) error {
	w.events = append(w.events, "retract:props:"+spec.Label)
	return nil
}

func (w *orderedEventWriters) WriteAdmissionDecisions(_ context.Context, recs []decision.AdmissionDecisionWrite) error {
	w.decisions = append(w.decisions, recs...)
	return nil
}

func TestHandlerRetractsEdgesBeforeNodesAndWritesNodesBeforeEdges(t *testing.T) {
	t.Parallel()

	raw := `
api_version: correlation-pack/v1
metadata: {name: node_edge_order, version: 1.0.0, domain: rp_node_edge_order}
limits: {max_rules: 16, max_matches: 4, max_for_each: 16, max_intents: 100, max_expression_depth: 6, max_input_facts: 100}
inputs:
  - {name: grants, fact_kind: s3_external_principal_grant}
rules:
  - name: extract-grants
    kind: extract_key
    input: grants
    key: {ref: fact.attributes.bucket_name}
  - name: match-grants
    kind: match
    left: extract-grants
    max_matches: 1
  - name: admit-grants
    kind: admit
    match: match-grants
    when: {op: exists, left: {ref: left.attributes.principal_value}}
    confidence: 0.95
    min_confidence: 0.9
  - name: derive-grants
    kind: derive
    from: admit-grants
    emit: [principal-node, grant-edge]
outputs:
  - name: principal-node
    kind: node
    label: ExternalPrincipal
    id:
      stable_id:
        namespace: ExternalPrincipal
        fields:
          principal_kind: {ref: left.attributes.principal_kind}
          principal_value: {ref: left.attributes.principal_value}
    properties:
      principal_kind: {ref: left.attributes.principal_kind}
    optional_properties:
      principal_account_id: {ref: left.attributes.principal_account_id}
  - name: grant-edge
    kind: edge
    label: GRANTS_ACCESS_TO
    from: {ref: left.attributes.bucket_name}
    to:
      stable_id:
        namespace: ExternalPrincipal
        fields:
          principal_kind: {ref: left.attributes.principal_kind}
          principal_value: {ref: left.attributes.principal_value}
    properties:
      grant_outcome: {ref: left.attributes.grant_outcome}
retraction:
  key: {ref: left.id}
`
	p, err := pack.Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	cp, err := Compile(p, Entry{
		File:       "p.yaml",
		Domain:     "rp_node_edge_order",
		WorkerLane: "reducer-cloud-infra",
		Grants: Grants{
			NodeLabels: []string{"ExternalPrincipal"},
			Labels:     []string{"CloudResource"},
			EdgeTypes:  []string{"GRANTS_ACCESS_TO"},
		},
		Edges: map[string]EdgeBinding{
			"GRANTS_ACCESS_TO": {
				SourceLabel: "CloudResource", SourceKey: "uid",
				TargetLabel: "ExternalPrincipal", TargetKey: "uid",
			},
		},
	}, SourceEmbedded)
	if err != nil {
		t.Fatal(err)
	}

	w := &orderedEventWriters{}
	r := &fakeReader{envs: []facts.Envelope{{
		FactID: "f-1", FactKind: "s3_external_principal_grant", ScopeID: "scope-1", GenerationID: "gen-2",
		SourceConfidence: facts.SourceConfidenceObserved,
		Payload: map[string]any{
			"bucket_name":     "b-uid",
			"principal_kind":  "public",
			"principal_value": "*",
			"grant_outcome":   "public",
		},
	}}}
	h := Handler{Pack: cp, Reader: r, Nodes: w, Edges: w, Properties: w, AdmissionWriter: w}
	intent := testIntent(1)
	intent.Domain = "rp_node_edge_order"
	if _, err := h.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	wantEvents := []string{
		"retract:edge:GRANTS_ACCESS_TO",
		"retract:node:ExternalPrincipal",
		"write:node:ExternalPrincipal",
		"write:edge:GRANTS_ACCESS_TO",
	}
	if !slices.Equal(w.events, wantEvents) {
		t.Fatalf("events = %v, want %v", w.events, wantEvents)
	}
	if !slices.Contains(w.nodeSpec.Properties, "principal_account_id") {
		t.Fatalf("nodeSpec.Properties = %v, want optional property principal_account_id included", w.nodeSpec.Properties)
	}
}

func TestRegisterDomainsEmbeddedBuiltinVsExternalCollision(t *testing.T) {
	p, _ := pilotPack(t)
	e := pilotEntry()
	e.Domain = string(reducercontract.DomainS3LogsToMaterialization)
	digest, err := p.Digest()
	if err != nil {
		t.Fatal(err)
	}
	e.Digest = digest
	embedded, err := Compile(p, e, SourceEmbedded)
	if err != nil {
		t.Fatal(err)
	}
	undo, err := RegisterDomains([]CompiledPack{embedded})
	if err != nil {
		t.Fatalf("embedded built-in domain failed: %v", err)
	}
	undo()

	external, err := Compile(p, e, SourceExternal)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RegisterDomains([]CompiledPack{external}); err == nil {
		t.Fatal("external pack colliding with built-in domain must fail")
	}
}
