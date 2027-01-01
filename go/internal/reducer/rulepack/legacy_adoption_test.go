// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack_test

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
)

// retractAdoptFlags runs one retract-only Handle pass (an empty generation on
// a retry attempt, so the prior-output retract always runs) and returns the
// AdoptLegacyUnpackedOwner flag of every retract spec the Handler produced.
func retractAdoptFlags(t *testing.T, cp rulepack.CompiledPack) []bool {
	t.Helper()
	w := &recordingRepoGraphWriters{}
	published := 0
	h := rulepack.Handler{
		Pack: cp, Reader: &recordingReader{}, Nodes: w, Edges: w, Properties: w, AdmissionWriter: w,
		ReadinessLookup: allReadyLookup, PhasePublisher: wave0bPhasePublisher{n: &published},
	}
	if _, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-adopt-" + string(cp.Domain), ScopeID: "scope-1", GenerationID: "gen-2",
		Domain: cp.Domain, AttemptCount: 2,
	}); err != nil {
		t.Fatalf("%s Handle: %v", cp.Domain, err)
	}
	var flags []bool
	for _, s := range w.nodeRetracts {
		flags = append(flags, s.AdoptLegacyUnpackedOwner)
	}
	for _, s := range w.edgeRetracts {
		flags = append(flags, s.AdoptLegacyUnpackedOwner)
	}
	for _, s := range w.propRetracts {
		flags = append(flags, s.AdoptLegacyUnpackedOwner)
	}
	for _, c := range w.repoEdgeRetracts {
		flags = append(flags, c.spec.AdoptLegacyUnpackedOwner)
	}
	for _, c := range w.repoNodeRetracts {
		flags = append(flags, c.spec.AdoptLegacyUnpackedOwner)
	}
	return flags
}

// TestOptedInPacksAdoptOnEveryRetractAndExternalNever proves the manifest
// opt-in reaches every node, edge, and node_properties retract spec for each
// opted-in embedded pack, and that the same pack forced to SourceExternal
// never widens any retract fence.
func TestOptedInPacksAdoptOnEveryRetractAndExternalNever(t *testing.T) {
	t.Parallel()
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded: %v", err)
	}
	opted := 0
	for _, cp := range packs {
		if !cp.AdoptLegacyOwner {
			continue
		}
		opted++
		flags := retractAdoptFlags(t, cp)
		// retract_nodes: false packs whose only outputs are shared identity
		// nodes (CidrBlock, PrefixList, SecurityGroupRule) retract nothing.
		nodeOnly := true
		for _, o := range cp.Pack.Outputs {
			if o.Kind == pack.OutputEdge || o.Kind == pack.OutputNodeProperties {
				nodeOnly = false
			}
		}
		if wantNone := !cp.RetractNodes && nodeOnly; wantNone != (len(flags) == 0) {
			t.Errorf("%s produced %d retract specs, want none=%v", cp.Domain, len(flags), wantNone)
		}
		for i, f := range flags {
			if !f {
				t.Errorf("%s retract spec %d: AdoptLegacyUnpackedOwner=false, want true for an opted-in embedded pack", cp.Domain, i)
			}
		}
		ext := cp
		ext.Source = rulepack.SourceExternal
		for i, f := range retractAdoptFlags(t, ext) {
			if f {
				t.Errorf("%s as SourceExternal retract spec %d: AdoptLegacyUnpackedOwner=true, want false", cp.Domain, i)
			}
		}
	}
	if opted != 13 {
		t.Fatalf("opted-in embedded packs = %d, want 13", opted)
	}
}

// TestSecurityGroupRulePackDeclaresNoEdgeOutput pins the condition that makes
// the security_group_rule legacy opt-in safe: it shares evidence_source
// reducer/security-group-reachability with the live Go reachability edge
// writer, so an edge output here would let its widened retract fence adopt and
// delete that writer's rule_pack-less edges.
func TestSecurityGroupRulePackDeclaresNoEdgeOutput(t *testing.T) {
	t.Parallel()
	cp := loadBundledPack(t, reducercontract.DomainSecurityGroupRuleMaterialization)
	if !cp.AdoptLegacyOwner {
		t.Fatal("security_group_rule must opt in to legacy adoption for its retired node writer")
	}
	for _, o := range cp.Pack.Outputs {
		if o.Kind == pack.OutputEdge {
			t.Fatalf("security_group_rule declares edge output %q; its evidence_source is shared with the live reachability edge writer", o.Label)
		}
	}
	if len(cp.Edges) != 0 {
		t.Fatalf("security_group_rule declares edge bindings %v", cp.Edges)
	}
}
